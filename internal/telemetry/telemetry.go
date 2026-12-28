// -------------------------------------------------------------------------------
// Telemetry
//
// Author: Alex Freidah
//
// The logger, tracer and metrics the server and agent commands build once from
// their flags and hand to every component as one value. A component names
// itself with Named and logs, traces and counts through what it gets back.
// -------------------------------------------------------------------------------

package telemetry

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/prometheus/client_golang/prometheus"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/afreidah/vagabond/internal/rest"
)

// -------------------------------------------------------------------------
// OPTIONS
// -------------------------------------------------------------------------

// Options is what a command's flags say about its telemetry: the lowest level
// logged and whether lines are JSON, the address /metrics is served on and
// whether pprof is too, and the collector traces go to and the share of them
// kept. An empty Bind serves nothing and an empty Endpoint traces nothing.
type Options struct {
	Level      slog.Level
	JSON       bool
	Bind       string
	Pprof      bool
	Endpoint   string
	SampleRate float64
}

// Register adds the telemetry flags to flags, which fill o when flags is
// parsed. The level defaults to info and the sample rate to every trace.
func (o *Options) Register(flags *flag.FlagSet) {
	o.Level, o.SampleRate = slog.LevelInfo, 1

	flags.Var(levelFlag{&o.Level}, "log-level", "debug, info, warn or error")
	flags.BoolVar(&o.JSON, "log-json", false, "write each log line as JSON")
	flags.StringVar(&o.Bind, "telemetry-bind", "", "the address /metrics is served on")
	flags.BoolVar(&o.Pprof, "pprof", false, "serve pprof on the telemetry address too")
	flags.StringVar(&o.Endpoint, "trace-endpoint", "", "the OTLP gRPC collector traces are sent to, as a URL")
	flags.Var(rateFlag{&o.SampleRate}, "trace-sample-rate", "the share of traces kept, from 0 to 1")
}

// check refuses options that cannot work together: pprof with nowhere to
// serve it, and a collector that is not a URL whose scheme says whether to
// use TLS, which the exporter would otherwise replace with its default.
func (o *Options) check() error {
	if o.Pprof && o.Bind == "" {
		return errors.New("-pprof needs -telemetry-bind, the address pprof is served on")
	}

	if o.Endpoint == "" {
		return nil
	}

	if _, ok := rest.HTTPURL(o.Endpoint); !ok {
		return fmt.Errorf("-trace-endpoint %q is not a URL with http:// for plain text or https:// for TLS, "+
			"such as http://tempo:4317", o.Endpoint)
	}

	return nil
}

// levelFlag is -log-level's value. It takes only the four names its help
// gives, so a level slog would also read, such as "info+2", is refused rather
// than handed on to vagabond-firecracker.
type levelFlag struct {
	level *slog.Level
}

// String returns the level's name, or nothing for the empty value the flag
// package makes to read a default.
func (f levelFlag) String() string {
	if f.level == nil {
		return ""
	}

	return strings.ToLower(f.level.String())
}

// Set reads debug, info, warn or error, in any case.
func (f levelFlag) Set(s string) error {
	switch strings.ToLower(s) {
	case "debug", "info", "warn", "error":
		return f.level.UnmarshalText([]byte(s))
	}

	return errors.New("use debug, info, warn or error")
}

// rateFlag is -trace-sample-rate's value, a share of traces from 0, none, to
// 1, every one.
type rateFlag struct {
	rate *float64
}

// String returns the rate, or nothing for the empty value the flag package
// makes to read a default.
func (f rateFlag) String() string {
	if f.rate == nil {
		return ""
	}

	return strconv.FormatFloat(*f.rate, 'g', -1, 64)
}

// Set reads a number from 0 to 1.
func (f rateFlag) Set(s string) error {
	rate, err := strconv.ParseFloat(s, 64)
	if err != nil || rate < 0 || rate > 1 {
		return errors.New("use a number from 0 to 1")
	}

	*f.rate = rate

	return nil
}

// -------------------------------------------------------------------------
// TELEMETRY
// -------------------------------------------------------------------------

// Telemetry is the logger lines are written through, the metrics counted in,
// and the tracer spans are started on, with the registry the metrics are
// served from, and the routes its listener serves. Its logger's methods are
// its own, so a component logs with t.InfoContext.
type Telemetry struct {
	*slog.Logger

	Metrics *Metrics

	tracer   trace.Tracer
	provider trace.TracerProvider
	registry *prometheus.Registry
	shutdown func(context.Context) error
	bind     string
	pprof    bool
	mux      *http.ServeMux
}

// New builds what o describes for service, the name traces carry, logging to
// w. Spans go to o's collector, batched, until Shutdown; without one, none
// are kept.
func New(ctx context.Context, w io.Writer, o Options, service string) (*Telemetry, error) {
	if err := o.check(); err != nil {
		return nil, err
	}

	provider, shutdown, err := tracerProvider(ctx, &o, service)
	if err != nil {
		return nil, err
	}

	t := Of(NewLogger(w, o), provider)
	t.shutdown, t.bind, t.pprof, t.mux = shutdown, o.Bind, o.Pprof, http.NewServeMux()

	return t, nil
}

// Of builds telemetry over logger and provider, with metrics on a registry of
// its own. A nil provider keeps no spans. Tests build it to read back what
// the code under them logged, traced and counted.
func Of(logger *slog.Logger, provider trace.TracerProvider) *Telemetry {
	if provider == nil {
		provider = noop.NewTracerProvider()
	}

	registry := prometheus.NewRegistry()

	return &Telemetry{
		Logger:   logger,
		Metrics:  newMetrics(registry),
		tracer:   provider.Tracer(scope),
		provider: provider,
		registry: registry,
	}
}

// discard is the telemetry a nil one stands for, built once.
var discard = sync.OnceValue(func() *Telemetry { return Of(slog.New(slog.DiscardHandler), nil) })

// Discard returns telemetry that writes, keeps and serves nothing, for a
// component a test builds without its constructor.
func Discard() *Telemetry {
	return discard()
}

// Named returns t with every line naming component, the part of Vagabond
// writing through it. A nil t gives telemetry that keeps nothing.
func (t *Telemetry) Named(component string) *Telemetry {
	t = t.orDiscard()

	named := *t
	named.Logger = t.With("component", component)

	return &named
}

// orDiscard is t, or for a nil t the telemetry that keeps nothing, so a
// caller handed nil still traces and counts into somewhere.
func (t *Telemetry) orDiscard() *Telemetry {
	if t == nil {
		return discard()
	}

	return t
}

// Shutdown sends the spans still batched to the collector, within ctx.
func (t *Telemetry) Shutdown(ctx context.Context) error {
	if t.shutdown == nil {
		return nil
	}

	return t.shutdown(ctx)
}
