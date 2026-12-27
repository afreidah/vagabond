// -------------------------------------------------------------------------------
// Telemetry Tests
//
// Author: Alex Freidah
//
// The flags and what they refuse, building telemetry with and without a
// collector, naming, nil telemetry keeping nothing, and the metrics listener
// serving /metrics, and pprof only when asked.
// -------------------------------------------------------------------------------

package telemetry

import (
	"context"
	"flag"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/afreidah/vagabond/internal/testkit"
)

// -------------------------------------------------------------------------
// OPTIONS
// -------------------------------------------------------------------------

// The flags default to info in text, nothing served or traced, and every
// trace kept, and parse each value.
func TestOptions_Register(t *testing.T) {
	t.Parallel()

	var defaults Options

	flags := flag.NewFlagSet("test", flag.ContinueOnError)
	defaults.Register(flags)

	if err := flags.Parse(nil); err != nil || defaults != (Options{Level: slog.LevelInfo, SampleRate: 1}) {
		t.Fatalf("defaults = %+v, %v; want info in text, nothing served or traced, every trace kept", defaults, err)
	}

	var set Options

	flags = flag.NewFlagSet("test", flag.ContinueOnError)
	set.Register(flags)

	err := flags.Parse([]string{
		"-log-level", "WARN", "-log-json", "-telemetry-bind", ":9464", "-pprof",
		"-trace-endpoint", "http://tempo:4317", "-trace-sample-rate", "0.25",
	})
	if err != nil {
		t.Fatal(err)
	}

	want := Options{
		Level: slog.LevelWarn, JSON: true, Bind: ":9464", Pprof: true, Endpoint: "http://tempo:4317", SampleRate: 0.25,
	}

	if set != want || flags.Lookup("log-level").Value.String() != "warn" ||
		flags.Lookup("trace-sample-rate").Value.String() != "0.25" {
		t.Errorf("parsed = %+v, want %+v", set, want)
	}
}

// A level other than the four names is refused, one slog would read included,
// as is a sample rate outside 0 to 1.
func TestOptions_RegisterRefuses(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		args []string
		want string
	}{
		"loud":     {[]string{"-log-level", "loud"}, "use debug, info, warn or error"},
		"info+2":   {[]string{"-log-level", "info+2"}, "use debug, info, warn or error"},
		"empty":    {[]string{"-log-level", ""}, "use debug, info, warn or error"},
		"over one": {[]string{"-trace-sample-rate", "1.5"}, "use a number from 0 to 1"},
		"negative": {[]string{"-trace-sample-rate", "-0.1"}, "use a number from 0 to 1"},
		"word":     {[]string{"-trace-sample-rate", "half"}, "use a number from 0 to 1"},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var o Options

			flags := flag.NewFlagSet("test", flag.ContinueOnError)
			flags.SetOutput(io.Discard)
			o.Register(flags)

			if err := flags.Parse(tt.args); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Parse(%q) = %v, want refused with %q", tt.args, err, tt.want)
			}
		})
	}
}

// The empty values the flag package makes to read defaults print nothing.
func TestOptions_EmptyFlagValues(t *testing.T) {
	t.Parallel()

	if got := (levelFlag{}).String() + (rateFlag{}).String(); got != "" {
		t.Errorf("empty values print %q, want nothing", got)
	}
}

// -------------------------------------------------------------------------
// TELEMETRY
// -------------------------------------------------------------------------

// pprof with nowhere to serve it, and a collector without a scheme, are
// refused before anything is built.
func TestNew_Refuses(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		opts Options
		want string
	}{
		"pprof alone":     {Options{Pprof: true}, "-pprof needs -telemetry-bind"},
		"bare collector":  {Options{Endpoint: "tempo:4317"}, "is not a URL with http://"},
		"other scheme":    {Options{Endpoint: "grpc://tempo:4317"}, "is not a URL with http://"},
		"unparsable host": {Options{Endpoint: "http://[::1"}, "is not a URL with http://"},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if _, err := New(t.Context(), io.Discard, tt.opts, "test"); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("New(%+v) = %v, want refused with %q", tt.opts, err, tt.want)
			}
		})
	}
}

