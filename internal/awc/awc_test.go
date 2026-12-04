package awc

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/csv"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/starfireaviation/weather/internal/wx"
)

// The files in testdata are cut from real cache files (2026-12-04 19:30Z):
// the 47 stations on the KLZU gift map plus stations picked for edge cases
// (variable wind, gusts, missing visibility, OVX, thunderstorms, freezing
// rain, snow, fractional visibility).

func openFixture(t *testing.T, name string) *os.File {
	t.Helper()
	f, err := os.Open("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

func metarsByStation(t *testing.T) map[string]wx.Metar {
	t.Helper()
	metars, skipped, err := ParseMetars(openFixture(t, "metars.csv"))
	if err != nil {
		t.Fatal(err)
	}
	if skipped != 0 || len(metars) != 67 {
		t.Fatalf("parsed %d, skipped %d; want 67 and 0", len(metars), skipped)
	}
	out := map[string]wx.Metar{}
	for _, m := range metars {
		out[m.Station] = m
	}
	return out
}

func TestParseMetarsKLZU(t *testing.T) {
	m := metarsByStation(t)["KLZU"]
	if m.Type != "SPECI" || !strings.HasPrefix(m.Raw, "SPECI KLZU 041924Z") {
		t.Errorf("type %q raw %q", m.Type, m.Raw)
	}
	if !m.Observed.Equal(time.Date(2026, 12, 4, 19, 24, 0, 0, time.UTC)) {
		t.Errorf("observed %v", m.Observed)
	}
	if m.WindDirDeg == nil || *m.WindDirDeg != 90 || *m.WindSpeedKt != 5 || m.WindGustKt != nil || m.WindVariable {
		t.Errorf("wind %v %v %v %v", m.WindDirDeg, m.WindSpeedKt, m.WindGustKt, m.WindVariable)
	}
	if m.VisibilitySM == nil || *m.VisibilitySM != 4 || m.VisibilityPlus {
		t.Errorf("visibility %v %v", m.VisibilitySM, m.VisibilityPlus)
	}
	if m.TempC == nil || *m.TempC != 16 || m.DewpointC != nil {
		t.Errorf("temp %v dewpoint %v (raw has 16/)", m.TempC, m.DewpointC)
	}
	if len(m.Clouds) != 3 || m.Clouds[2].Cover != "OVC" || *m.Clouds[2].BaseFtAGL != 11000 {
		t.Errorf("clouds %+v", m.Clouds)
	}
	if m.CeilingFt == nil || *m.CeilingFt != 11000 || m.Category != wx.MVFR {
		t.Errorf("ceiling %v category %q, want 11000 and MVFR (4SM)", m.CeilingFt, m.Category)
	}
	if !m.Flags.Lightning || m.Flags.Thunderstorm {
		t.Errorf("flags %+v: want lightning (LTG DSNT) without thunderstorm", m.Flags)
	}
}

func TestParseMetarsEdgeCases(t *testing.T) {
	byStation := metarsByStation(t)
	kmeh := byStation["KMEH"] // VRB04KT M1/4SM FZFG VV001
	if !kmeh.WindVariable || kmeh.WindDirDeg != nil || *kmeh.WindSpeedKt != 4 {
		t.Errorf("KMEH wind: variable %v dir %v speed %v", kmeh.WindVariable, kmeh.WindDirDeg, kmeh.WindSpeedKt)
	}
	if kmeh.VertVisFt == nil || *kmeh.VertVisFt != 100 || *kmeh.CeilingFt != 100 || kmeh.Category != wx.LIFR {
		t.Errorf("KMEH vertical visibility %v ceiling %v category %q", kmeh.VertVisFt, kmeh.CeilingFt, kmeh.Category)
	}
	if !kmeh.Flags.Freezing || !kmeh.Flags.Fog {
		t.Errorf("KMEH flags %+v", kmeh.Flags)
	}
	kpdk := byStation["KPDK"] // 00000KT 10SM
	if kpdk.WindVariable || kpdk.WindDirDeg == nil || *kpdk.WindDirDeg != 0 || *kpdk.WindSpeedKt != 0 {
		t.Errorf("KPDK calm wind read as %v %v %v", kpdk.WindVariable, kpdk.WindDirDeg, kpdk.WindSpeedKt)
	}
	if !kpdk.VisibilityPlus || *kpdk.VisibilitySM != 10 {
		t.Errorf("KPDK visibility %v plus %v", *kpdk.VisibilitySM, kpdk.VisibilityPlus)
	}
	gusts := 0
	for _, m := range byStation {
		if m.WindGustKt != nil {
			gusts++
			if *m.WindGustKt <= *m.WindSpeedKt {
				t.Errorf("%s gust %d not above speed %d", m.Station, *m.WindGustKt, *m.WindSpeedKt)
			}
		}
	}
	if gusts == 0 {
		t.Error("no gusts parsed")
	}
}

// Our flight category must match the one aviationweather.gov puts in the
// file, wherever it gives one.
func TestMetarCategoriesMatchUpstream(t *testing.T) {
	f := openFixture(t, "metars.csv")
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	catCol, idCol := -1, -1
	for i, h := range rows[0] {
		switch h {
		case "flight_category":
			catCol = i
		case "station_id":
			idCol = i
		}
	}
	byStation := metarsByStation(t)
	compared := 0
	for _, r := range rows[1:] {
		want := wx.Category(r[catCol])
		if want == "null" {
			continue
		}
		compared++
		if got := byStation[r[idCol]].Category; got != want {
			t.Errorf("%s: category %q, upstream %q (%s)", r[idCol], got, want, byStation[r[idCol]].Raw)
		}
	}
	if compared < 50 {
		t.Errorf("only %d rows compared", compared)
	}
}

func TestParseTAFs(t *testing.T) {
	tafs, skipped, err := ParseTAFs(openFixture(t, "tafs.xml"))
	if err != nil || skipped != 0 || len(tafs) != 24 {
		t.Fatalf("parsed %d, skipped %d, err %v; want 24, 0, nil", len(tafs), skipped, err)
	}
	var katl wx.TAF
	for _, tf := range tafs {
		if tf.Station == "KATL" {
			katl = tf
		}
		for i := 1; i < len(tf.Forecasts); i++ {
			if tf.Forecasts[i].From.Before(tf.Forecasts[i-1].From) {
				t.Errorf("%s forecasts not sorted", tf.Station)
			}
		}
	}
	if katl.Station == "" {
		t.Fatal("no KATL TAF")
	}
	first := katl.Forecasts[0]
	if first.Change != "" || *first.VisibilitySM != 3 || first.Weather != "-SHRA BR" || first.Category != wx.MVFR {
		t.Errorf("KATL initial group %+v", first)
	}
	// At 19:30Z the initial group (3SM BKN025) is in force with a TEMPO for
	// 1SM TSRA OVC025CB.
	c, ok := katl.At(time.Date(2026, 12, 4, 19, 30, 0, 0, time.UTC))
	if !ok || c.Category != wx.MVFR || c.WorstCategory != wx.IFR || !c.ThunderstormPossible {
		t.Errorf("KATL at 19:30Z: %+v", c)
	}
	// FM051200 24004KT 1SM BR OVC004.
	c, _ = katl.At(time.Date(2026, 12, 5, 13, 0, 0, 0, time.UTC))
	if c.Category != wx.LIFR || c.Prevailing.Weather != "BR" {
		t.Errorf("KATL at 13Z tomorrow: %s %q", c.Category, c.Prevailing.Weather)
	}
	vrb := false
	for _, f := range katl.Forecasts {
		if f.WindVariable && f.WindDirDeg == nil {
			vrb = true
		}
	}
	if !vrb {
		t.Error("KATL VRB10G20KT not read as variable")
	}
}

func TestParseStations(t *testing.T) {
	stations, _, err := ParseStations(openFixture(t, "stations.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range stations {
		if s.ICAO == "KLZU" {
			if s.FAA != "LZU" || s.State != "GA" || s.Name != "Lawrenceville/Gwinnett Cnty" || len(s.Reports) == 0 {
				t.Errorf("KLZU %+v", s)
			}
			return
		}
	}
	t.Error("no KLZU station")
}

func TestClientConditionalFetch(t *testing.T) {
	raw, err := os.ReadFile("testdata/metars.csv")
	if err != nil {
		t.Fatal(err)
	}
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	zw.Write(raw)
	zw.Close()

	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.URL.Path != MetarsFile {
			http.NotFound(w, r)
			return
		}
		if !strings.HasPrefix(r.Header.Get("User-Agent"), "test-agent") {
			t.Errorf("user agent %q", r.Header.Get("User-Agent"))
		}
		if r.Header.Get("If-None-Match") == `"v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		w.Write(gz.Bytes())
	}))
	defer srv.Close()

	c := NewClient(srv.URL+"/", "test-agent", 5*time.Second)
	var n int
	parse := func(r io.Reader) error {
		m, _, err := ParseMetars(r)
		n = len(m)
		return err
	}
	if err := c.Fetch(context.Background(), MetarsFile, parse); err != nil || n != 67 {
		t.Fatalf("first fetch: %v, %d metars", err, n)
	}
	if err := c.Fetch(context.Background(), MetarsFile, parse); !errors.Is(err, ErrNotModified) {
		t.Fatalf("second fetch: %v, want ErrNotModified", err)
	}
	if err := c.Fetch(context.Background(), TAFsFile, parse); err == nil {
		t.Fatal("404 not reported")
	}
	if hits != 3 {
		t.Errorf("%d requests, want 3", hits)
	}
}
