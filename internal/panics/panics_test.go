// -------------------------------------------------------------------------------
// Panic Containment Tests
//
// Author: Alex Freidah
//
// Catch hands a panic to its handler with the value, logs the stack and counts
// it, leaves a goroutine without one alone, and the interceptors answer
// Internal.
// -------------------------------------------------------------------------------

package panics

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/afreidah/vagabond/internal/telemetry"
)

// logged returns telemetry logging text to the returned buffer.
func logged() (*telemetry.Telemetry, *bytes.Buffer) {
	var buf bytes.Buffer

	return telemetry.Of(telemetry.NewLogger(&buf, telemetry.Options{}), nil), &buf
}

// A panic reaches the handler as an error naming what panicked and its value,
// and is logged with its stack and counted.
func TestCatch_HandsThePanicOn(t *testing.T) {
	tel, buf := logged()

	var got error

	func() {
		defer Catch(t.Context(), tel, "the work", func(err error) { got = err })

		panic("index out of range")
	}()

	if got == nil || got.Error() != "panic in the work: index out of range" {
		t.Errorf("handled %v, want the panic named", got)
	}

	if out := buf.String(); !strings.Contains(out, "recovered a panic") || !strings.Contains(out, "stack=") {
		t.Errorf("logged %q, want the panic with its stack", out)
	}

	if n := testutil.ToFloat64(tel.Metrics.Panics); n != 1 {
		t.Errorf("counted %v panics, want 1", n)
	}
}

// Without a panic the handler is not called and nothing is logged, a nil
// handler only logs, and nil telemetry still recovers.
func TestCatch_QuietWithoutAPanic(t *testing.T) {
	tel, buf := logged()

	func() {
		defer Catch(t.Context(), tel, "the work", func(error) { t.Error("handler called without a panic") })
	}()

	func() {
		defer Catch(t.Context(), tel, "logged only", nil)

		panic(errors.New("boom"))
	}()

	func() {
		defer Catch(t.Context(), nil, "kept nowhere", nil)

		panic("unseen")
	}()

	if out := buf.String(); strings.Count(out, "recovered a panic") != 1 {
		t.Errorf("logged %q, want the one panic", out)
	}
}

// An HTTP handler's deliberate abort passes on to the HTTP server, neither
// handled, logged nor counted.
func TestCatch_PassesAnAbortOn(t *testing.T) {
	tel, buf := logged()

	var passed error

	func() {
		defer func() { passed, _ = recover().(error) }()
		defer Catch(t.Context(), tel, "a response", func(error) { t.Error("handler called for an abort") })

		panic(http.ErrAbortHandler)
	}()

	if !errors.Is(passed, http.ErrAbortHandler) || buf.Len() != 0 || testutil.ToFloat64(tel.Metrics.Panics) != 0 {
		t.Errorf("passed %v, logged %q; want the abort passed on and nothing logged", passed, buf.String())
	}
}

// A panicking unary handler answers Internal, naming the method.
func TestUnaryServerInterceptor(t *testing.T) {
	tel, _ := logged()
	info := &grpc.UnaryServerInfo{FullMethod: "/vagabond.Node/Register"}

	_, err := UnaryServerInterceptor(tel)(t.Context(), nil, info, func(context.Context, any) (any, error) {
		panic("nil map")
	})

	if status.Code(err) != codes.Internal || !strings.Contains(err.Error(), "/vagabond.Node/Register") {
		t.Errorf("err = %v, want Internal naming the method", err)
	}

	resp, err := UnaryServerInterceptor(tel)(t.Context(), nil, info, func(context.Context, any) (any, error) {
		return "ok", nil
	})

	if resp != "ok" || err != nil {
		t.Errorf("a handler that returns = %v, %v; want its answer", resp, err)
	}
}

// stream is a server stream with only a context.
type stream struct {
	grpc.ServerStream
	ctx context.Context
}

// Context returns the stream's context.
func (s stream) Context() context.Context {
	return s.ctx
}

// A panicking stream handler answers Internal, naming the method.
func TestStreamServerInterceptor(t *testing.T) {
	tel, _ := logged()
	info := &grpc.StreamServerInfo{FullMethod: "/vagabond.AgentExecutions/StreamLogs"}

	err := StreamServerInterceptor(tel)(nil, stream{ctx: t.Context()}, info, func(any, grpc.ServerStream) error {
		panic("closed channel")
	})

	if status.Code(err) != codes.Internal || !strings.Contains(err.Error(), "StreamLogs") {
		t.Errorf("err = %v, want Internal naming the method", err)
	}
}
