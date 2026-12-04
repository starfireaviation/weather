// Package config reads the service's settings from environment variables.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"
)

// Config holds every setting the service needs at startup.
type Config struct {
	// Addr is the listen address, e.g. ":8080".
	Addr string
	// UpstreamURL is where the cache files come from.
	UpstreamURL string
	// UserAgent is sent upstream; aviationweather.gov asks automated clients
	// to identify themselves.
	UserAgent string
	// UpstreamTimeout bounds one download.
	UpstreamTimeout time.Duration
	// How often each data set is fetched.
	MetarInterval   time.Duration
	TAFInterval     time.Duration
	StationInterval time.Duration
	// StaleAfter is the age at which a METAR is flagged stale.
	StaleAfter time.Duration
	LogLevel   slog.Level
	// LogFormat is "json" (production) or "text" (local development).
	LogFormat string
	// MapsDir, if set, holds extra map profiles (*.json) that add to or
	// replace the built-in ones.
	MapsDir string
}

// Load builds a Config from getenv (normally os.Getenv). version goes into
// the default User-Agent.
func Load(getenv func(string) string, version string) (Config, error) {
	get := func(key, def string) string {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
		return def
	}
	var errs []error
	dur := func(key, def string, minimum time.Duration) time.Duration {
		d, err := time.ParseDuration(get(key, def))
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", key, err))
			return 0
		}
		if d < minimum {
			errs = append(errs, fmt.Errorf("%s: %s is below the minimum of %s", key, d, minimum))
		}
		return d
	}

	cfg := Config{
		Addr:            get("ADDR", ":8080"),
		UpstreamURL:     get("UPSTREAM_URL", "https://aviationweather.gov"),
		UserAgent:       get("USER_AGENT", "starfire-weather/"+version+" (+https://github.com/starfireaviation/weather)"),
		UpstreamTimeout: dur("UPSTREAM_TIMEOUT", "30s", time.Second),
		// The METAR file is rebuilt every minute; asking more often only
		// costs aviationweather.gov.
		MetarInterval:   dur("METAR_INTERVAL", "1m", 30*time.Second),
		TAFInterval:     dur("TAF_INTERVAL", "5m", time.Minute),
		StationInterval: dur("STATION_INTERVAL", "24h", time.Hour),
		StaleAfter:      dur("STALE_AFTER", "90m", time.Minute),
		LogFormat:       strings.ToLower(get("LOG_FORMAT", "json")),
		MapsDir:         get("MAPS_DIR", ""),
	}
	if u, err := url.Parse(cfg.UpstreamURL); err != nil || u.Scheme == "" || u.Host == "" {
		errs = append(errs, fmt.Errorf("UPSTREAM_URL: %q is not an absolute URL", cfg.UpstreamURL))
	}
	if err := cfg.LogLevel.UnmarshalText([]byte(get("LOG_LEVEL", "info"))); err != nil {
		errs = append(errs, fmt.Errorf("LOG_LEVEL: %w", err))
	}
	if cfg.LogFormat != "json" && cfg.LogFormat != "text" {
		errs = append(errs, fmt.Errorf("LOG_FORMAT: %q is not json or text", cfg.LogFormat))
	}
	return cfg, errors.Join(errs...)
}
