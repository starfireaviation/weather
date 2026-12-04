package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/starfireaviation/weather/internal/awc"
	"github.com/starfireaviation/weather/internal/maps"
	"github.com/starfireaviation/weather/internal/metrics"
	"github.com/starfireaviation/weather/internal/store"
)

// fixtureTime is just after the fixtures were captured.
var fixtureTime = time.Date(2026, 12, 4, 19, 35, 0, 0, time.UTC)

func loadedStore(t *testing.T) *store.Memory {
	t.Helper()
	open := func(name string) *os.File {
		f, err := os.Open("../awc/testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		return f
	}
	mem := store.NewMemory()
	metars, _, err := awc.ParseMetars(open("metars.csv"))
	if err != nil {
		t.Fatal(err)
	}
	mem.ReplaceMetars(metars, fixtureTime)
	tafs, _, err := awc.ParseTAFs(open("tafs.xml"))
	if err != nil {
		t.Fatal(err)
	}
	mem.ReplaceTAFs(tafs, fixtureTime)
	stations, _, err := awc.ParseStations(open("stations.json"))
	if err != nil {
		t.Fatal(err)
	}
	mem.ReplaceStations(stations, fixtureTime)
	return mem
}

func newServer(t *testing.T, mem *store.Memory) (*Server, http.Handler) {
	t.Helper()
	set, _, err := maps.Load("")
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{
		Store:      mem,
		Maps:       set,
		Metrics:    metrics.New(),
		Version:    "test",
		StaleAfter: 90 * time.Minute,
		Now:        func() time.Time { return fixtureTime },
	}
	return s, s.Handler()
}

func get(t *testing.T, h http.Handler, path string, header ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return v
}

func TestHealthAndReadiness(t *testing.T) {
	_, empty := newServer(t, store.NewMemory())
	if rec := get(t, empty, "/healthz"); rec.Code != 200 {
		t.Errorf("healthz %d", rec.Code)
	}
	if rec := get(t, empty, "/readyz"); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("readyz before data: %d", rec.Code)
	}
	_, h := newServer(t, loadedStore(t))
	if rec := get(t, h, "/readyz"); rec.Code != 200 {
		t.Errorf("readyz with data: %d", rec.Code)
	}
}

func TestListMetars(t *testing.T) {
	_, h := newServer(t, loadedStore(t))
	rec := get(t, h, "/v1/metars?ids=lzu,KATL,KZZZ")
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=60" {
		t.Errorf("cache-control %q", cc)
	}
	body := decode[struct {
		Count  int
		Metars []struct {
			Station    string
			Category   string
			AgeMinutes int
			Stale      bool
			Flags      struct{ Lightning bool }
		}
		Missing []string
	}](t, rec)
	if body.Count != 2 || body.Metars[0].Station != "KLZU" || body.Metars[1].Station != "KATL" {
		t.Fatalf("order or count: %+v", body)
	}
	if body.Metars[0].Category != "MVFR" || body.Metars[0].AgeMinutes != 11 || body.Metars[0].Stale || !body.Metars[0].Flags.Lightning {
		t.Errorf("KLZU: %+v", body.Metars[0])
	}
	if len(body.Missing) != 1 || body.Missing[0] != "KZZZ" {
		t.Errorf("missing %v", body.Missing)
	}
}

func TestMetarFieldsAndETag(t *testing.T) {
	_, h := newServer(t, loadedStore(t))
	rec := get(t, h, "/v1/metars/KLZU?fields=category,raw")
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	if len(m) != 3 || m["station"] != "KLZU" || m["category"] != "MVFR" || m["raw"] == nil {
		t.Errorf("fields: %v", m)
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatal("no ETag")
	}
	again := get(t, h, "/v1/metars/KLZU?fields=category,raw", "If-None-Match", etag)
	if again.Code != http.StatusNotModified || again.Body.Len() != 0 {
		t.Errorf("If-None-Match: %d with %d bytes", again.Code, again.Body.Len())
	}
	if rec := get(t, h, "/v1/metars/KZZZ"); rec.Code != 404 {
		t.Errorf("unknown station: %d", rec.Code)
	}
}

