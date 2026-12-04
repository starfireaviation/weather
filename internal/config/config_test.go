package config

import (
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load(env(nil), "1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Addr != ":8080" || cfg.UpstreamURL != "https://aviationweather.gov" || cfg.MetarInterval != time.Minute ||
		cfg.TAFInterval != 5*time.Minute || cfg.StaleAfter != 90*time.Minute || cfg.LogFormat != "json" {
		t.Errorf("defaults: %+v", cfg)
	}
	if !strings.HasPrefix(cfg.UserAgent, "starfire-weather/1.2.3 ") {
		t.Errorf("user agent %q", cfg.UserAgent)
	}
}

func TestLoadErrors(t *testing.T) {
	_, err := Load(env(map[string]string{
		"METAR_INTERVAL": "5s",
		"TAF_INTERVAL":   "soon",
		"UPSTREAM_URL":   "aviationweather.gov",
		"LOG_LEVEL":      "loud",
		"LOG_FORMAT":     "xml",
	}), "dev")
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"METAR_INTERVAL", "TAF_INTERVAL", "UPSTREAM_URL", "LOG_LEVEL", "LOG_FORMAT"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error doesn't mention %s: %v", want, err)
		}
	}
}
