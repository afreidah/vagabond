// -------------------------------------------------------------------------------
// Tracing Tests
//
// Author: Alex Freidah
//
// Spans from Run and Start: their kind, peer, status and metric, a panic
// ending one failed, a root of its own linked to where it started, roots for
// outbound calls dropped, a request continuing its caller's trace, and work
// made untraced.
// -------------------------------------------------------------------------------

package telemetry

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

// recorded is telemetry whose spans the returned recorder keeps, sampled as
// New samples them at rate.
func recorded(rate float64) (*Telemetry, *tracetest.SpanRecorder) {
	spans := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(
		sdktrace.WithSpanProcessor(spans),
		sdktrace.WithSampler(sdktrace.ParentBased(roots{sdktrace.TraceIDRatioBased(rate)})),
	)

	return Of(slog.New(slog.DiscardHandler), provider), spans
}

// only returns the one span the recorder saw end, failing the test without
// exactly one.
func only(t *testing.T, spans *tracetest.SpanRecorder) sdktrace.ReadOnlySpan {
	t.Helper()

	ended := spans.Ended()
	if len(ended) != 1 {
		t.Fatalf("%d spans ended, want 1", len(ended))
	}

	return ended[0]
}

// -------------------------------------------------------------------------
// OPERATIONS
// -------------------------------------------------------------------------

// An op with a peer is a client span carrying peer.service, under a parent
// started at the sample rate, failed with the error it returns, and its
// metric sees the error.
func TestRun_ClientSpan(t *testing.T) {
	t.Parallel()

	tel, spans := recorded(1)
	failed := errors.New("refused")

	var seen error

	ctx, endParent := tel.Start(t.Context(), Op{Name: "dispatch"})

	_, err := Run(ctx, tel, Op{
		Name: "provider.submit", Peer: "lambda", Attrs: []attribute.KeyValue{AttrTask.String("build")},
		Record: func(_ time.Duration, err error) { seen = err },
	}, func(context.Context) (int, error) { return 0, failed })

	endParent(nil)

	if !errors.Is(err, failed) || !errors.Is(seen, failed) {
		t.Errorf("Run() = %v, recorded %v; want the error both ways", err, seen)
	}

	call := spans.Ended()[0]
	attrs := attribute.NewSet(call.Attributes()...)

	if call.Name() != "provider.submit" || call.SpanKind() != trace.SpanKindClient || call.Status().Code != codes.Error {
		t.Errorf("span = %s %v %v, want a failed client span", call.Name(), call.SpanKind(), call.Status())
	}

	if peer, _ := attrs.Value("peer.service"); peer.AsString() != "lambda" {
		t.Errorf("peer.service = %q, want lambda", peer.AsString())
	}

	if task, _ := attrs.Value(AttrTask); task.AsString() != "build" {
		t.Errorf("task = %q, want build", task.AsString())
	}
}

// A panic in the work ends its span failed and carries on.
func TestRun_Panic(t *testing.T) {
	t.Parallel()

	tel, spans := recorded(1)

	func() {
		defer func() {
			if recover() == nil {
				t.Error("the panic did not carry on")
			}
		}()

		_ = RunErr(t.Context(), tel, Op{Name: "work"}, func(context.Context) error { panic("nil map") })
	}()

	if span := only(t, spans); span.Status().Code != codes.Error || span.Status().Description != "panicked" {
		t.Errorf("status = %v, want failed as panicked", span.Status())
	}
}

