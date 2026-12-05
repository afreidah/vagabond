// -------------------------------------------------------------------------------
// Query Telemetry Tests
//
// Author: Alex Freidah
//
// A query is named from sqlc's comment, timed under that name, counted when it
// fails, and traced under the trace it runs in.
// -------------------------------------------------------------------------------

package postgres

import (
	"errors"
	"log/slog"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus/testutil"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/afreidah/vagabond/internal/telemetry"
)

// sqlc's name comment names a query, and anything else is other.
func TestQueryName(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"-- name: ClaimDispatches :many\nSELECT 1": "ClaimDispatches",
		"-- name: Ping":               "Ping",
		"SELECT pg_advisory_lock($1)": "other",
	}

	for sql, want := range tests {
		if got := queryName(sql); got != want {
			t.Errorf("queryName(%q) = %q, want %q", sql, got, want)
		}
	}
}

// A query is timed and counted failed by name, and is a span under the trace
// it runs in.
func TestQueryTracer(t *testing.T) {
	t.Parallel()

	spans := tracetest.NewSpanRecorder()
	tel := telemetry.Of(slog.New(slog.DiscardHandler), sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans)))
	tracer := queryTracer{tel}
	sql := "-- name: GetDispatch :one\nSELECT 1"

	parent, end := tel.Start(t.Context(), telemetry.Op{Name: "dispatch"})

	ctx := tracer.TraceQueryStart(parent, nil, pgx.TraceQueryStartData{SQL: sql})
	tracer.TraceQueryEnd(ctx, nil, pgx.TraceQueryEndData{Err: errors.New("connection refused")})
	end(nil)

	if n := testutil.CollectAndCount(tel.Metrics.Store.Queries, "vagabond_store_query_seconds"); n != 1 {
		t.Errorf("timed %d queries, want 1", n)
	}

	if n := testutil.ToFloat64(tel.Metrics.Store.QueryErrors.WithLabelValues("GetDispatch")); n != 1 {
		t.Errorf("counted %v failed queries, want 1", n)
	}

	if ended := spans.Ended(); len(ended) != 2 || ended[0].Name() != "store.GetDispatch" {
		t.Errorf("spans = %v, want the query's under the dispatch's", ended)
	}

	// Ending a query pgx never started is harmless
	tracer.TraceQueryEnd(t.Context(), nil, pgx.TraceQueryEndData{})
}
