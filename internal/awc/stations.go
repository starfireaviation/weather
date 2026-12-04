package awc

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/starfireaviation/weather/internal/wx"
)

type stationJSON struct {
	ID       string   `json:"id"`
	ICAO     string   `json:"icaoId"`
	IATA     string   `json:"iataId"`
	FAA      string   `json:"faaId"`
	Site     string   `json:"site"`
	Lat      float64  `json:"lat"`
	Lon      float64  `json:"lon"`
	Elev     *float64 `json:"elev"`
	State    string   `json:"state"`
	Country  string   `json:"country"`
	SiteType []string `json:"siteType"`
}

// ParseStations reads stations.cache.json. A few reporting sites have no
// icaoId but report under their id (K1D3); entries with neither an ICAO id nor
// any reports are skipped and counted in skipped.
func ParseStations(r io.Reader) (stations []wx.Station, skipped int, err error) {
	var raw []stationJSON
	if err := json.NewDecoder(r).Decode(&raw); err != nil {
		return nil, 0, fmt.Errorf("stations: %w", err)
	}
	for _, s := range raw {
		icao := strings.ToUpper(strings.TrimSpace(s.ICAO))
		if icao == "" && len(s.SiteType) > 0 {
			icao = strings.ToUpper(strings.TrimSpace(s.ID))
		}
		if icao == "" {
			skipped++
			continue
		}
		stations = append(stations, wx.Station{
			ICAO:       icao,
			IATA:       strings.TrimSpace(s.IATA),
			FAA:        strings.TrimSpace(s.FAA),
			Name:       strings.TrimSpace(s.Site),
			State:      strings.TrimSpace(s.State),
			Country:    strings.TrimSpace(s.Country),
			Lat:        s.Lat,
			Lon:        s.Lon,
			ElevationM: s.Elev,
			Reports:    s.SiteType,
		})
	}
	return stations, skipped, nil
}
