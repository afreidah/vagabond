// -------------------------------------------------------------------------------
// Tracing
//
// Author: Alex Freidah
//
// Spans go to an OTLP collector over gRPC, such as Tempo. A trace starts where
// work arrives or a dispatch starts; an outbound call made outside one, such
// as an upkeep pass reading the store, starts none, so the collector holds
// work rather than polling. A span for an outbound call names the service it
// called, which draws the edges of the collector's service graph.
// -------------------------------------------------------------------------------

package telemetry

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.37.0"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
	"google.golang.org/grpc"

	"github.com/afreidah/vagabond/internal/version"
)

// -------------------------------------------------------------------------
// CONSTANTS
// -------------------------------------------------------------------------

// scope names the tracer every span comes from.
const scope = "github.com/afreidah/vagabond"

// propagator carries a trace across a call in the W3C traceparent header.
var propagator = propagation.TraceContext{}

// Span attributes, each the log key of the same value under vagabond.
var (
	AttrDispatchID  = attribute.Key("vagabond.dispatch_id")
	AttrExecutionID = attribute.Key("vagabond.execution_id")
	AttrNamespace   = attribute.Key("vagabond.namespace")
	AttrJob         = attribute.Key("vagabond.job")
	AttrTask        = attribute.Key("vagabond.task")
	AttrProvider    = attribute.Key("vagabond.provider")
	AttrNode        = attribute.Key("vagabond.node")
	AttrAttempt     = attribute.Key("vagabond.attempt")
)

// errPanicked is the error a span and its metric see for work that panicked.
var errPanicked = errors.New("panicked")

// -------------------------------------------------------------------------
// PROVIDER
// -------------------------------------------------------------------------

// tracerProvider builds the provider spans are started on, exporting to o's
// collector in batches, or nil with no collector. An http:// collector is
// sent plain text and an https:// one TLS.
func tracerProvider(ctx context.Context, o *Options, service string) (trace.TracerProvider, func(context.Context) error, error) {
	if o.Endpoint == "" {
		return nil, nil, nil
	}

	exporter, err := otlptracegrpc.New(ctx, otlptracegrpc.WithEndpointURL(o.Endpoint))
	if err != nil {
		return nil, nil, fmt.Errorf("exporting traces to %s: %w", o.Endpoint, err)
	}

	// Schemaless, since the default resource carries the SDK's own schema URL and a merge refuses two
	res, err := resource.Merge(resource.Default(), resource.NewSchemaless(
		semconv.ServiceName(service), semconv.ServiceVersion(version.String())))
	if err != nil {
		return nil, nil, fmt.Errorf("describing the service to traces: %w", err)
	}

	provider := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exporter),
		sdktrace.WithResource(res),
		sdktrace.WithSampler(sdktrace.ParentBased(roots{sdktrace.TraceIDRatioBased(o.SampleRate)})),
	)

	return provider, provider.Shutdown, nil
}

// roots decides whether a span with no parent starts a trace: one for an
// outbound call never does, and any other is kept at the sample rate. A span
// with a parent follows its parent's decision.
type roots struct {
	rate sdktrace.Sampler
}

// ShouldSample drops a client span and asks the rate about anything else.
func (r roots) ShouldSample(p sdktrace.SamplingParameters) sdktrace.SamplingResult { //nolint:gocritic // sdktrace.Sampler takes the parameters by value
	if p.Kind == trace.SpanKindClient {
		return sdktrace.SamplingResult{Decision: sdktrace.Drop}
	}

	return r.rate.ShouldSample(p)
}

// Description names the sampler and its rate.
func (r roots) Description() string {
	return "NoClientRoots{" + r.rate.Description() + "}"
}

// -------------------------------------------------------------------------
// OPERATIONS
// -------------------------------------------------------------------------

// Op is one unit of work to trace: its span's name and attributes, the
// service it calls when it is an outbound call, whether it starts a trace of
// its own, linked to the span it started under, and the metric recording how
// long it took and whether it failed, nil for none.
type Op struct {
	Name   string
	Peer   string
	Root   bool
	Attrs  []attribute.KeyValue
	Record func(took time.Duration, err error)
}

