// Package store keeps the latest weather in memory and defines the hooks that
// a history store (CloudNativePG) can fill in later without changing the API:
// a Recorder that receives every new observation and forecast, and a History
// that answers questions about the past.
package store

import (
	"context"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/starfireaviation/weather/internal/wx"
)

// Dataset names one of the upstream data sets.
type Dataset string

// The data sets the service keeps.
const (
	Metars   Dataset = "metars"
	TAFs     Dataset = "tafs"
	Stations Dataset = "stations"
)

// KeepMetarsFor is how long a station's last METAR is kept after the station
// drops out of the upstream file.
const KeepMetarsFor = 24 * time.Hour

// Datasets lists them in a fixed order.
var Datasets = []Dataset{Metars, TAFs, Stations}

// Recorder receives each observation and forecast the first time it is seen.
// The service runs with NopRecorder until history storage is added.
type Recorder interface {
	RecordMetars(ctx context.Context, metars []wx.Metar) error
	RecordTAFs(ctx context.Context, tafs []wx.TAF) error
}

// NopRecorder records nothing.
type NopRecorder struct{}

// RecordMetars does nothing.
func (NopRecorder) RecordMetars(context.Context, []wx.Metar) error { return nil }

// RecordTAFs does nothing.
func (NopRecorder) RecordTAFs(context.Context, []wx.TAF) error { return nil }

// History answers questions about past weather. It is nil until history
// storage is added, and the history endpoints answer 501 Not Implemented.
type History interface {
	MetarHistory(ctx context.Context, station string, from, to time.Time) ([]wx.Metar, error)
}

// Status describes one data set.
type Status struct {
	Count int `json:"count"`
	// Checked is the last time upstream was reached (whether or not the file
	// had changed); Updated is the last time the data changed.
	Checked   time.Time `json:"checked,omitzero"`
	Updated   time.Time `json:"updated,omitzero"`
	LastError string    `json:"lastError,omitempty"`
	ErrorAt   time.Time `json:"errorAt,omitzero"`
}

type snapshot struct {
	metars   map[string]wx.Metar
	tafs     map[string]wx.TAF
	stations map[string]wx.Station
	// faa maps FAA and IATA identifiers (LZU) to ICAO ones (KLZU).
	faa map[string]string
}

// Memory holds the latest METAR and TAF per station and the station list.
// Readers never block: each update swaps in a new snapshot.
type Memory struct {
	mu     sync.Mutex // serializes writers
	snap   atomic.Pointer[snapshot]
	status sync.Map // Dataset -> Status
}

// NewMemory returns an empty store.
func NewMemory() *Memory {
	m := &Memory{}
	m.snap.Store(&snapshot{
		metars:   map[string]wx.Metar{},
		tafs:     map[string]wx.TAF{},
		stations: map[string]wx.Station{},
		faa:      map[string]string{},
	})
	return m
}

func (m *Memory) update(f func(s *snapshot)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := *m.snap.Load()
	f(&next)
	m.snap.Store(&next)
}

// ReplaceMetars swaps in a new set of METARs and returns the ones that are new
// (a station not seen before, or a newer observation time). A station missing
// from the new set keeps its last METAR: the upstream file covers recent
// reports only, and an old observation flagged as stale is more useful to a
// map than none. METARs older than KeepMetarsFor are dropped.
func (m *Memory) ReplaceMetars(metars []wx.Metar, now time.Time) (fresh []wx.Metar) {
	m.update(func(s *snapshot) {
		next := make(map[string]wx.Metar, max(len(s.metars), len(metars)))
		for k, v := range s.metars {
			if now.Sub(v.Observed) < KeepMetarsFor {
				next[k] = v
			}
		}
		for _, mt := range metars {
			old, ok := next[mt.Station]
			if ok && !mt.Observed.After(old.Observed) {
				continue
			}
			next[mt.Station] = mt
			fresh = append(fresh, mt)
		}
		s.metars = next
	})
	m.markUpdated(Metars, len(m.snap.Load().metars), now)
	return fresh
}

