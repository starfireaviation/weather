package api

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/starfireaviation/weather/internal/maps"
)

func TestListMaps(t *testing.T) {
	_, h := newServer(t, loadedStore(t))
	rec := get(t, h, "/v1/maps")
	body := decode[struct {
		Count int          `json:"count"`
		Maps  []mapSummary `json:"maps"`
	}](t, rec)
	if body.Count != 1 || body.Maps[0].ID != "klzu-gift" || body.Maps[0].LEDs != 47 {
		t.Errorf("maps = %+v", body)
	}
}

func TestMapText(t *testing.T) {
	_, h := newServer(t, loadedStore(t))
	rec := get(t, h, "/v1/maps/klzu-gift?format=text")
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("status %d, type %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	lines := strings.Split(strings.TrimSuffix(rec.Body.String(), "\n"), "\n")
	if len(lines) != 47 {
		t.Fatalf("%d lines", len(lines))
	}
	for _, want := range []string{
		"0 KLZU MVFR LH", // home; LTG in the remarks
		"1 K18A LIFR TL",
		"2 K3J7 - N", // no METAR in the snapshot
		"44 KLQK LIFR S",
		"45 KCHA LIFR F",
		"46 KRZR VFR -",
	} {
		idx := strings.Fields(want)[0]
		var got string
		for _, l := range lines {
			if strings.HasPrefix(l, idx+" ") {
				got = l
			}
		}
		if got != want {
			t.Errorf("line %s = %q, want %q", idx, got, want)
		}
	}
	for _, l := range lines {
		if len(strings.Fields(l)) != 4 {
			t.Errorf("line %q does not have 4 fields", l)
		}
	}

	again := get(t, h, "/v1/maps/klzu-gift?format=text", "If-None-Match", rec.Header().Get("ETag"))
	if again.Code != http.StatusNotModified || again.Body.Len() != 0 {
		t.Errorf("If-None-Match: status %d, %d bytes", again.Code, again.Body.Len())
	}
}

func TestMapForecast(t *testing.T) {
	_, h := newServer(t, loadedStore(t))
	rec := get(t, h, "/v1/maps/klzu-gift?at=%2B6h")
	body := decode[struct {
		At   string   `json:"at"`
		LEDs []ledOut `json:"leds"`
	}](t, rec)
	if body.At != "2026-12-05T01:35:00Z" {
		t.Errorf("at = %q", body.At)
	}
	sources := map[string]string{}
	for _, l := range body.LEDs {
		sources[l.Station] = l.Source
	}
	if sources["KATL"] != "taf" || sources["KLZU"] != "metar" || sources["K3J7"] != "none" {
		t.Errorf("sources = KATL %s, KLZU %s, K3J7 %s", sources["KATL"], sources["KLZU"], sources["K3J7"])
	}
	text := get(t, h, "/v1/maps/klzu-gift?format=text&at=%2B6h").Body.String()
	if !strings.Contains(text, "\n8 KATL LIFR T\n") {
		t.Errorf("KATL forecast line missing from:\n%s", text)
	}
}

func TestMapPlaceholdersAndWind(t *testing.T) {
	dir := t.TempDir()
	profile := `{"id":"test","home":"LZU","windKt":5,"stations":["katl","","LZU","KNONE"]}`
	if err := os.WriteFile(filepath.Join(dir, "test.json"), []byte(profile), 0o600); err != nil {
		t.Fatal(err)
	}
	set, _, err := maps.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	s, _ := newServer(t, loadedStore(t))
	s.Maps = set
	h := s.Handler()

	text := get(t, h, "/v1/maps/TEST?format=text").Body.String()
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if len(lines) != 4 || lines[1] != "1 - - -" || lines[3] != "3 KNONE - N" {
		t.Errorf("text:\n%s", text)
	}
	body := decode[struct{ LEDs []ledOut }](t, get(t, h, "/v1/maps/test"))
	if !body.LEDs[1].Placeholder || body.LEDs[1].Station != "" {
		t.Errorf("LED 1 = %+v", body.LEDs[1])
	}
	if !body.LEDs[2].Home || body.LEDs[2].Station != "KLZU" {
		t.Errorf("LED 2 (FAA id LZU) = %+v", body.LEDs[2])
	}
	if !body.LEDs[2].Windy || !strings.Contains(lines[2], "W") {
		t.Errorf("KLZU at 5 kt should be windy with windKt 5: %+v, %q", body.LEDs[2], lines[2])
	}
}

func TestMapErrors(t *testing.T) {
	_, h := newServer(t, loadedStore(t))
	for path, code := range map[string]int{
		"/v1/maps/nope":                 http.StatusNotFound,
		"/v1/maps/klzu-gift?format=xml": http.StatusBadRequest,
		"/v1/maps/klzu-gift?at=%2B48h":  http.StatusBadRequest,
	} {
		if rec := get(t, h, path); rec.Code != code {
			t.Errorf("%s: status %d, want %d", path, rec.Code, code)
		}
	}
	s := &Server{Store: loadedStore(t)}
	if body := get(t, s.Handler(), "/v1/maps").Body.String(); !strings.Contains(body, `"maps":[]`) {
		t.Errorf("no maps: %s", body)
	}
}
