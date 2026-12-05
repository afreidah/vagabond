// -------------------------------------------------------------------------------
// Telemetry Listener
//
// Author: Alex Freidah
//
// /metrics on its own address, apart from the API and the agent listener, so
// Prometheus scrapes it without an API token or client certificate, and pprof
// beside it only when asked for, since a profile shows the process's insides.
// -------------------------------------------------------------------------------

package telemetry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/pprof"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// How long a scrape may take to send its request, and how long one under way
// gets to finish once the process stops.
const (
	headerTimeout   = 10 * time.Second
	shutdownTimeout = 5 * time.Second
)

// Listen listens on the -telemetry-bind address and serves /metrics there,
// and pprof under /debug/pprof/ with -pprof, until ctx ends. With no address
// it serves nothing. A failure to listen is returned at once; one later is
// logged.
func (t *Telemetry) Listen(ctx context.Context) error {
	if t.bind == "" {
		return nil
	}

	var lc net.ListenConfig

	listener, err := lc.Listen(ctx, "tcp", t.bind)
	if err != nil {
		return fmt.Errorf("listening for telemetry on %s: %w", t.bind, err)
	}

	log := t.Named("telemetry")
	srv := &http.Server{
		Handler:           t.handler(),
		ReadHeaderTimeout: headerTimeout,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelDebug),
	}

	go func() {
		<-ctx.Done()

		stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
		defer cancel()

		_ = srv.Shutdown(stop)
	}()

	go func() {
		if err := srv.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
			log.ErrorContext(ctx, "serving telemetry failed", "error", err)
		}
	}()

	log.InfoContext(ctx, "serving telemetry", "listen_addr", listener.Addr().String(), "pprof", t.pprof)

	return nil
}

// handler is /metrics from the registry, and pprof's pages with -pprof.
func (t *Telemetry) handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.HandlerFor(t.registry, promhttp.HandlerOpts{}))

	if t.pprof {
		mux.HandleFunc("/debug/pprof/", pprof.Index)
		mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
		mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
		mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
		mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	}

	return mux
}
