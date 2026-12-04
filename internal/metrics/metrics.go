// Package metrics keeps a few counters and gauges and writes them in the
// Prometheus text format, without pulling in the Prometheus client library.
package metrics

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
)

// Registry holds named metrics with labels.
type Registry struct {
	mu     sync.Mutex
	help   map[string]string
	kinds  map[string]string
	values map[string]map[string]float64 // name -> rendered labels -> value
	funcs  []func(*Registry)
}

// New returns an empty registry.
func New() *Registry {
	return &Registry{help: map[string]string{}, kinds: map[string]string{}, values: map[string]map[string]float64{}}
}

// Describe declares a metric: kind is "counter" or "gauge".
func (r *Registry) Describe(name, kind, help string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.help[name], r.kinds[name] = help, kind
	if r.values[name] == nil {
		r.values[name] = map[string]float64{}
	}
}

// Add adds delta to a counter.
func (r *Registry) Add(name string, delta float64, labels ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.series(name)[renderLabels(labels)] += delta
}

// Set sets a gauge.
func (r *Registry) Set(name string, value float64, labels ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.series(name)[renderLabels(labels)] = value
}

// OnCollect registers f to refresh gauges just before they are written.
func (r *Registry) OnCollect(f func(*Registry)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.funcs = append(r.funcs, f)
}

func (r *Registry) series(name string) map[string]float64 {
	if r.values[name] == nil {
		r.values[name] = map[string]float64{}
	}
	return r.values[name]
}

// WriteTo writes every metric in the Prometheus text format.
func (r *Registry) WriteTo(w io.Writer) (int64, error) {
	r.mu.Lock()
	funcs := append([]func(*Registry){}, r.funcs...)
	r.mu.Unlock()
	for _, f := range funcs {
		f(r)
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	names := make([]string, 0, len(r.values))
	for n := range r.values {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, n := range names {
		if h := r.help[n]; h != "" {
			fmt.Fprintf(&b, "# HELP %s %s\n", n, h)
		}
		if k := r.kinds[n]; k != "" {
			fmt.Fprintf(&b, "# TYPE %s %s\n", n, k)
		}
		series := r.values[n]
		keys := make([]string, 0, len(series))
		for k := range series {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&b, "%s%s %g\n", n, k, series[k])
		}
	}
	n, err := io.WriteString(w, b.String())
	return int64(n), err
}

// renderLabels turns "k1", "v1", "k2", "v2" into {k1="v1",k2="v2"}.
func renderLabels(kv []string) string {
	if len(kv) == 0 {
		return ""
	}
	parts := make([]string, 0, len(kv)/2)
	for i := 0; i+1 < len(kv); i += 2 {
		v := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(kv[i+1])
		parts = append(parts, kv[i]+`="`+v+`"`)
	}
	return "{" + strings.Join(parts, ",") + "}"
}
