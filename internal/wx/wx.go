// Package wx holds the weather types the service stores and serves, and the
// rules derived from them: flight category, ceiling and weather flags.
package wx

import (
	"strings"
	"time"
)

// Category is a flight category, worked out from ceiling and visibility.
type Category string

// Flight categories, from best to worst. Unknown means there was not enough
// data to decide.
const (
	Unknown Category = ""
	VFR     Category = "VFR"
	MVFR    Category = "MVFR"
	IFR     Category = "IFR"
	LIFR    Category = "LIFR"
)

// severity orders categories so the worse of two can be picked.
func (c Category) severity() int {
	switch c {
	case VFR:
		return 1
	case MVFR:
		return 2
	case IFR:
		return 3
	case LIFR:
		return 4
	}
	return 0
}

// Worse returns whichever of a and b is the worse category. Unknown loses to
// any known category.
func Worse(a, b Category) Category {
	if b.severity() > a.severity() {
		return b
	}
	return a
}

// Cloud is one reported sky layer.
type Cloud struct {
	// Cover is SKC, CLR, NCD, NSC, FEW, SCT, BKN, OVC or OVX (sky obscured).
	Cover string `json:"cover"`
	// BaseFtAGL is the layer base in feet above ground, if reported.
	BaseFtAGL *int `json:"baseFtAgl,omitempty"`
	// Type is CB or TCU when reported.
	Type string `json:"type,omitempty"`
}

// Flags are yes/no conditions picked out of the report, for displays such as
// LED maps that flash or blink on them.
type Flags struct {
	// Thunderstorm: TS in present weather, including VCTS.
	Thunderstorm bool `json:"thunderstorm"`
	// Lightning: a thunderstorm, or LTG anywhere in the report (remarks too).
	Lightning bool `json:"lightning"`
	// Freezing: freezing precipitation or fog (FZ).
	Freezing bool `json:"freezing"`
	// Snow: SN, SG or SH..SN in present weather.
	Snow bool `json:"snow"`
	// Fog: FG in present weather (BR, mist, does not count).
	Fog bool `json:"fog"`
}

// Metar is one surface observation (METAR or SPECI) for a station.
type Metar struct {
	Station  string    `json:"station"`
	Type     string    `json:"type"` // METAR or SPECI
	Raw      string    `json:"raw"`
	Observed time.Time `json:"observed"`

	Lat        float64  `json:"lat"`
	Lon        float64  `json:"lon"`
	ElevationM *float64 `json:"elevationM,omitempty"`

	TempC     *float64 `json:"tempC,omitempty"`
	DewpointC *float64 `json:"dewpointC,omitempty"`

	// WindDirDeg is nil when the wind is variable (VRB) or missing.
	WindDirDeg   *int `json:"windDirDeg,omitempty"`
	WindVariable bool `json:"windVariable,omitempty"`
	WindSpeedKt  *int `json:"windSpeedKt,omitempty"`
	WindGustKt   *int `json:"windGustKt,omitempty"`

	// VisibilitySM is in statute miles; VisibilityPlus means "or more"
	// (10+, P6SM).
	VisibilitySM   *float64 `json:"visibilitySm,omitempty"`
	VisibilityPlus bool     `json:"visibilityPlus,omitempty"`

	AltimInHg *float64 `json:"altimInHg,omitempty"`
	// Weather is the present-weather string, e.g. "-RA BR".
	Weather   string  `json:"weather,omitempty"`
	Clouds    []Cloud `json:"clouds,omitempty"`
	VertVisFt *int    `json:"vertVisFt,omitempty"`
	CeilingFt *int    `json:"ceilingFt,omitempty"`

	Category Category `json:"category"`
	Flags    Flags    `json:"flags"`
}

// Derive fills in CeilingFt, Category and Flags from the other fields.
func (m *Metar) Derive() {
	m.CeilingFt = Ceiling(m.Clouds, m.VertVisFt)
	m.Category = CategoryFor(m.VisibilitySM, m.CeilingFt)
	m.Flags = FlagsFor(m.Weather, m.Raw)
}

// Station is a reporting site from the aviationweather.gov station list.
type Station struct {
	ICAO       string   `json:"icao"`
	IATA       string   `json:"iata,omitempty"`
	FAA        string   `json:"faa,omitempty"`
	Name       string   `json:"name"`
	State      string   `json:"state,omitempty"`
	Country    string   `json:"country,omitempty"`
	Lat        float64  `json:"lat"`
	Lon        float64  `json:"lon"`
	ElevationM *float64 `json:"elevationM,omitempty"`
	// Reports lists what the site issues: METAR, TAF, ...
	Reports []string `json:"reports,omitempty"`
}

// Ceiling is the lowest broken, overcast or obscured layer, or the vertical
// visibility into an obscuration when no obscured layer has a base. Nil means
// no ceiling (or none reported).
func Ceiling(clouds []Cloud, vertVisFt *int) *int {
	var lowest *int
	for _, c := range clouds {
		switch c.Cover {
		case "BKN", "OVC", "OVX":
			if c.BaseFtAGL != nil && (lowest == nil || *c.BaseFtAGL < *lowest) {
				v := *c.BaseFtAGL
				lowest = &v
			}
		}
	}
	if lowest == nil && vertVisFt != nil {
		v := *vertVisFt
		lowest = &v
	}
	return lowest
}

// CategoryFor applies the FAA flight-category thresholds:
//
//	LIFR  ceiling below 500 ft, or visibility below 1 SM
//	IFR   ceiling 500 to below 1,000 ft, or visibility 1 to below 3 SM
//	MVFR  ceiling 1,000 to 3,000 ft, or visibility 3 to 5 SM
//	VFR   ceiling above 3,000 ft (or none) and visibility above 5 SM
//
// With no visibility, the category comes from the ceiling alone (it can only
// be that bad or worse); with neither, it is Unknown.
func CategoryFor(visSM *float64, ceilingFt *int) Category {
	byCeiling := Unknown
	if ceilingFt != nil {
		switch c := *ceilingFt; {
		case c < 500:
			byCeiling = LIFR
		case c < 1000:
			byCeiling = IFR
		case c <= 3000:
			byCeiling = MVFR
		default:
			byCeiling = VFR
		}
	}
	if visSM == nil {
		return byCeiling
	}
	byVis := VFR
	switch v := *visSM; {
	case v < 1:
		byVis = LIFR
	case v < 3:
		byVis = IFR
	case v <= 5:
		byVis = MVFR
	}
	if ceilingFt == nil {
		return byVis
	}
	return Worse(byCeiling, byVis)
}

// FlagsFor picks the flags out of a present-weather string and the raw report.
func FlagsFor(weather, raw string) Flags {
	var f Flags
	for _, tok := range strings.Fields(weather) {
		t := strings.TrimLeft(tok, "+-")
		t = strings.TrimPrefix(t, "VC")
		if strings.Contains(t, "TS") {
			f.Thunderstorm = true
		}
		if strings.HasPrefix(t, "FZ") {
			f.Freezing = true
		}
		if strings.Contains(t, "SN") || strings.Contains(t, "SG") {
			f.Snow = true
		}
		if strings.Contains(t, "FG") {
			f.Fog = true
		}
	}
	f.Lightning = f.Thunderstorm || containsWord(raw, "LTG")
	return f
}

// containsWord reports whether any space-separated token of s starts with
// prefix (LTG, LTGICCG, LTGCGIC ...).
func containsWord(s, prefix string) bool {
	for _, tok := range strings.Fields(s) {
		if strings.HasPrefix(tok, prefix) {
			return true
		}
	}
	return false
}