// With a collector, spans are kept and sampled, and Shutdown flushes them;
// without one, spans are kept nowhere and Shutdown has nothing to do.
func TestNew_Collector(t *testing.T) {
	t.Parallel()

	traced, err := New(t.Context(), io.Discard, Options{Endpoint: "http://" + testkit.FreeAddress(t), SampleRate: 1}, "test")
	if err != nil {
		t.Fatalf("New() = %v", err)
	}

	ctx, end := traced.Start(t.Context(), Op{Name: "work"})
	end(nil)

	if !trace.SpanContextFromContext(ctx).IsSampled() {
		t.Error("a root span with a collector is not sampled")
	}

	stop, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()

	// Nothing answers at the collector, so the flush times out; it must not hang
	_ = traced.Shutdown(stop)

	untraced, err := New(t.Context(), io.Discard, Options{}, "test")
	if err != nil {
		t.Fatalf("New() = %v", err)
	}

	if ctx, _ := untraced.Start(t.Context(), Op{Name: "work"}); trace.SpanContextFromContext(ctx).IsValid() {
		t.Error("telemetry without a collector made a span")
	}

	if err := untraced.Shutdown(t.Context()); err != nil {
		t.Errorf("Shutdown() = %v", err)
	}
}

// Nil telemetry named writes nothing, and Discard serves nothing.
func TestNamed_NilDiscards(t *testing.T) {
	t.Parallel()

	var none *Telemetry

	if tel := none.Named("server"); tel.Enabled(t.Context(), slog.LevelError) || tel.Metrics == nil {
		t.Error("nil telemetry named writes errors or has no metrics")
	}

	if err := Discard().Listen(t.Context()); err != nil {
		t.Errorf("Discard().Listen() = %v, want nothing served", err)
	}

	// Dropped, so adding the same route twice does not panic
	for range 2 {
		Discard().Handle("GET /added", http.NotFoundHandler())
	}
}

// -------------------------------------------------------------------------
// LISTENER
// -------------------------------------------------------------------------

// /metrics serves the build and Go runtime families, pprof is served only
// with -pprof, and the listener stops with its context.
func TestListen(t *testing.T) {
	t.Parallel()

	for _, pprof := range []bool{false, true} {
		addr := testkit.FreeAddress(t)
		ctx, cancel := context.WithCancel(t.Context())

		tel, err := New(ctx, io.Discard, Options{Bind: addr, Pprof: pprof}, "test")
		if err != nil {
			t.Fatalf("New() = %v", err)
		}

		if err := tel.Listen(ctx); err != nil {
			t.Fatalf("Listen() = %v", err)
		}

		if status, body := fetch(t, "http://"+addr+"/metrics"); status != http.StatusOK ||
			!strings.Contains(body, "vagabond_build_info{") || !strings.Contains(body, "go_goroutines") {
			t.Errorf("/metrics = %d %q, want the build and runtime families", status, body)
		}

		want := http.StatusNotFound
		if pprof {
			want = http.StatusOK
		}

		if status, _ := fetch(t, "http://"+addr+"/debug/pprof/"); status != want {
			t.Errorf("pprof %v: /debug/pprof/ = %d, want %d", pprof, status, want)
		}

		cancel()

		// Stopped, its address can be listened on again
		testkit.Eventually(t, shutdownTimeout, "the listener to stop", func() bool {
			var lc net.ListenConfig

			l, err := lc.Listen(t.Context(), "tcp", addr)
			if err == nil {
				_ = l.Close()
			}

			return err == nil
		})
	}
}

// A route added once the listener is up is served beside /metrics.
func TestHandle(t *testing.T) {
	t.Parallel()

	addr := testkit.FreeAddress(t)

	tel, err := New(t.Context(), io.Discard, Options{Bind: addr}, "test")
	if err != nil {
		t.Fatalf("New() = %v", err)
	}

	if err := tel.Listen(t.Context()); err != nil {
		t.Fatalf("Listen() = %v", err)
	}

	tel.Handle("GET /added", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}))

	if status, _ := fetch(t, "http://"+addr+"/added"); status != http.StatusTeapot {
		t.Errorf("/added = %d, want the added route's %d", status, http.StatusTeapot)
	}
}

// An address that cannot be listened on fails Listen at once.
func TestListen_Refused(t *testing.T) {
	t.Parallel()

	tel, err := New(t.Context(), io.Discard, Options{Bind: "256.0.0.1:1"}, "test")
	if err != nil {
		t.Fatalf("New() = %v", err)
	}

	if err := tel.Listen(t.Context()); err == nil || !strings.Contains(err.Error(), "listening for telemetry") {
		t.Errorf("Listen() = %v, want it refused", err)
	}
}

// fetch gets url and returns its status and body.
func fetch(t *testing.T, url string) (int, string) {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s = %v", url, err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)

	return resp.StatusCode, string(body)
}
