package wx

import (
	"testing"
	"time"
)

func ip(v int) *int             { return &v }
func fp(v float64) *float64     { return &v }
func tp(t time.Time) *time.Time { return &t }

func TestCategoryFor(t *testing.T) {
	tests := []struct {
		name string
		vis  *float64
		ceil *int
		want Category
	}{
		{"nothing", nil, nil, Unknown},
		{"clear and 10", fp(10), nil, VFR},
		{"ceiling 3100", fp(10), ip(3100), VFR},
		{"ceiling 3000 is MVFR", fp(10), ip(3000), MVFR},
		{"ceiling 1000 is MVFR", fp(10), ip(1000), MVFR},
		{"ceiling 999 is IFR", fp(10), ip(999), IFR},
		{"ceiling 500 is IFR", fp(10), ip(500), IFR},
		{"ceiling 400 is LIFR", fp(10), ip(400), LIFR},
		{"vis 5 is MVFR", fp(5), nil, MVFR},
		{"vis 3 is MVFR", fp(3), nil, MVFR},
		{"vis 2.5 is IFR", fp(2.5), nil, IFR},
		{"vis 1 is IFR", fp(1), nil, IFR},
		{"vis 0.75 is LIFR", fp(0.75), nil, LIFR},
		{"worse of the two", fp(2), ip(2500), IFR},
		{"ceiling only", nil, ip(2500), MVFR},
	}
	for _, tt := range tests {
		if got := CategoryFor(tt.vis, tt.ceil); got != tt.want {
			t.Errorf("%s: got %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestCeiling(t *testing.T) {
	clouds := []Cloud{{Cover: "FEW", BaseFtAGL: ip(200)}, {Cover: "BKN", BaseFtAGL: ip(1500)}, {Cover: "OVC", BaseFtAGL: ip(900)}}
	if c := Ceiling(clouds, nil); c == nil || *c != 900 {
		t.Errorf("ceiling = %v, want 900", c)
	}
	if c := Ceiling([]Cloud{{Cover: "SCT", BaseFtAGL: ip(500)}}, nil); c != nil {
		t.Errorf("scattered layer made a ceiling: %d", *c)
	}
	if c := Ceiling(nil, ip(100)); c == nil || *c != 100 {
		t.Errorf("vertical visibility ceiling = %v, want 100", c)
	}
}

func TestFlagsFor(t *testing.T) {
	tests := []struct {
		weather, raw string
		want         Flags
	}{
		{"-RA BR", "METAR KXXX ... RMK AO2", Flags{}},
		{"RA BR", "SPECI KLZU 041924Z ... RMK AO2 LTG DSNT E", Flags{Lightning: true}},
		{"+TSRA", "", Flags{Thunderstorm: true, Lightning: true}},
		{"VCTS", "", Flags{Thunderstorm: true, Lightning: true}},
		{"-FZRA BR", "", Flags{Freezing: true}},
		{"FZFG", "", Flags{Freezing: true, Fog: true}},
		{"-SHSN", "", Flags{Snow: true}},
	}
	for _, tt := range tests {
		if got := FlagsFor(tt.weather, tt.raw); got != tt.want {
			t.Errorf("FlagsFor(%q, %q) = %+v, want %+v", tt.weather, tt.raw, got, tt.want)
		}
	}
}

func TestTAFAt(t *testing.T) {
	h := func(n int) time.Time {
		return time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC).Add(time.Duration(n) * time.Hour)
	}
	taf := TAF{
		Station:   "KTST",
		ValidFrom: h(18),
		ValidTo:   h(42),
		Forecasts: []Forecast{
			// Out of order on purpose: upstream does not sort them.
			{From: h(30), To: h(42), Change: ChangeFM, WindSpeedKt: ip(5), VisibilitySM: fp(6), VisibilityPlus: true,
				Clouds: []Cloud{{Cover: "SCT", BaseFtAGL: ip(4000)}}},
			{From: h(18), To: h(30), WindSpeedKt: ip(8), VisibilitySM: fp(4), Weather: "-RA",
				Clouds: []Cloud{{Cover: "BKN", BaseFtAGL: ip(2500)}}},
			{From: h(20), To: h(22), Change: ChangeTEMPO, VisibilitySM: fp(1.5), Weather: "TSRA",
				Clouds: []Cloud{{Cover: "OVC", BaseFtAGL: ip(1500), Type: "CB"}}},
			{From: h(24), To: h(26), Change: ChangeBECMG, Becoming: tp(h(26)), Clouds: []Cloud{{Cover: "OVC", BaseFtAGL: ip(800)}}},
			{From: h(36), To: h(42), Change: ChangeBECMG, Becoming: tp(h(38)), Weather: "NSW"},
		},
	}
	taf.SortForecasts()

	if _, ok := taf.At(h(17)); ok {
		t.Error("conditions before the valid period")
	}
	c, ok := taf.At(h(19))
	if !ok || c.Category != MVFR || c.WorstCategory != MVFR || c.ThunderstormPossible {
		t.Errorf("19Z: %+v", c)
	}
	c, _ = taf.At(h(21))
	if c.Category != MVFR || c.WorstCategory != IFR || !c.ThunderstormPossible || c.Flags.Thunderstorm {
		t.Errorf("21Z (TEMPO TSRA): category %s worst %s possible %v", c.Category, c.WorstCategory, c.ThunderstormPossible)
	}
	c, _ = taf.At(h(25))
	if c.Category != MVFR {
		t.Errorf("25Z (BECMG not finished): %s, want MVFR", c.Category)
	}
	c, _ = taf.At(h(27))
	if c.Category != IFR || c.CeilingFt == nil || *c.CeilingFt != 800 || c.Prevailing.Weather != "-RA" {
		t.Errorf("27Z (after BECMG OVC008): %s ceiling %v weather %q", c.Category, c.CeilingFt, c.Prevailing.Weather)
	}
	c, _ = taf.At(h(31))
	if c.Category != VFR {
		t.Errorf("31Z (FM group): %s, want VFR", c.Category)
	}
	if _, ok := taf.At(h(42)); ok {
		t.Error("conditions at the end of the valid period")
	}
}

// Upstream ends the initial group where the first BECMG starts and stretches
// each BECMG to the next change, as in
// "TAF NZCH 041912Z 0419/0524 01015KT CAVOK BECMG 0420/0422 32020G30KT
// BECMG 0506/0508 26005KT".
func TestTAFAtUpstreamBECMGLayout(t *testing.T) {
	h := func(n int) time.Time {
		return time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC).Add(time.Duration(n) * time.Hour)
	}
	taf := TAF{
		ValidFrom: h(19),
		ValidTo:   h(48),
		Forecasts: []Forecast{
			{From: h(19), To: h(20), WindDirDeg: ip(10), WindSpeedKt: ip(15), VisibilitySM: fp(6), VisibilityPlus: true},
			{From: h(20), To: h(30), Change: ChangeBECMG, Becoming: tp(h(22)), WindDirDeg: ip(320), WindSpeedKt: ip(20), WindGustKt: ip(30)},
			{From: h(30), To: h(48), Change: ChangeBECMG, Becoming: tp(h(32)), WindDirDeg: ip(260), WindSpeedKt: ip(5)},
		},
	}
	for _, tt := range []struct {
		at        int
		speed     int
		gust      bool
		wantFound bool
	}{
		{19, 15, false, true},
		{21, 15, false, true}, // first BECMG still in transition
		{23, 20, true, true},
		{33, 5, false, true},
	} {
		c, ok := taf.At(h(tt.at))
		if ok != tt.wantFound {
			t.Fatalf("%dZ: found %v", tt.at, ok)
		}
		if *c.Prevailing.WindSpeedKt != tt.speed || (c.Prevailing.WindGustKt != nil) != tt.gust {
			t.Errorf("%dZ: wind %d gust %v", tt.at, *c.Prevailing.WindSpeedKt, c.Prevailing.WindGustKt)
		}
		if c.Category != VFR {
			t.Errorf("%dZ: category %s, want VFR (visibility carried from the initial group)", tt.at, c.Category)
		}
	}
}