// ReplaceTAFs swaps in the current TAFs and returns the new ones (by issue
// time). TAFs no longer in the upstream file are dropped once expired.
func (m *Memory) ReplaceTAFs(tafs []wx.TAF, now time.Time) (fresh []wx.TAF) {
	m.update(func(s *snapshot) {
		next := make(map[string]wx.TAF, len(tafs))
		for k, v := range s.tafs {
			if now.Before(v.ValidTo) {
				next[k] = v
			}
		}
		for _, t := range tafs {
			old, ok := next[t.Station]
			if ok && !t.Issued.After(old.Issued) {
				continue
			}
			next[t.Station] = t
			fresh = append(fresh, t)
		}
		s.tafs = next
	})
	m.markUpdated(TAFs, len(m.snap.Load().tafs), now)
	return fresh
}

// ReplaceStations swaps in a new station list.
func (m *Memory) ReplaceStations(stations []wx.Station, now time.Time) {
	m.update(func(s *snapshot) {
		s.stations = make(map[string]wx.Station, len(stations))
		s.faa = make(map[string]string, len(stations))
		for _, st := range stations {
			s.stations[st.ICAO] = st
		}
		// FAA and IATA ids only where they don't clash with an ICAO id.
		for _, st := range stations {
			for _, id := range []string{st.FAA, st.IATA} {
				id = strings.ToUpper(id)
				if _, clash := s.stations[id]; id != "" && !clash {
					if _, taken := s.faa[id]; !taken {
						s.faa[id] = st.ICAO
					}
				}
			}
		}
	})
	m.markUpdated(Stations, len(stations), now)
}

// Resolve turns a requested identifier into the ICAO id the data is kept
// under: KLZU, LZU and lzu all give KLZU. Unknown ids come back upper-cased.
func (m *Memory) Resolve(id string) string {
	id = strings.ToUpper(strings.TrimSpace(id))
	s := m.snap.Load()
	if _, ok := s.stations[id]; ok {
		return id
	}
	if _, ok := s.metars[id]; ok {
		return id
	}
	if icao, ok := s.faa[id]; ok {
		return icao
	}
	if len(id) == 3 {
		if _, ok := s.metars["K"+id]; ok {
			return "K" + id
		}
	}
	return id
}

// Metar returns the latest METAR for an ICAO id.
func (m *Memory) Metar(icao string) (wx.Metar, bool) {
	v, ok := m.snap.Load().metars[icao]
	return v, ok
}

// TAF returns the current TAF for an ICAO id.
func (m *Memory) TAF(icao string) (wx.TAF, bool) {
	v, ok := m.snap.Load().tafs[icao]
	return v, ok
}

// Station returns a station by ICAO id.
func (m *Memory) Station(icao string) (wx.Station, bool) {
	v, ok := m.snap.Load().stations[icao]
	return v, ok
}

// AllMetars returns every METAR, sorted by station.
func (m *Memory) AllMetars() []wx.Metar {
	return sortedValues(m.snap.Load().metars)
}

// AllTAFs returns every TAF, sorted by station.
func (m *Memory) AllTAFs() []wx.TAF {
	return sortedValues(m.snap.Load().tafs)
}

// AllStations returns every station, sorted by ICAO id.
func (m *Memory) AllStations() []wx.Station {
	return sortedValues(m.snap.Load().stations)
}

func sortedValues[V any](mp map[string]V) []V {
	keys := make([]string, 0, len(mp))
	for k := range mp {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]V, len(keys))
	for i, k := range keys {
		out[i] = mp[k]
	}
	return out
}

// Status returns a data set's status.
func (m *Memory) Status(d Dataset) Status {
	v, _ := m.status.Load(d)
	s, _ := v.(Status)
	return s
}

// Loaded reports whether a data set has been loaded at least once.
func (m *Memory) Loaded(d Dataset) bool {
	return !m.Status(d).Updated.IsZero()
}

// MarkChecked records that upstream was reached and the file had not changed.
func (m *Memory) MarkChecked(d Dataset, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.Status(d)
	s.Checked = now
	s.LastError = ""
	m.status.Store(d, s)
}

// MarkError records a failed fetch; the data already held is kept.
func (m *Memory) MarkError(d Dataset, err error, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.Status(d)
	s.LastError = err.Error()
	s.ErrorAt = now
	m.status.Store(d, s)
}

func (m *Memory) markUpdated(d Dataset, count int, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.Status(d)
	s.Count = count
	s.Checked = now
	s.Updated = now
	s.LastError = ""
	m.status.Store(d, s)
}
