// Package awc fetches and parses the aviationweather.gov cache files: every
// station's latest METAR (CSV), every current TAF (XML) and the station list
// (JSON). The cache files carry the whole data set in one request each, which
// is what aviationweather.gov asks bulk users to use instead of the per-station
// API.
package awc

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/starfireaviation/weather/internal/wx"
)

// ParseMetars reads metars.cache.csv. Columns are found by header name, so
// added or reordered columns don't break it. Rows that can't be read are
// skipped and counted in skipped.
func ParseMetars(r io.Reader) (metars []wx.Metar, skipped int, err error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	cr.ReuseRecord = true

	var header []string
	for {
		rec, err := cr.Read()
		if err != nil {
			return nil, 0, fmt.Errorf("metars: header: %w", err)
		}
		// Older versions of the file had a few lines of preamble first.
		if len(rec) > 1 && rec[0] == "raw_text" {
			header = append([]string(nil), rec...)
			break
		}
	}
	col := map[string]int{}
	var coverCols, baseCols []int
	for i, name := range header {
		switch name {
		case "sky_cover":
			coverCols = append(coverCols, i)
		case "cloud_base_ft_agl":
			baseCols = append(baseCols, i)
		default:
			if _, dup := col[name]; !dup {
				col[name] = i
			}
		}
	}
	for _, need := range []string{"raw_text", "station_id", "observation_time"} {
		if _, ok := col[need]; !ok {
			return nil, 0, fmt.Errorf("metars: no %s column", need)
		}
	}

	for {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, 0, fmt.Errorf("metars: %w", err)
		}
		get := func(name string) string {
			if i, ok := col[name]; ok && i < len(rec) {
				return strings.TrimSpace(rec[i])
			}
			return ""
		}
		m, ok := metarFromRow(get, rec, coverCols, baseCols)
		if !ok {
			skipped++
			continue
		}
		metars = append(metars, m)
	}
	return metars, skipped, nil
}

var vrbWind = regexp.MustCompile(`\bVRB\d{2,3}(G\d{2,3})?(KT|MPS)\b`)

func metarFromRow(get func(string) string, rec []string, coverCols, baseCols []int) (wx.Metar, bool) {
	obs, err := time.Parse(time.RFC3339, get("observation_time"))
	station := strings.ToUpper(get("station_id"))
	if err != nil || station == "" {
		return wx.Metar{}, false
	}
	m := wx.Metar{
		Station:     station,
		Type:        get("metar_type"),
		Raw:         get("raw_text"),
		Observed:    obs.UTC(),
		ElevationM:  float(get("elevation_m")),
		TempC:       float(get("temp_c")),
		DewpointC:   float(get("dewpoint_c")),
		WindSpeedKt: integer(get("wind_speed_kt")),
		WindGustKt:  integer(get("wind_gust_kt")),
		AltimInHg:   float(get("altim_in_hg")),
		Weather:     get("wx_string"),
	}
	if v := float(get("latitude")); v != nil {
		m.Lat = *v
	}
	if v := float(get("longitude")); v != nil {
		m.Lon = *v
	}
	// Variable wind is reported as direction 0; tell it apart from calm
	// (00000KT) and from north (36010KT) using the raw report.
	if vrbWind.MatchString(m.Raw) {
		m.WindVariable = true
	} else {
		m.WindDirDeg = integer(get("wind_dir_degrees"))
	}
	m.VisibilitySM, m.VisibilityPlus = visibility(get("visibility_statute_mi"))

	for i := range coverCols {
		cover := ""
		if coverCols[i] < len(rec) {
			cover = strings.TrimSpace(rec[coverCols[i]])
		}
		if cover == "" {
			continue
		}
		c := wx.Cloud{Cover: cover}
		if i < len(baseCols) && baseCols[i] < len(rec) {
			c.BaseFtAGL = integer(rec[baseCols[i]])
		}
		m.Clouds = append(m.Clouds, c)
	}
	m.VertVisFt = vertVis(m.Clouds, get("vert_vis_ft"))
	m.Derive()
	return m, true
}

// vertVis takes the vertical visibility from the obscured (OVX) layer's base,
// which is in feet. The CSV's vert_vis_ft column is in hundreds of feet
// (VV001 is "1"), so it is only used, scaled, when there is no OVX base.
func vertVis(clouds []wx.Cloud, column string) *int {
	for _, c := range clouds {
		if c.Cover == "OVX" && c.BaseFtAGL != nil {
			v := *c.BaseFtAGL
			return &v
		}
	}
	if v := integer(column); v != nil {
		ft := *v * 100
		return &ft
	}
	return nil
}

// visibility reads "10", "10+", "6+", "0.25" or "1/2".
func visibility(s string) (*float64, bool) {
	s = strings.TrimSpace(s)
	plus := strings.HasSuffix(s, "+")
	s = strings.TrimSuffix(s, "+")
	s = strings.TrimPrefix(s, "P")
	if s == "" {
		return nil, false
	}
	if num, den, ok := strings.Cut(s, "/"); ok {
		n, err1 := strconv.ParseFloat(num, 64)
		d, err2 := strconv.ParseFloat(den, 64)
		if err1 != nil || err2 != nil || d == 0 {
			return nil, false
		}
		v := n / d
		return &v, plus
	}
	return float(s), plus
}

func float(s string) *float64 {
	s = strings.TrimSpace(s)
	if s == "" || s == "null" {
		return nil
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return nil
	}
	return &v
}

func integer(s string) *int {
	f := float(s)
	if f == nil {
		return nil
	}
	v := int(*f + 0.5)
	if *f < 0 {
		v = int(*f - 0.5)
	}
	return &v
}
