package store

import (
	"testing"
	"time"

	"github.com/starfireaviation/weather/internal/wx"
)

var t0 = time.Date(2026, 12, 4, 19, 0, 0, 0, time.UTC)

func metar(station string, observed time.Time) wx.Metar {
	return wx.Metar{Station: station, Observed: observed}
}

func TestReplaceMetars(t *testing.T) {
	m := NewMemory()
	fresh := m.ReplaceMetars([]wx.Metar{metar("KLZU", t0), metar("KATL", t0)}, t0)
	if len(fresh) != 2 || !m.Loaded(Metars) {
		t.Fatalf("first load: %d fresh, loaded %v", len(fresh), m.Loaded(Metars))
	}
	// KLZU unchanged, KATL newer, KPDK new; KZZZ was never there.
	fresh = m.ReplaceMetars([]wx.Metar{metar("KLZU", t0), metar("KATL", t0.Add(time.Hour)), metar("KPDK", t0)}, t0.Add(time.Hour))
	if len(fresh) != 2 {
		t.Errorf("second load: %d fresh, want 2", len(fresh))
	}
	// KATL drops out of the file: its last METAR is kept...
	m.ReplaceMetars([]wx.Metar{metar("KLZU", t0.Add(2*time.Hour))}, t0.Add(2*time.Hour))
	if _, ok := m.Metar("KATL"); !ok {
		t.Error("KATL dropped as soon as it left the file")
	}
	// ...until it is older than KeepMetarsFor.
	m.ReplaceMetars([]wx.Metar{metar("KLZU", t0.Add(26*time.Hour))}, t0.Add(26*time.Hour))
	if _, ok := m.Metar("KATL"); ok {
		t.Error("KATL kept after a day")
	}
	if got := m.AllMetars(); len(got) != 1 || got[0].Station != "KLZU" {
		t.Errorf("all: %+v", got)
	}
}

func TestReplaceTAFsDropsExpired(t *testing.T) {
	m := NewMemory()
	m.ReplaceTAFs([]wx.TAF{{Station: "KATL", Issued: t0, ValidTo: t0.Add(24 * time.Hour)}}, t0)
	if fresh := m.ReplaceTAFs(nil, t0.Add(time.Hour)); len(fresh) != 0 {
		t.Errorf("fresh %d", len(fresh))
	}
	if _, ok := m.TAF("KATL"); !ok {
		t.Error("unexpired TAF dropped")
	}
	m.ReplaceTAFs(nil, t0.Add(25*time.Hour))
	if _, ok := m.TAF("KATL"); ok {
		t.Error("expired TAF kept")
	}
}

func TestResolve(t *testing.T) {
	m := NewMemory()
	m.ReplaceStations([]wx.Station{
		{ICAO: "KLZU", FAA: "LZU", IATA: "LZU"},
		{ICAO: "K18A", FAA: "18A"},
	}, t0)
	m.ReplaceMetars([]wx.Metar{metar("KPDK", t0)}, t0)
	for in, want := range map[string]string{
		"KLZU": "KLZU", "lzu": "KLZU", " LZU ": "KLZU", "18A": "K18A", "pdk": "KPDK", "KZZZ": "KZZZ",
	} {
		if got := m.Resolve(in); got != want {
			t.Errorf("Resolve(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestStatus(t *testing.T) {
	m := NewMemory()
	m.ReplaceStations([]wx.Station{{ICAO: "KLZU"}}, t0)
	m.MarkError(Stations, errTest("boom"), t0.Add(time.Minute))
	if s := m.Status(Stations); s.LastError != "boom" || s.Count != 1 {
		t.Errorf("after error: %+v", s)
	}
	m.MarkChecked(Stations, t0.Add(2*time.Minute))
	if s := m.Status(Stations); s.LastError != "" || !s.Checked.Equal(t0.Add(2*time.Minute)) || !s.Updated.Equal(t0) {
		t.Errorf("after check: %+v", s)
	}
}

type errTest string

func (e errTest) Error() string { return string(e) }
