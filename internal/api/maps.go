package api

import (
	"bytes"
	"net/http"
	"strconv"
	"strings"

	"github.com/starfireaviation/weather/internal/maps"
	"github.com/starfireaviation/weather/internal/wx"
)

type mapSummary struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Home        string `json:"home,omitempty"`
	WindKt      int    `json:"windKt"`
	LEDs        int    `json:"leds"`
}

func summarize(p *maps.Profile) mapSummary {
	return mapSummary{ID: p.ID, Name: p.Name, Description: p.Description, Home: p.Home, WindKt: p.WindKt, LEDs: len(p.Stations)}
}

func (s *Server) listMaps(w http.ResponseWriter, r *http.Request) {
	out := []mapSummary{}
	if s.Maps != nil {
		for _, p := range s.Maps.All() {
			out = append(out, summarize(p))
		}
	}
	writeJSON(w, r, map[string]any{"count": len(out), "maps": out}, maxAgeStations)
}

// ledOut is one LED of a map: its station's category entry plus the LED's
// index, whether it is windy by the map's threshold, and whether it is the
// map's home airport.
type ledOut struct {
	Index int `json:"index"`
	categoryOut
	Windy bool `json:"windy,omitempty"`
	Home  bool `json:"home,omitempty"`
	// Placeholder marks an LED with no station.
	Placeholder bool `json:"placeholder,omitempty"`
}

// getMap answers with one entry per LED of a map profile, as JSON or, with
// format=text, as one short line per LED for small controllers.
func (s *Server) getMap(w http.ResponseWriter, r *http.Request) {
	var p *maps.Profile
	if s.Maps != nil {
		p, _ = s.Maps.Get(r.PathValue("id"))
	}
	if p == nil {
		writeError(w, http.StatusNotFound, "no map "+r.PathValue("id")+"; see /v1/maps")
		return
	}
	q := r.URL.Query()
	format := q.Get("format")
	if format != "" && format != "json" && format != "text" {
		writeError(w, http.StatusBadRequest, "format is json or text")
		return
	}
	now := s.now()
	at, forecast, err := parseAt(q.Get("at"), now)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	leds := make([]ledOut, len(p.Stations))
	for i, id := range p.Stations {
		if id == "" {
			leds[i] = ledOut{Index: i, categoryOut: categoryOut{Source: "none"}, Placeholder: true}
			continue
		}
		icao := s.Store.Resolve(id)
		c := s.categoryFor(icao, at, forecast)
		leds[i] = ledOut{
			Index:       i,
			categoryOut: c,
			Windy:       windy(c, p.WindKt),
			Home:        p.Home != "" && (id == p.Home || icao == p.Home),
		}
	}

	if format == "text" {
		writeBody(w, r, mapText(leds), "text/plain; charset=utf-8", maxAgeMetars)
		return
	}
	body := map[string]any{"map": summarize(p), "count": len(leds), "leds": leds}
	if forecast {
		body["at"] = at
	}
	writeJSON(w, r, body, maxAgeMetars)
}

func windy(c categoryOut, threshold int) bool {
	for _, v := range []*int{c.WindSpeedKt, c.WindGustKt} {
		if v != nil && *v >= threshold {
			return true
		}
	}
	return false
}

// mapText writes one line per LED: index, station, category and flag
// letters, separated by single spaces, "-" for an empty field:
//
//	0 KLZU LIFR L
//	1 K18A VFR -
//
// Letters: T thunderstorm (or, in a forecast, possible), L lightning,
// W windy, Z freezing, S snow, F fog, X stale, N no data, H home.
// In a forecast the category is the worst including TEMPO and PROB groups.
// Nothing in it depends on the clock, so its ETag changes only with the
// weather.
func mapText(leds []ledOut) []byte {
	var b bytes.Buffer
	for _, l := range leds {
		b.WriteString(strconv.Itoa(l.Index))
		b.WriteByte(' ')
		b.WriteString(dash(l.Station))
		b.WriteByte(' ')
		b.WriteString(dash(string(wx.Worse(l.Category, l.WorstCategory))))
		b.WriteByte(' ')
		b.WriteString(dash(flagLetters(l)))
		b.WriteByte('\n')
	}
	return b.Bytes()
}

func flagLetters(l ledOut) string {
	var f wx.Flags
	if l.Flags != nil {
		f = *l.Flags
	}
	var sb strings.Builder
	for _, x := range []struct {
		on     bool
		letter byte
	}{
		{f.Thunderstorm || l.ThunderstormPossible, 'T'},
		{f.Lightning, 'L'},
		{l.Windy, 'W'},
		{f.Freezing, 'Z'},
		{f.Snow, 'S'},
		{f.Fog, 'F'},
		{l.Stale, 'X'},
		{l.Source == "none" && !l.Placeholder, 'N'},
		{l.Home, 'H'},
	} {
		if x.on {
			sb.WriteByte(x.letter)
		}
	}
	return sb.String()
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
