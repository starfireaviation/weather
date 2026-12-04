package wx

import (
	"sort"
	"time"
)

// Change indicators of TAF forecast groups.
const (
	ChangeNone  = ""      // the initial group
	ChangeFM    = "FM"    // from: replaces everything
	ChangeBECMG = "BECMG" // becoming: changes the listed elements
	ChangeTEMPO = "TEMPO" // temporary fluctuations
	ChangePROB  = "PROB"  // probability (30 or 40 %)
)

// TAF is a terminal aerodrome forecast.
type TAF struct {
	Station   string     `json:"station"`
	Raw       string     `json:"raw"`
	Issued    time.Time  `json:"issued"`
	ValidFrom time.Time  `json:"validFrom"`
	ValidTo   time.Time  `json:"validTo"`
	Lat       float64    `json:"lat"`
	Lon       float64    `json:"lon"`
	Forecasts []Forecast `json:"forecasts"`
}

// Forecast is one group of a TAF. Elements a BECMG, TEMPO or PROB group does
// not mention are nil or empty.
type Forecast struct {
	From        time.Time  `json:"from"`
	To          time.Time  `json:"to"`
	Change      string     `json:"change,omitempty"`
	Becoming    *time.Time `json:"becoming,omitempty"`
	Probability *int       `json:"probability,omitempty"`

	WindDirDeg     *int     `json:"windDirDeg,omitempty"`
	WindVariable   bool     `json:"windVariable,omitempty"`
	WindSpeedKt    *int     `json:"windSpeedKt,omitempty"`
	WindGustKt     *int     `json:"windGustKt,omitempty"`
	VisibilitySM   *float64 `json:"visibilitySm,omitempty"`
	VisibilityPlus bool     `json:"visibilityPlus,omitempty"`
	Weather        string   `json:"weather,omitempty"`
	Clouds         []Cloud  `json:"clouds,omitempty"`
	VertVisFt      *int     `json:"vertVisFt,omitempty"`

	// Category comes from this group's own elements only, so a change group
	// that leaves out visibility or clouds may be Unknown; use TAF.At for the
	// conditions at a given time.
	Category Category `json:"category"`
}

// SortForecasts puts the groups in time order (upstream does not).
func (t *TAF) SortForecasts() {
	sort.SliceStable(t.Forecasts, func(i, j int) bool {
		return t.Forecasts[i].From.Before(t.Forecasts[j].From)
	})
}

// Conditions are the forecast conditions at one moment.
type Conditions struct {
	At time.Time `json:"at"`
	// Prevailing holds the merged elements of the FM (or initial) group in
	// force plus any BECMG changes complete by At.
	Prevailing Forecast `json:"prevailing"`
	CeilingFt  *int     `json:"ceilingFt,omitempty"`
	Category   Category `json:"category"`
	// WorstCategory also counts TEMPO and PROB groups in force at At.
	WorstCategory Category `json:"worstCategory"`
	Flags         Flags    `json:"flags"`
	// ThunderstormPossible: a TEMPO or PROB group in force has TS.
	ThunderstormPossible bool `json:"thunderstormPossible"`
}

// At returns the forecast conditions at time at, or false when at is outside
// the TAF's valid period.
func (t TAF) At(at time.Time) (Conditions, bool) {
	if at.Before(t.ValidFrom) || !at.Before(t.ValidTo) {
		return Conditions{}, false
	}
	// The prevailing conditions start from the latest initial or FM group
	// that has begun. Upstream ends the initial group where the first BECMG
	// starts and stretches each BECMG to the next change, so the group's own
	// end time can't be used to decide whether it is still in force.
	var base *Forecast
	for i := range t.Forecasts {
		f := &t.Forecasts[i]
		if (f.Change == ChangeNone || f.Change == ChangeFM) && !at.Before(f.From) {
			if base == nil || !f.From.Before(base.From) {
				base = f
			}
		}
	}
	if base == nil {
		return Conditions{}, false
	}
	prev := *base
	prev.Clouds = append([]Cloud(nil), base.Clouds...)
	// Then each BECMG since that group, once its change is complete (at the
	// end of its transition period).
	for _, f := range t.Forecasts {
		if f.Change != ChangeBECMG || f.From.Before(base.From) || at.Before(f.From) {
			continue
		}
		done := f.From
		if f.Becoming != nil {
			done = *f.Becoming
		}
		if !at.Before(done) {
			prev = overlay(prev, f)
		}
	}
	prev.Category = CategoryFor(prev.VisibilitySM, Ceiling(prev.Clouds, prev.VertVisFt))

	c := Conditions{
		At:            at,
		Prevailing:    prev,
		CeilingFt:     Ceiling(prev.Clouds, prev.VertVisFt),
		Category:      prev.Category,
		WorstCategory: prev.Category,
		Flags:         FlagsFor(prev.Weather, ""),
	}
	for _, f := range t.Forecasts {
		if (f.Change != ChangeTEMPO && f.Change != ChangePROB) || !inForce(f, at) {
			continue
		}
		o := overlay(prev, f)
		c.WorstCategory = Worse(c.WorstCategory, CategoryFor(o.VisibilitySM, Ceiling(o.Clouds, o.VertVisFt)))
		if FlagsFor(f.Weather, "").Thunderstorm {
			c.ThunderstormPossible = true
		}
	}
	return c, true
}

func inForce(f Forecast, at time.Time) bool {
	return !at.Before(f.From) && at.Before(f.To)
}

// overlay applies the elements a change group mentions on top of base.
func overlay(base, g Forecast) Forecast {
	out := base
	if g.WindSpeedKt != nil {
		out.WindDirDeg, out.WindVariable, out.WindSpeedKt, out.WindGustKt =
			g.WindDirDeg, g.WindVariable, g.WindSpeedKt, g.WindGustKt
	}
	if g.VisibilitySM != nil {
		out.VisibilitySM, out.VisibilityPlus = g.VisibilitySM, g.VisibilityPlus
	}
	switch g.Weather {
	case "":
	case "NSW": // no significant weather
		out.Weather = ""
	default:
		out.Weather = g.Weather
	}
	if len(g.Clouds) > 0 || g.VertVisFt != nil {
		out.Clouds, out.VertVisFt = g.Clouds, g.VertVisFt
	}
	return out
}
