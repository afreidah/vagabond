// -------------------------------------------------------------------------------
// Rejected Credentials
//
// Author: Alex Freidah
//
// A credential resolved when the server started can expire while it runs, as
// a session token does. Every call dispatch makes to a provider goes through
// here: one the platform rejects as unauthorized has its credential resolved
// again from the configured source and is made once more. Providers only
// classify the rejection and rebuild their client from new bytes. Each call is
// a client span calling the provider, and is counted with how long it took.
// -------------------------------------------------------------------------------

package dispatch

import (
	"context"
	"errors"
	"time"

	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/plugin"
	"github.com/afreidah/vagabond/internal/telemetry"
)

// authorized makes the call named call against provider under a span, and
// once more after the registry resolved the provider's credential again, when
// the first was rejected as unauthorized and a fresh credential is in place.
func authorized[T any](
	ctx context.Context, d *Dispatcher, provider plugin.Provider, call string, fn func(ctx context.Context) (T, error),
) (T, error) {
	name := provider.Name()
	op := telemetry.Op{Name: "provider." + call, Peer: name, Record: d.recordCall(name, call)}

	return telemetry.Run(ctx, d.tel, op, func(ctx context.Context) (T, error) {
		out, err := fn(ctx)
		if !errors.Is(err, plugin.ErrUnauthorized) {
			return out, err
		}

		retry, refreshErr := d.registry.Recredential(ctx, name)
		if refreshErr != nil {
			return out, errors.Join(err, refreshErr)
		}

		if !retry {
			return out, err
		}

		return fn(ctx)
	})
}

// recordCall counts one call to provider: how long it took, and its failure
// class when it failed.
func (d *Dispatcher) recordCall(provider, call string) func(time.Duration, error) {
	return func(took time.Duration, err error) {
		d.tel.Metrics.Providers.Calls.WithLabelValues(provider, call).Observe(took.Seconds())

		if err != nil {
			d.tel.Metrics.Providers.CallErrors.WithLabelValues(provider, call, failureClass(err)).Inc()
		}
	}
}

// status asks provider about id, through authorized and within callTimeout,
// since every loop that follows an execution starts here.
func (d *Dispatcher) status(ctx context.Context, provider plugin.Provider, id execution.ID) (execution.Status, error) {
	return bounded(ctx, func(ctx context.Context) (execution.Status, error) {
		return authorized(ctx, d, provider, "status", func(ctx context.Context) (execution.Status, error) {
			return provider.Status(ctx, id)
		})
	})
}

// result fetches what id produced from provider, through authorized and
// within callTimeout.
func (d *Dispatcher) result(ctx context.Context, provider plugin.Provider, id execution.ID) (*execution.Result, error) {
	return bounded(ctx, func(ctx context.Context) (*execution.Result, error) {
		return authorized(ctx, d, provider, "result", func(ctx context.Context) (*execution.Result, error) {
			return provider.Result(ctx, id)
		})
	})
}

// authorizedErr is authorized for a call that returns only an error.
func authorizedErr(
	ctx context.Context, d *Dispatcher, provider plugin.Provider, call string, fn func(ctx context.Context) error,
) error {
	_, err := authorized(ctx, d, provider, call, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, fn(ctx)
	})

	return err
}
