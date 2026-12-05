// Package api serves the weather over HTTP: JSON under /v1, plus health,
// readiness, metrics and the OpenAPI description. In the cluster it sits
// behind https://api.starfireaviation.com/weather; Traefik strips the
// /weather prefix, so the service itself serves /v1/...
package api

import (
	_ "embed"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/starfireaviation/weather/internal/maps"
	"github.com/starfireaviation/weather/internal/metrics"
	"github.com/starfireaviation/weather/internal/store"
)

//go:embed openapi.yaml
var openAPI []byte

// Server holds what the handlers need.
type Server struct {
	Store *store.Memory
	// History is nil until history storage is added; the history endpoints
	// then answer 501.
	History store.History
	// Maps holds the map profiles; /v1/maps lists none when it is nil.
	Maps       *maps.Set
	Metrics    *metrics.Registry
	Version    string
	StaleAfter time.Duration
	Log        *slog.Logger
	// Now is the clock (time.Now when nil).
	Now func() time.Time
}

// Cache lifetimes, sent as Cache-Control max-age so Cloudflare's edge and the
// map controllers don't ask again sooner than the data can change.
const (
	maxAgeMetars   = 60
	maxAgeTAFs     = 300
	maxAgeStations = 3600
)

// Handler returns the service's routes.
func (s *Server) Handler() http.Handler {
	if s.Metrics != nil {
		s.Metrics.Describe("weather_http_requests_total", "counter", "HTTP requests by route and status code.")
		s.Metrics.Describe("weather_dataset_records", "gauge", "Records held per data set.")
		s.Metrics.Describe("weather_dataset_age_seconds", "gauge", "Seconds since each data set last changed.")
		s.Metrics.Describe("weather_dataset_checked_age_seconds", "gauge", "Seconds since upstream was last reached for each data set.")
		s.Metrics.Describe("weather_build_info", "gauge", "Always 1; the version label is the running version.")
		s.Metrics.OnCollect(s.collect)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.index)
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("GET /readyz", s.readyz)
	mux.HandleFunc("GET /metrics", s.metrics)
	mux.HandleFunc("GET /openapi.yaml", s.openapi)
	mux.HandleFunc("GET /v1/status", s.status)
	mux.HandleFunc("GET /v1/metars", s.listMetars)
	mux.HandleFunc("GET /v1/metars/{id}", s.getMetar)
	mux.HandleFunc("GET /v1/metars/{id}/history", s.metarHistory)
	mux.HandleFunc("GET /v1/tafs", s.listTAFs)
	mux.HandleFunc("GET /v1/tafs/{id}", s.getTAF)
	mux.HandleFunc("GET /v1/stations", s.listStations)
	mux.HandleFunc("GET /v1/stations/{id}", s.getStation)
	mux.HandleFunc("GET /v1/categories", s.categories)
	mux.HandleFunc("GET /v1/maps", s.listMaps)
	mux.HandleFunc("GET /v1/maps/{id}", s.getMap)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "no such endpoint; see /openapi.yaml")
	})
	return s.observe(mux)
}

func (s *Server) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Server) log() *slog.Logger {
	if s.Log == nil {
		return slog.Default()
	}
	return s.Log
}

// observe counts requests and logs failures.
func (s *Server) observe(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		start := time.Now()
		next.ServeHTTP(rec, r)
		route := r.Pattern
		if route == "" || route == "/" {
			route = "unmatched"
		}
		if s.Metrics != nil {
			s.Metrics.Add("weather_http_requests_total", 1, "route", route, "code", strconv.Itoa(rec.status))
		}
		if rec.status == http.StatusInternalServerError {
			s.log().Error("request failed", "method", r.Method, "path", r.URL.Path, "status", rec.status, "took", time.Since(start))
		} else {
			s.log().Debug("request", "method", r.Method, "path", r.URL.Path, "status", rec.status, "took", time.Since(start))
		}
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (s *Server) collect(m *metrics.Registry) {
	now := s.now()
	m.Set("weather_build_info", 1, "version", s.Version)
	for _, d := range store.Datasets {
		st := s.Store.Status(d)
		m.Set("weather_dataset_records", float64(st.Count), "dataset", string(d))
		if !st.Updated.IsZero() {
			m.Set("weather_dataset_age_seconds", now.Sub(st.Updated).Seconds(), "dataset", string(d))
		}
		if !st.Checked.IsZero() {
			m.Set("weather_dataset_checked_age_seconds", now.Sub(st.Checked).Seconds(), "dataset", string(d))
		}
	}
}
