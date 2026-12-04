package awc

import (
	"encoding/xml"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/starfireaviation/weather/internal/wx"
)

type tafResponse struct {
	Data struct {
		TAFs []tafXML `xml:"TAF"`
	} `xml:"data"`
}

type tafXML struct {
	Raw       string        `xml:"raw_text"`
	Station   string        `xml:"station_id"`
	Issued    string        `xml:"issue_time"`
	ValidFrom string        `xml:"valid_time_from"`
	ValidTo   string        `xml:"valid_time_to"`
	Lat       string        `xml:"latitude"`
	Lon       string        `xml:"longitude"`
	Forecasts []forecastXML `xml:"forecast"`
}

type forecastXML struct {
	From        string   `xml:"fcst_time_from"`
	To          string   `xml:"fcst_time_to"`
	Change      string   `xml:"change_indicator"`
	Becoming    string   `xml:"time_becoming"`
	Probability string   `xml:"probability"`
	WindDir     string   `xml:"wind_dir_degrees"`
	WindSpeed   string   `xml:"wind_speed_kt"`
	WindGust    string   `xml:"wind_gust_kt"`
	Visibility  string   `xml:"visibility_statute_mi"`
	Weather     string   `xml:"wx_string"`
	VertVis     string   `xml:"vert_vis_ft"`
	Sky         []skyXML `xml:"sky_condition"`
}

type skyXML struct {
	Cover string `xml:"sky_cover,attr"`
	Base  string `xml:"cloud_base_ft_agl,attr"`
	Type  string `xml:"cloud_type,attr"`
}

// ParseTAFs reads tafs.cache.xml. TAFs that can't be read are skipped and
// counted in skipped.
func ParseTAFs(r io.Reader) (tafs []wx.TAF, skipped int, err error) {
	var resp tafResponse
	if err := xml.NewDecoder(r).Decode(&resp); err != nil {
		return nil, 0, fmt.Errorf("tafs: %w", err)
	}
	for _, x := range resp.Data.TAFs {
		t, ok := tafFromXML(x)
		if !ok {
			skipped++
			continue
		}
		tafs = append(tafs, t)
	}
	return tafs, skipped, nil
}

func tafFromXML(x tafXML) (wx.TAF, bool) {
	issued, err1 := parseTime(x.Issued)
	from, err2 := parseTime(x.ValidFrom)
	to, err3 := parseTime(x.ValidTo)
	station := strings.ToUpper(strings.TrimSpace(x.Station))
	if err1 != nil || err2 != nil || err3 != nil || station == "" {
		return wx.TAF{}, false
	}
	t := wx.TAF{
		Station:   station,
		Raw:       strings.TrimSpace(x.Raw),
		Issued:    issued,
		ValidFrom: from,
		ValidTo:   to,
	}
	if v := float(x.Lat); v != nil {
		t.Lat = *v
	}
	if v := float(x.Lon); v != nil {
		t.Lon = *v
	}
	for _, fx := range x.Forecasts {
		f, ok := forecastFromXML(fx)
		if !ok {
			return wx.TAF{}, false
		}
		t.Forecasts = append(t.Forecasts, f)
	}
	t.SortForecasts()
	return t, true
}

func forecastFromXML(x forecastXML) (wx.Forecast, bool) {
	from, err1 := parseTime(x.From)
	to, err2 := parseTime(x.To)
	if err1 != nil || err2 != nil {
		return wx.Forecast{}, false
	}
	f := wx.Forecast{
		From:        from,
		To:          to,
		Change:      strings.TrimSpace(x.Change),
		Probability: integer(x.Probability),
		WindSpeedKt: integer(x.WindSpeed),
		WindGustKt:  integer(x.WindGust),
		Weather:     strings.TrimSpace(x.Weather),
		VertVisFt:   integer(x.VertVis),
	}
	if b := strings.TrimSpace(x.Becoming); b != "" {
		if bt, err := parseTime(b); err == nil {
			f.Becoming = &bt
		}
	}
	if strings.TrimSpace(x.WindDir) == "VRB" {
		f.WindVariable = true
	} else {
		f.WindDirDeg = integer(x.WindDir)
	}
	f.VisibilitySM, f.VisibilityPlus = visibility(x.Visibility)
	for _, s := range x.Sky {
		c := wx.Cloud{Cover: strings.TrimSpace(s.Cover), BaseFtAGL: integer(s.Base), Type: strings.TrimSpace(s.Type)}
		if c.Cover != "" {
			f.Clouds = append(f.Clouds, c)
		}
	}
	f.Category = wx.CategoryFor(f.VisibilitySM, wx.Ceiling(f.Clouds, f.VertVisFt))
	return f, true
}

func parseTime(s string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(s))
	return t.UTC(), err
}
