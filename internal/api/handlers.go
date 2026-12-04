package api

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/starfireaviation/weather/internal/store"
	"github.com/starfireaviation/weather/internal/wx"
)

// maxIDs caps the ids= list (the hangar map is about 500 stations).
const maxIDs = 1000

// maxForecastAhead caps at= (TAFs cover 24 to 30 hours).
const maxForecastAhead = 36 * time.Hour

func (s *Server) index(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, r, map[string]string{
		"service": "starfire weather",
		"version": s.Version,
		"docs":    "openapi.yaml",
		"source":  "https://github.com/starfireaviation/weather",
	}, maxAgeStations)
}

func (s *Server) healthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("ok\n"))
}

// readyz is ready once METARs have loaded. It stays ready if upstream later
// fails: the data already held is still served, flagged stale as it ages.
func (s *Server) readyz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if !s.Store.Loaded(store.Metars) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("waiting for the first METARs\n"))
		return
	}
	_, _ = w.Write([]byte("ready\n"))
}

func (s *Server) metrics(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	if s.Metrics != nil {
		_, _ = s.Metrics.WriteTo(w)
	}
}

func (s *Server) openapi(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
	_, _ = w.Write(openAPI)
}

type statusBody struct {
	Version    string                  `json:"version"`
	StaleAfter string                  `json:"staleAfter"`
	History    bool                    `json:"history"`
	Datasets   map[string]store.Status `json:"datasets"`
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	b := statusBody{Version: s.Version, StaleAfter: s.StaleAfter.String(), History: s.History != nil, Datasets: map[string]store.Status{}}
	for _, d := range store.Datasets {
		b.Datasets[string(d)] = s.Store.Status(d)
	}
	writeJSON(w, r, b, 0)
}

// selection is what a list request asks for: ids (kept in the order given),
// or a bounding box and/or state.
type selection struct {
	ids     []string
	bbox    *[4]float64 // minLat, minLon, maxLat, maxLon
	state   string
	country string
	fields  []string
}

func parseSelection(r *http.Request) (selection, error) {
	q := r.URL.Query()
	var sel selection
	for _, part := range strings.Split(q.Get("ids"), ",") {
		if p := strings.TrimSpace(part); p != "" {
			sel.ids = append(sel.ids, p)
		}
	}
	if len(sel.ids) > maxIDs {
		return sel, fmt.Errorf("at most %d ids per request", maxIDs)
	}
	if b := q.Get("bbox"); b != "" {
		parts := strings.Split(b, ",")
		if len(parts) != 4 {
			return sel, errors.New("bbox is minLat,minLon,maxLat,maxLon")
		}
		var box [4]float64
		for i, p := range parts {
			v, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
			if err != nil {
				return sel, errors.New("bbox is minLat,minLon,maxLat,maxLon")
			}
			box[i] = v
		}
		if box[0] > box[2] || box[1] > box[3] {
			return sel, errors.New("bbox minimums must not exceed its maximums")
		}
		sel.bbox = &box
	}
	sel.state = strings.ToUpper(strings.TrimSpace(q.Get("state")))
	sel.country = strings.ToUpper(strings.TrimSpace(q.Get("country")))
	// State codes repeat across countries (GA is also a region of Ghana), so
	// a state on its own means a US state.
	if sel.state != "" && sel.country == "" {
		sel.country = "US"
	}
	for _, part := range strings.Split(q.Get("fields"), ",") {
		if p := strings.TrimSpace(part); p != "" {
			sel.fields = append(sel.fields, p)
		}
	}
	if len(sel.ids) == 0 && sel.bbox == nil && sel.state == "" && sel.country == "" {
		return sel, errors.New("give ids=, bbox=, state= or country=")
	}
	return sel, nil
}

// matches reports whether a place passes the bbox, state and country filters.
func (s *Server) matches(sel selection, icao string, lat, lon float64) bool {
	if sel.bbox != nil {
		b := sel.bbox
		if lat < b[0] || lat > b[2] || lon < b[1] || lon > b[3] {
			return false
		}
	}
	if sel.state != "" || sel.country != "" {
		st, ok := s.Store.Station(icao)
		if !ok || (sel.state != "" && st.State != sel.state) || (sel.country != "" && st.Country != sel.country) {
			return false
		}
	}
	return true
}

// metarOut is a METAR plus how old it is.
type metarOut struct {
	wx.Metar
	AgeMinutes int  `json:"ageMinutes"`
	Stale      bool `json:"stale"`
}

func (s *Server) metarOut(m wx.Metar) metarOut {
	age := s.now().Sub(m.Observed)
	return metarOut{Metar: m, AgeMinutes: int(age.Minutes()), Stale: age > s.StaleAfter}
}

