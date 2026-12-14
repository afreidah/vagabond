// -------------------------------------------------------------------------------
// Panic Containment
//
// Author: Alex Freidah
//
// A panic ends the unit of work it happened in, never the process: deferred at
// the top of a goroutine or a call, Catch turns the panic into an error for
// the caller to act on, after logging it with its stack and counting it.
// -------------------------------------------------------------------------------

package panics

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"runtime/debug"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/afreidah/vagabond/internal/telemetry"
)

// Catch, deferred in a goroutine or call, turns a panic there into an error
// for handle, after logging it at ERROR with its stack through tel and
// counting it, or nowhere when tel is nil. Without a panic it returns at once,
// and handle may be nil when logging is all there is to do. An HTTP handler
// aborting its response on purpose is no fault, and its panic goes on to the
// HTTP server unlogged.
func Catch(ctx context.Context, tel *telemetry.Telemetry, what string, handle func(error)) {
	r := recover()
	if r == nil {
		return
	}

	if err, ok := r.(error); ok && errors.Is(err, http.ErrAbortHandler) {
		panic(r)
	}

	if tel == nil {
		tel = telemetry.Discard()
	}

	err := fmt.Errorf("panic in %s: %v", what, r)

	tel.Metrics.Panics.Inc()
	tel.ErrorContext(ctx, "recovered a panic", "in", what, "panic", fmt.Sprint(r), "stack", string(debug.Stack()))

	if handle != nil {
		handle(err)
	}
}

// UnaryServerInterceptor answers a unary handler's panic with codes.Internal,
// naming the method but not the panic, rather than ending the process.
func UnaryServerInterceptor(tel *telemetry.Telemetry) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
		defer Catch(ctx, tel, info.FullMethod, func(error) { err = internal(info.FullMethod) })

		return handler(ctx, req)
	}
}

// StreamServerInterceptor answers a streaming handler's panic the way
// UnaryServerInterceptor answers a unary one's.
func StreamServerInterceptor(tel *telemetry.Telemetry) grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) (err error) {
		defer Catch(ss.Context(), tel, info.FullMethod, func(error) { err = internal(info.FullMethod) })

		return handler(srv, ss)
	}
}

// internal is the status a recovered panic in method answers with.
func internal(method string) error {
	return status.Errorf(codes.Internal, "internal error in %s", method)
}
