// Package poller keeps the store up to date from aviationweather.gov: METARs
// every minute, TAFs every few minutes and the station list daily.
package poller

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"time"

	"github.com/starfireaviation/weather/internal/awc"
	"github.com/starfireaviation/weather/internal/metrics"
	"github.com/starfireaviation/weather/internal/store"
)

// Intervals are how often each data set is fetched.
type Intervals struct {
	Metars   time.Duration
	TAFs     time.Duration
	Stations time.Duration
}

// Poller fetches each data set on its own schedule.
type Poller struct {
	Client    *awc.Client
	Store     *store.Memory
	Recorder  store.Recorder
	Metrics   *metrics.Registry
	Log       *slog.Logger
	Intervals Intervals
	// Now is the clock (time.Now when nil).
	Now func() time.Time
}

// Run fetches every data set once, then on its interval, until ctx ends.
// A failed fetch is retried sooner (after a quarter of the interval, at least
// 15 seconds), and the data already held keeps being served.
func (p *Poller) Run(ctx context.Context) {
	if p.Metrics != nil {
		p.Metrics.Describe("weather_upstream_fetches_total", "counter", "Fetches of aviationweather.gov cache files by data set and result (updated, unchanged, error).")
		p.Metrics.Describe("weather_upstream_skipped_records_total", "counter", "Upstream records that could not be read.")
		p.Metrics.Describe("weather_recorder_errors_total", "counter", "Errors handing new records to the history recorder.")
	}
	done := make(chan struct{}, len(store.Datasets))
	for _, d := range store.Datasets {
		go func() {
			p.loop(ctx, d)
			done <- struct{}{}
		}()
	}
	for range store.Datasets {
		<-done
	}
}

func (p *Poller) loop(ctx context.Context, d store.Dataset) {
	interval := p.interval(d)
	retry := max(interval/4, 15*time.Second)
	for {
		wait := interval
		if err := p.Fetch(ctx, d); err != nil {
			if ctx.Err() != nil {
				return
			}
			wait = min(retry, interval)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func (p *Poller) interval(d store.Dataset) time.Duration {
	switch d {
	case store.Metars:
		return p.Intervals.Metars
	case store.TAFs:
		return p.Intervals.TAFs
	default:
		return p.Intervals.Stations
	}
}

func (p *Poller) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

// Fetch fetches one data set now and updates the store.
func (p *Poller) Fetch(ctx context.Context, d store.Dataset) error {
	start := p.now()
	var file string
	var parse func(io.Reader) error
	var count, skipped, fresh int
	switch d {
	case store.Metars:
		file = awc.MetarsFile
		parse = func(r io.Reader) error {
			metars, sk, err := awc.ParseMetars(r)
			if err != nil {
				return err
			}
			if len(metars) == 0 {
				return errors.New("metars: file has no reports")
			}
			skipped, count = sk, len(metars)
			newOnes := p.Store.ReplaceMetars(metars, p.now())
			fresh = len(newOnes)
			p.record(d, func() error { return p.recorder().RecordMetars(ctx, newOnes) })
			return nil
		}
	case store.TAFs:
		file = awc.TAFsFile
		parse = func(r io.Reader) error {
			tafs, sk, err := awc.ParseTAFs(r)
			if err != nil {
				return err
			}
			if len(tafs) == 0 {
				return errors.New("tafs: file has no forecasts")
			}
			skipped, count = sk, len(tafs)
			newOnes := p.Store.ReplaceTAFs(tafs, p.now())
			fresh = len(newOnes)
			p.record(d, func() error { return p.recorder().RecordTAFs(ctx, newOnes) })
			return nil
		}
	default:
		file = awc.StationsFile
		parse = func(r io.Reader) error {
			stations, sk, err := awc.ParseStations(r)
			if err != nil {
				return err
			}
			if len(stations) == 0 {
				return errors.New("stations: file has no stations")
			}
			skipped, count = sk, len(stations)
			p.Store.ReplaceStations(stations, p.now())
			return nil
		}
	}

	err := p.Client.Fetch(ctx, file, parse)
	switch {
	case errors.Is(err, awc.ErrNotModified):
		p.Store.MarkChecked(d, p.now())
		p.count(d, "unchanged")
		p.log().Debug("upstream unchanged", "dataset", d)
		return nil
	case err != nil:
		p.Store.MarkError(d, err, p.now())
		p.count(d, "error")
		p.log().Warn("upstream fetch failed; serving the data already held", "dataset", d, "err", err)
		return err
	}
	p.count(d, "updated")
	if skipped > 0 && p.Metrics != nil {
		p.Metrics.Add("weather_upstream_skipped_records_total", float64(skipped), "dataset", string(d))
	}
	p.log().Info("updated", "dataset", d, "records", count, "new", fresh, "skipped", skipped, "took", p.now().Sub(start).Round(time.Millisecond))
	return nil
}

func (p *Poller) record(d store.Dataset, f func() error) {
	if err := f(); err != nil {
		p.log().Error("history recorder failed", "dataset", d, "err", err)
		if p.Metrics != nil {
			p.Metrics.Add("weather_recorder_errors_total", 1, "dataset", string(d))
		}
	}
}

func (p *Poller) recorder() store.Recorder {
	if p.Recorder == nil {
		return store.NopRecorder{}
	}
	return p.Recorder
}

func (p *Poller) count(d store.Dataset, result string) {
	if p.Metrics != nil {
		p.Metrics.Add("weather_upstream_fetches_total", 1, "dataset", string(d), "result", result)
	}
}

func (p *Poller) log() *slog.Logger {
	if p.Log == nil {
		return slog.Default()
	}
	return p.Log
}