// listBody is {"count": n, "<kind>": [...], "missing": [...]}; missing lists
// requested ids with no data and is left out when there are none.
func listBody(kind string, items []any, missing []string) map[string]any {
	b := map[string]any{"count": len(items), kind: nonNil(items)}
	if len(missing) > 0 {
		b["missing"] = missing
	}
	return b
}

func (s *Server) listMetars(w http.ResponseWriter, r *http.Request) {
	sel, err := parseSelection(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var out []any
	var missing []string
	add := func(m wx.Metar) { out = append(out, pick(s.metarOut(m), sel.fields)) }
	if len(sel.ids) > 0 {
		for _, id := range sel.ids {
			icao := s.Store.Resolve(id)
			m, ok := s.Store.Metar(icao)
			if !ok || !s.matches(sel, icao, m.Lat, m.Lon) {
				missing = append(missing, strings.ToUpper(id))
				continue
			}
			add(m)
		}
	} else {
		for _, m := range s.Store.AllMetars() {
			if s.matches(sel, m.Station, m.Lat, m.Lon) {
				add(m)
			}
		}
	}
	writeJSON(w, r, listBody("metars", out, missing), maxAgeMetars)
}

func (s *Server) getMetar(w http.ResponseWriter, r *http.Request) {
	icao := s.Store.Resolve(r.PathValue("id"))
	m, ok := s.Store.Metar(icao)
	if !ok {
		writeError(w, http.StatusNotFound, "no recent METAR for "+icao)
		return
	}
	writeJSON(w, r, pick(s.metarOut(m), fields(r)), maxAgeMetars)
}

func (s *Server) metarHistory(w http.ResponseWriter, r *http.Request) {
	if s.History == nil {
		writeError(w, http.StatusNotImplemented, "history is not enabled on this service yet")
		return
	}
	icao := s.Store.Resolve(r.PathValue("id"))
	to := s.now()
	from := to.Add(-24 * time.Hour)
	q := r.URL.Query()
	var err error
	if v := q.Get("from"); v != "" {
		if from, err = time.Parse(time.RFC3339, v); err != nil {
			writeError(w, http.StatusBadRequest, "from must be an RFC 3339 time")
			return
		}
	}
	if v := q.Get("to"); v != "" {
		if to, err = time.Parse(time.RFC3339, v); err != nil {
			writeError(w, http.StatusBadRequest, "to must be an RFC 3339 time")
			return
		}
	}
	metars, err := s.History.MetarHistory(r.Context(), icao, from, to)
	if err != nil {
		s.log().Error("history query", "station", icao, "err", err)
		writeError(w, http.StatusInternalServerError, "history query failed")
		return
	}
	writeJSON(w, r, map[string]any{"station": icao, "from": from, "to": to, "count": len(metars), "metars": nonNil(metars)}, maxAgeMetars)
}

func (s *Server) listTAFs(w http.ResponseWriter, r *http.Request) {
	sel, err := parseSelection(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var out []any
	var missing []string
	if len(sel.ids) > 0 {
		for _, id := range sel.ids {
			icao := s.Store.Resolve(id)
			t, ok := s.Store.TAF(icao)
			if !ok || !s.matches(sel, icao, t.Lat, t.Lon) {
				missing = append(missing, strings.ToUpper(id))
				continue
			}
			out = append(out, pick(t, sel.fields))
		}
	} else {
		for _, t := range s.Store.AllTAFs() {
			if s.matches(sel, t.Station, t.Lat, t.Lon) {
				out = append(out, pick(t, sel.fields))
			}
		}
	}
	writeJSON(w, r, listBody("tafs", out, missing), maxAgeTAFs)
}

func (s *Server) getTAF(w http.ResponseWriter, r *http.Request) {
	icao := s.Store.Resolve(r.PathValue("id"))
	t, ok := s.Store.TAF(icao)
	if !ok {
		writeError(w, http.StatusNotFound, "no current TAF for "+icao)
		return
	}
	writeJSON(w, r, pick(t, fields(r)), maxAgeTAFs)
}

func (s *Server) listStations(w http.ResponseWriter, r *http.Request) {
	sel, err := parseSelection(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var out []any
	var missing []string
	if len(sel.ids) > 0 {
		for _, id := range sel.ids {
			icao := s.Store.Resolve(id)
			st, ok := s.Store.Station(icao)
			if !ok || !s.matches(sel, icao, st.Lat, st.Lon) {
				missing = append(missing, strings.ToUpper(id))
				continue
			}
			out = append(out, pick(st, sel.fields))
		}
	} else {
		for _, st := range s.Store.AllStations() {
			if s.matches(sel, st.ICAO, st.Lat, st.Lon) {
				out = append(out, pick(st, sel.fields))
			}
		}
	}
	writeJSON(w, r, listBody("stations", out, missing), maxAgeStations)
}

func (s *Server) getStation(w http.ResponseWriter, r *http.Request) {
	icao := s.Store.Resolve(r.PathValue("id"))
	st, ok := s.Store.Station(icao)
	if !ok {
		writeError(w, http.StatusNotFound, "no station "+icao)
		return
	}
	writeJSON(w, r, pick(st, fields(r)), maxAgeStations)
}

// categoryOut is one station's entry in /v1/categories: what a map LED needs.
type categoryOut struct {
	Station string `json:"station"`
	// Source is metar, taf or none.
	Source   string      `json:"source"`
	Category wx.Category `json:"category"`
	// WorstCategory (forecasts only) also counts TEMPO and PROB groups.
	WorstCategory        wx.Category `json:"worstCategory,omitempty"`
	ThunderstormPossible bool        `json:"thunderstormPossible,omitempty"`
	Time                 *time.Time  `json:"time,omitempty"` // observed or issued
	AgeMinutes           *int        `json:"ageMinutes,omitempty"`
	Stale                bool        `json:"stale,omitempty"`
	WindSpeedKt          *int        `json:"windSpeedKt,omitempty"`
	WindGustKt           *int        `json:"windGustKt,omitempty"`
	Flags                *wx.Flags   `json:"flags,omitempty"`
}

// categories answers with one entry per requested station, in the order
// asked, so a map controller can walk its LEDs and the list together. With
// at= in the future it uses the station's TAF (falling back to the METAR
// for stations without one).
func (s *Server) categories(w http.ResponseWriter, r *http.Request) {
	sel, err := parseSelection(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	now := s.now()
	at, forecast, err := parseAt(r.URL.Query().Get("at"), now)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	var ids []string
	if len(sel.ids) > 0 {
		ids = sel.ids
	} else {
		for _, m := range s.Store.AllMetars() {
			if s.matches(sel, m.Station, m.Lat, m.Lon) {
				ids = append(ids, m.Station)
			}
		}
	}
	out := make([]categoryOut, 0, len(ids))
	for _, id := range ids {
		out = append(out, s.categoryFor(s.Store.Resolve(id), at, forecast))
	}
	body := map[string]any{"count": len(out), "stations": out}
	if forecast {
		body["at"] = at
	}
	writeJSON(w, r, body, maxAgeMetars)
}

// categoryFor works out one station's entry: from its TAF when forecast is
// set and the TAF covers at, otherwise from its METAR, otherwise source none.
func (s *Server) categoryFor(icao string, at time.Time, forecast bool) categoryOut {
	c := categoryOut{Station: icao, Source: "none"}
	if forecast {
		if t, ok := s.Store.TAF(icao); ok {
			if cond, ok := t.At(at); ok {
				issued := t.Issued
				c.Source, c.Category, c.WorstCategory = "taf", cond.Category, cond.WorstCategory
				c.ThunderstormPossible = cond.ThunderstormPossible
				c.Time = &issued
				c.WindSpeedKt, c.WindGustKt = cond.Prevailing.WindSpeedKt, cond.Prevailing.WindGustKt
				f := cond.Flags
				c.Flags = &f
				return c
			}
		}
	}
	if m, ok := s.Store.Metar(icao); ok {
		mo := s.metarOut(m)
		obs := m.Observed
		c.Source, c.Category = "metar", m.Category
		c.Time, c.AgeMinutes, c.Stale = &obs, &mo.AgeMinutes, mo.Stale
		c.WindSpeedKt, c.WindGustKt = m.WindSpeedKt, m.WindGustKt
		f := m.Flags
		c.Flags = &f
	}
	return c
}

// parseAt reads at=: empty or "now" for current conditions, "+3h" or "+90m"
// relative to now, or an RFC 3339 time.
func parseAt(v string, now time.Time) (time.Time, bool, error) {
	v = strings.TrimSpace(v)
	var at time.Time
	switch {
	case v == "" || v == "now":
		return now, false, nil
	case strings.HasPrefix(v, "+"):
		d, err := time.ParseDuration(v[1:])
		if err != nil || d < 0 {
			return now, false, errors.New(`at is "now", "+3h" or an RFC 3339 time`)
		}
		at = now.Add(d)
	default:
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return now, false, errors.New(`at is "now", "+3h" or an RFC 3339 time`)
		}
		at = t
	}
	if at.Sub(now) > maxForecastAhead {
		return now, false, fmt.Errorf("at can be at most %s ahead", maxForecastAhead)
	}
	if !at.After(now) {
		return now, false, nil
	}
	return at.UTC(), true, nil
}

func fields(r *http.Request) []string {
	var out []string
	for _, part := range strings.Split(r.URL.Query().Get("fields"), ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// nonNil makes empty lists encode as [] rather than null.
func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