// Start opens op's span and returns the context under it with the function
// that ends it, given the error the work ended with. An op with a peer is a
// client span carrying peer.service.
func (t *Telemetry) Start(ctx context.Context, op Op) (context.Context, func(error)) {
	t = t.orDiscard()
	kind, attrs := trace.SpanKindInternal, op.Attrs

	if op.Peer != "" {
		kind, attrs = trace.SpanKindClient, append(slices.Clip(attrs), semconv.PeerService(op.Peer))
	}

	opts := []trace.SpanStartOption{trace.WithSpanKind(kind), trace.WithAttributes(attrs...)}

	// A run outliving the request that started it gets a trace of its own, so the request's ends with it
	if op.Root {
		opts = append(opts, trace.WithNewRoot(), trace.WithLinks(trace.LinkFromContext(ctx)))
	}

	started := time.Now()
	ctx, span := t.tracer.Start(ctx, op.Name, opts...)

	return ctx, func(err error) {
		if op.Record != nil {
			op.Record(time.Since(started), err)
		}

		if err != nil {
			span.SetStatus(codes.Error, err.Error())
			span.RecordError(err)
		}

		span.End()
	}
}

// Run makes fn under op's span, ended with the error fn returns. A panic in
// fn ends the span failed and carries on.
func Run[R any](ctx context.Context, t *Telemetry, op Op, fn func(context.Context) (R, error)) (out R, err error) {
	ctx, end := t.Start(ctx, op)

	returned := false

	defer func() {
		if !returned {
			err = errPanicked
		}

		end(err)
	}()

	out, err = fn(ctx)
	returned = true

	return out, err
}

// RunErr is Run for work that returns only an error.
func RunErr(ctx context.Context, t *Telemetry, op Op, fn func(context.Context) error) error {
	_, err := Run(ctx, t, op, func(ctx context.Context) (struct{}, error) { return struct{}{}, fn(ctx) })

	return err
}

// StartRequest opens a server span for r, continuing the trace its caller
// sent, and returns r under it with the function that ends the span, given
// the route that answered and the status it answered with. A 5xx fails it.
func (t *Telemetry) StartRequest(r *http.Request) (*http.Request, func(route string, status int)) {
	t = t.orDiscard()

	ctx := propagator.Extract(r.Context(), propagation.HeaderCarrier(r.Header))
	ctx, span := t.tracer.Start(ctx, r.Method, trace.WithSpanKind(trace.SpanKindServer),
		trace.WithAttributes(semconv.HTTPRequestMethodKey.String(r.Method), semconv.URLPath(r.URL.Path)))

	return r.WithContext(ctx), func(route string, status int) {
		span.SetName(route)
		span.SetAttributes(semconv.HTTPRoute(route), semconv.HTTPResponseStatusCode(status))

		if status >= http.StatusInternalServerError {
			span.SetStatus(codes.Error, http.StatusText(status))
		}

		span.End()
	}
}

// Untraced returns ctx with no span, keeping its log fields, for housekeeping
// that repeats for a whole run, such as storing output or renewing a lease:
// an outbound call made under it starts no trace.
func Untraced(ctx context.Context) context.Context {
	return trace.ContextWithSpan(ctx, noop.Span{})
}

// -------------------------------------------------------------------------
// TRANSPORTS
// -------------------------------------------------------------------------

// GRPCServer is the option that continues a caller's trace in each call a
// gRPC server answers.
func (t *Telemetry) GRPCServer() grpc.ServerOption {
	return grpc.StatsHandler(otelgrpc.NewServerHandler(
		otelgrpc.WithTracerProvider(t.orDiscard().provider), otelgrpc.WithPropagators(propagator)))
}

// GRPCClient is the option that carries the caller's trace into each call a
// gRPC client makes.
func (t *Telemetry) GRPCClient() grpc.DialOption {
	return grpc.WithStatsHandler(otelgrpc.NewClientHandler(
		otelgrpc.WithTracerProvider(t.orDiscard().provider), otelgrpc.WithPropagators(propagator)))
}
