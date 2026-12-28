// -------------------------------------------------------------------------------
// Telemetry Listener
//
// Author: Alex Freidah
//
// /metrics on its own address, apart from the API and the agent listener, so
// Prometheus scrapes it without an API token or client certificate, and pprof
// beside it only when asked for, since a profile shows the process's insides.
// A component can add a route of its own there, such as the agent's health.
// -------------------------------------------------------------------------------

package telemetry

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/pprof"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/afreidah/vagabond/internal/serving"
)

// shutdownTimeout is how long a scrape under way gets to finish once the
// process stops.
const shutdownTimeout = 5 * time.Second

// Listen listens on the -telemetry-bind address and serves /metrics there,
// pprof under /debug/pprof/ with -pprof, and what a component adds through
// Handle, until ctx ends. With no address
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
	srv := serving.Server(t.handler(), nil, log.Logger)

	go func() {
		if err := serving.HTTP(ctx, listener, srv, shutdownTimeout); err != nil {
			log.ErrorContext(ctx, "serving telemetry failed", "error", err)
		}
	}()

	log.InfoContext(ctx, "serving telemetry", "listen_addr", listener.Addr().String(), "pprof", t.pprof)

	return nil
}

// Handle serves handler at pattern on the telemetry address beside /metrics,
// added before or after Listen. Telemetry not built by New serves nothing, so
// there it is dropped.
func (t *Telemetry) Handle(pattern string, handler http.Handler) {
	if t.mux != nil {
		t.mux.Handle(pattern, handler)
	}
}

// handler is /metrics from the registry, pprof's pages with -pprof, and the
// routes added through Handle.
func (t *Telemetry) handler() http.Handler {
	t.mux.Handle("GET /metrics", promhttp.HandlerFor(t.registry, promhttp.HandlerOpts{}))

	if t.pprof {
		t.mux.HandleFunc("/debug/pprof/", pprof.Index)
		t.mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
		t.mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
		t.mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
		t.mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	}

	return t.mux
}