func TestSelectionErrors(t *testing.T) {
	_, h := newServer(t, loadedStore(t))
	for _, path := range []string{
		"/v1/metars",
		"/v1/metars?bbox=1,2,3",
		"/v1/metars?bbox=35,-83,33,-85",
		"/v1/categories?ids=KLZU&at=tomorrow",
		"/v1/categories?ids=KLZU&at=%2B48h",
	} {
		if rec := get(t, h, path); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", path, rec.Code)
		}
	}
	if rec := get(t, h, "/v1/nope"); rec.Code != 404 || !strings.Contains(rec.Body.String(), "openapi") {
		t.Errorf("unknown path: %d %s", rec.Code, rec.Body)
	}
}

func TestBBoxAndState(t *testing.T) {
	_, h := newServer(t, loadedStore(t))
	body := decode[struct {
		Count  int
		Metars []struct{ Station string }
	}](t, get(t, h, "/v1/metars?bbox=33.9,-84.1,34.1,-83.8"))
	if body.Count != 1 || body.Metars[0].Station != "KLZU" {
		t.Errorf("bbox around KLZU: %+v", body)
	}
	st := decode[struct {
		Count    int
		Stations []struct{ ICAO, State string }
	}](t, get(t, h, "/v1/stations?state=ga"))
	if st.Count < 30 {
		t.Errorf("only %d GA stations", st.Count)
	}
	for _, s := range st.Stations {
		if s.State != "GA" {
			t.Errorf("%s is in %s", s.ICAO, s.State)
		}
	}
}

func TestCategories(t *testing.T) {
	_, h := newServer(t, loadedStore(t))
	type entry struct {
		Station, Source, Category, WorstCategory string
		ThunderstormPossible                     bool
	}
	now := decode[struct {
		Count    int
		Stations []entry
	}](t, get(t, h, "/v1/categories?ids=KATL,KZZZ,LZU"))
	if now.Count != 3 || now.Stations[0].Station != "KATL" || now.Stations[1].Source != "none" || now.Stations[2].Station != "KLZU" {
		t.Fatalf("order or sources: %+v", now.Stations)
	}
	if now.Stations[0].Source != "metar" || now.Stations[0].Category != "MVFR" {
		t.Errorf("KATL now: %+v", now.Stations[0])
	}

	// 17:35Z tomorrow: KATL's TAF has FM051500 4SM BR SCT006 BKN012.
	later := decode[struct {
		At       time.Time
		Stations []entry
	}](t, get(t, h, "/v1/categories?ids=KATL,KCTJ&at=%2B22h"))
	if !later.At.Equal(fixtureTime.Add(22 * time.Hour)) {
		t.Errorf("at %v", later.At)
	}
	if e := later.Stations[0]; e.Source != "taf" || e.Category != "MVFR" {
		t.Errorf("KATL +22h: %+v", e)
	}
	// KCTJ has no TAF, so it falls back to its METAR.
	if e := later.Stations[1]; e.Source != "metar" {
		t.Errorf("KCTJ +22h: %+v", e)
	}
}

func TestHistoryNotEnabled(t *testing.T) {
	_, h := newServer(t, loadedStore(t))
	if rec := get(t, h, "/v1/metars/KLZU/history"); rec.Code != http.StatusNotImplemented {
		t.Errorf("history: %d", rec.Code)
	}
}

func TestStatusMetricsOpenAPI(t *testing.T) {
	_, h := newServer(t, loadedStore(t))
	st := decode[struct {
		Version  string
		History  bool
		Datasets map[string]struct{ Count int }
	}](t, get(t, h, "/v1/status"))
	if st.Version != "test" || st.History || st.Datasets["metars"].Count != 67 || st.Datasets["tafs"].Count != 24 {
		t.Errorf("status %+v", st)
	}
	get(t, h, "/v1/metars/KLZU")
	m := get(t, h, "/metrics").Body.String()
	for _, want := range []string{
		`weather_dataset_records{dataset="metars"} 67`,
		`weather_http_requests_total{route="GET /v1/metars/{id}",code="200"} 1`,
		`weather_build_info{version="test"} 1`,
	} {
		if !strings.Contains(m, want) {
			t.Errorf("metrics missing %s:\n%s", want, m)
		}
	}
	rec := get(t, h, "/openapi.yaml")
	b, _ := io.ReadAll(rec.Body)
	if rec.Code != 200 || !strings.HasPrefix(string(b), "openapi: 3.1.0") {
		t.Errorf("openapi: %d", rec.Code)
	}
}
