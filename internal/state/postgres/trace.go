// -------------------------------------------------------------------------------
// Query Telemetry
//
// Author: Alex Freidah
//
// Every query the pool runs is timed by name, the one sqlc writes at its head
// as "-- name: X", and is a client span calling postgres within a trace
// already under way. A query outside one, such as an upkeep read every few
// seconds, starts none. The pool's connections are read into a gauge when
// scraped.
// -------------------------------------------------------------------------------

package postgres

import (
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/afreidah/vagabond/internal/telemetry"
)

// queryTracer times and traces each query through tel.
type queryTracer struct {
	tel *telemetry.Telemetry
}

// queryEnded is the context key a query's span-ending function is kept
// under between its start and its end.
type queryEnded struct{}

// TraceQueryStart opens the query's span and keeps the function that ends it
// on the context pgx hands TraceQueryEnd.
func (q queryTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	name := queryName(data.SQL)

	ctx, end := q.tel.Start(ctx, telemetry.Op{Name: "store." + name, Peer: "postgres", Record: q.record(name)})

	return context.WithValue(ctx, queryEnded{}, end)
}

// TraceQueryEnd ends the query's span with the error it ended with.
func (q queryTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	if end, ok := ctx.Value(queryEnded{}).(func(error)); ok {
		end(data.Err)
	}
}

// record counts one run of query name: how long it took, and whether it
// failed.
func (q queryTracer) record(name string) func(time.Duration, error) {
	return func(took time.Duration, err error) {
		q.tel.Metrics.Store.Queries.WithLabelValues(name).Observe(took.Seconds())

		if err != nil {
			q.tel.Metrics.Store.QueryErrors.WithLabelValues(name).Inc()
		}
	}
}

// queryName is the name sqlc gave a query, or "other" for one it did not
// write.
func queryName(sql string) string {
	rest, ok := strings.CutPrefix(sql, "-- name: ")
	if !ok {
		return "other"
	}

	name, _, _ := strings.Cut(rest, " ")

	return name
}

// watchPool reads the pool's connections into tel's gauge when scraped.
func watchPool(pool *pgxpool.Pool, tel *telemetry.Telemetry) {
	tel.Metrics.Store.Connections.Watch(func(emit telemetry.Emit) {
		stat := pool.Stat()

		emit(float64(stat.AcquiredConns()), "acquired")
		emit(float64(stat.IdleConns()), "idle")
		emit(float64(stat.TotalConns()), "total")
		emit(float64(stat.MaxConns()), "max")
	})
}
