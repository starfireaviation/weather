// Command weather serves METARs, TAFs and stations from aviationweather.gov
// for Starfire Aviation's sites and LED METAR maps.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/starfireaviation/weather/internal/api"
	"github.com/starfireaviation/weather/internal/awc"
	"github.com/starfireaviation/weather/internal/config"
	"github.com/starfireaviation/weather/internal/metrics"
	"github.com/starfireaviation/weather/internal/poller"
	"github.com/starfireaviation/weather/internal/store"
)

// version is set at build time: -ldflags "-X main.version=v1.2.3".
var version = "dev"

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "weather:", err)
		os.Exit(1)
	}
}

func run() error {
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return nil
	}

	cfg, err := config.Load(os.Getenv, version)
	if err != nil {
		return fmt.Errorf("configuration:\n%w", err)
	}
	logger := newLogger(cfg)
	slog.SetDefault(logger)
	logger.Info("starting", "version", version, "addr", cfg.Addr, "upstream", cfg.UpstreamURL)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	reg := metrics.New()
	mem := store.NewMemory()
	p := &poller.Poller{
		Client:   awc.NewClient(cfg.UpstreamURL, cfg.UserAgent, cfg.UpstreamTimeout),
		Store:    mem,
		Recorder: store.NopRecorder{}, // history storage comes later
		Metrics:  reg,
		Log:      logger,
		Intervals: poller.Intervals{
			Metars:   cfg.MetarInterval,
			TAFs:     cfg.TAFInterval,
			Stations: cfg.StationInterval,
		},
	}
	pollDone := make(chan struct{})
	go func() {
		p.Run(ctx)
		close(pollDone)
	}()

	srv := &http.Server{
		Addr: cfg.Addr,
		Handler: (&api.Server{
			Store:      mem,
			Metrics:    reg,
			Version:    version,
			StaleAfter: cfg.StaleAfter,
			Log:        logger,
		}).Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	serveErr := make(chan error, 1)
	go func() {
		logger.Info("listening", "addr", cfg.Addr)
		if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
		}
		close(serveErr)
	}()

	select {
	case err := <-serveErr:
		stop()
		return err
	case <-ctx.Done():
	}
	logger.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return err
	}
	<-pollDone
	return nil
}

func newLogger(cfg config.Config) *slog.Logger {
	opts := &slog.HandlerOptions{Level: cfg.LogLevel}
	if cfg.LogFormat == "text" {
		return slog.New(slog.NewTextHandler(os.Stderr, opts))
	}
	return slog.New(slog.NewJSONHandler(os.Stderr, opts))
}