// A root op starts a trace of its own, linked to the span it started under.
func TestStart_Root(t *testing.T) {
	t.Parallel()

	tel, spans := recorded(1)

	ctx, endRequest := tel.Start(t.Context(), Op{Name: "request"})
	run, endRun := tel.Start(ctx, Op{Name: "dispatch", Root: true})

	endRun(nil)
	endRequest(nil)

	request, dispatch := trace.SpanContextFromContext(ctx), spans.Ended()[0]

	if dispatch.SpanContext().TraceID() == request.TraceID() || dispatch.Parent().IsValid() {
		t.Errorf("the dispatch is in the request's trace, want one of its own")
	}

	if links := dispatch.Links(); len(links) != 1 || !links[0].SpanContext.Equal(request) {
		t.Errorf("links = %+v, want one to the request", links)
	}

	if !trace.SpanContextFromContext(run).IsSampled() {
		t.Error("a root at rate 1 is not sampled")
	}
}

// An outbound call starts no trace, work does at the rate, and a call within
// a trace follows it.
func TestRoots(t *testing.T) {
	t.Parallel()

	sampled := func(tel *Telemetry, ctx context.Context, op Op) bool {
		ctx, end := tel.Start(ctx, op)
		end(nil)

		return trace.SpanContextFromContext(ctx).IsSampled()
	}

	tel, _ := recorded(1)
	never, _ := recorded(0)
	parent, endParent := tel.Start(t.Context(), Op{Name: "dispatch"})

	defer endParent(nil)

	switch {
	case sampled(tel, t.Context(), Op{Name: "store.Get", Peer: "postgres"}):
		t.Error("an outbound call outside a trace started one")
	case !sampled(tel, t.Context(), Op{Name: "dispatch"}):
		t.Error("work at rate 1 started no trace")
	case sampled(never, t.Context(), Op{Name: "dispatch"}):
		t.Error("work at rate 0 started a trace")
	case !sampled(tel, parent, Op{Name: "store.Get", Peer: "postgres"}):
		t.Error("an outbound call within a trace was dropped")
	case sampled(tel, Untraced(parent), Op{Name: "store.AppendLog", Peer: "postgres"}):
		t.Error("an outbound call made untraced was traced")
	}

	if got := (roots{sdktrace.AlwaysSample()}).Description(); got != "NoClientRoots{AlwaysOnSampler}" {
		t.Errorf("Description() = %q", got)
	}
}

// -------------------------------------------------------------------------
// TRANSPORTS
// -------------------------------------------------------------------------

// A request continues the trace its caller sent, its span named for the
// route, and a 5xx fails it.
func TestStartRequest(t *testing.T) {
	t.Parallel()

	tel, spans := recorded(1)

	caller, endCaller := tel.Start(t.Context(), Op{Name: "client"})
	endCaller(nil)

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/job/build", http.NoBody)
	propagator.Inject(caller, propagation.HeaderCarrier(req.Header))

	req, end := tel.StartRequest(req)
	end("GET /v1/job/{name}", http.StatusInternalServerError)

	served := spans.Ended()[1]

	if served.Parent().TraceID() != trace.SpanContextFromContext(caller).TraceID() {
		t.Error("the request did not continue its caller's trace")
	}

	if served.Name() != "GET /v1/job/{name}" || served.SpanKind() != trace.SpanKindServer ||
		served.Status().Code != codes.Error {
		t.Errorf("span = %s %v %v, want a failed server span named for the route", served.Name(), served.SpanKind(),
			served.Status())
	}

	if !trace.SpanContextFromContext(req.Context()).IsValid() {
		t.Error("the request's context carries no span")
	}
}

// Nil telemetry still gives gRPC its options and starts spans that keep
// nothing.
func TestNilTelemetry(t *testing.T) {
	t.Parallel()

	var none *Telemetry

	if none.GRPCServer() == nil || none.GRPCClient() == nil {
		t.Error("nil telemetry gave no gRPC options")
	}

	ctx, end := none.Start(t.Context(), Op{Name: "work"})
	end(nil)

	req, endRequest := none.StartRequest(httptest.NewRequestWithContext(ctx, http.MethodGet, "/", http.NoBody))
	endRequest("GET /", http.StatusOK)

	if trace.SpanContextFromContext(req.Context()).IsValid() {
		t.Error("nil telemetry kept a span")
	}
}
