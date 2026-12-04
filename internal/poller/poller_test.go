package poller

import (
	"bytes"
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/starfireaviation/weather/internal/awc"
	"github.com/starfireaviation/weather/internal/metrics"
	"github.com/starfireaviation/weather/internal/store"
	"github.com/starfireaviation/weather/internal/wx"
)

func gz(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	w.Write(raw)
	w.Close()
	return b.Bytes()
}

type countingRecorder struct{ metars, tafs atomic.Int64 }

func (c *countingRecorder) RecordMetars(_ context.Context, m []wx.Metar) error {
	c.metars.Add(int64(len(m)))
	return nil
}

func (c *countingRecorder) RecordTAFs(_ context.Context, t []wx.TAF) error {
	c.tafs.Add(int64(len(t)))
	return nil
}

func TestFetchAll(t *testing.T) {
	files := map[string][]byte{
		awc.MetarsFile:   gz(t, "../awc/testdata/metars.csv"),
		awc.TAFsFile:     gz(t, "../awc/testdata/tafs.xml"),
		awc.StationsFile: gz(t, "../awc/testdata/stations.json"),
	}
	var down atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		if r.Header.Get("If-None-Match") == `"same"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"same"`)
		w.Write(files[r.URL.Path])
	}))
	defer srv.Close()

	mem := store.NewMemory()
	rec := &countingRecorder{}
	reg := metrics.New()
	now := time.Date(2026, 12, 4, 19, 35, 0, 0, time.UTC)
	p := &Poller{
		Client:   awc.NewClient(srv.URL, "test", 5*time.Second),
		Store:    mem,
		Recorder: rec,
		Metrics:  reg,
		Now:      func() time.Time { return now },
	}
	ctx := context.Background()
	for _, d := range store.Datasets {
		if err := p.Fetch(ctx, d); err != nil {
			t.Fatalf("%s: %v", d, err)
		}
	}
	if mem.Status(store.Metars).Count != 67 || mem.Status(store.TAFs).Count != 24 || mem.Status(store.Stations).Count != 73 {
		t.Errorf("counts: %+v %+v %+v", mem.Status(store.Metars), mem.Status(store.TAFs), mem.Status(store.Stations))
	}
	if rec.metars.Load() != 67 || rec.tafs.Load() != 24 {
		t.Errorf("recorded %d metars, %d tafs", rec.metars.Load(), rec.tafs.Load())
	}

	// Unchanged: a 304, nothing re-recorded.
	now = now.Add(time.Minute)
	if err := p.Fetch(ctx, store.Metars); err != nil {
		t.Fatal(err)
	}
	if st := mem.Status(store.Metars); !st.Checked.Equal(now) || st.Updated.Equal(now) {
		t.Errorf("after 304: %+v", st)
	}
	if rec.metars.Load() != 67 {
		t.Errorf("re-recorded on 304: %d", rec.metars.Load())
	}

	// Upstream down: an error, and the METARs are still there.
	down.Store(true)
	if err := p.Fetch(ctx, store.Metars); err == nil {
		t.Fatal("no error while upstream is down")
	}
	if _, ok := mem.Metar("KLZU"); !ok || mem.Status(store.Metars).LastError == "" {
		t.Errorf("after failure: KLZU kept %v, status %+v", ok, mem.Status(store.Metars))
	}
}
