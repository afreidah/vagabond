// -------------------------------------------------------------------------------
// Postgres Store
//
// Author: Alex Freidah
//
// The connection pool, migrations and transaction retry every persistence call
// shares. One implementation for Postgres and CockroachDB: Cockroach speaks the
// same wire protocol, and this schema stays clear of the places the two
// disagree.
// -------------------------------------------------------------------------------

package postgres

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"net"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib" // database/sql driver, for goose
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"

	"github.com/afreidah/vagabond/internal/backoff"
	"github.com/afreidah/vagabond/internal/events"
	"github.com/afreidah/vagabond/internal/state"
	db "github.com/afreidah/vagabond/internal/state/postgres/sqlc"
	"github.com/afreidah/vagabond/internal/telemetry"
)

// -------------------------------------------------------------------------
// CONSTANTS
// -------------------------------------------------------------------------

// migrationFS holds the schema migrations, compiled into the binary.
//
//go:embed migrations/*.sql
var migrationFS embed.FS

// SchemaVersion is the migration version this binary expects. Raised with every
// migration added.
const SchemaVersion = 21

// connectTimeout bounds opening a connection when the DSN sets none, so an
// unreachable database fails a request quickly rather than holding it.
const connectTimeout = 5 * time.Second

// -------------------------------------------------------------------------
// TYPES
// -------------------------------------------------------------------------

// Store holds the connection pool and the generated queries. Its broker is
// given each change's event once the change is saved, so waiters on this
// server and the other servers hear of it without asking the database.
type Store struct {
	events.Broker

	pool    *pgxpool.Pool
	queries *db.Queries
	dsn     string
}

// -------------------------------------------------------------------------
// LIFECYCLE
// -------------------------------------------------------------------------

// Open connects and verifies the connection before returning, so a bad DSN is
// an error at startup rather than a dispatch failing for no visible reason.
// Every query is timed and traced through tel, which keeps nothing when nil.
func Open(ctx context.Context, dsn string, tel *telemetry.Telemetry) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse dsn: %w", err)
	}

	if cfg.ConnConfig.ConnectTimeout == 0 {
		cfg.ConnConfig.ConnectTimeout = connectTimeout
	}

	tel = tel.Named("store")
	cfg.ConnConfig.Tracer = queryTracer{tel}

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}

	watchPool(pool, tel)

	if err := pool.Ping(ctx); err != nil {
		pool.Close()

		return nil, fmt.Errorf("%w: %w", state.ErrUnavailable, err)
	}

	return &Store{pool: pool, queries: db.New(classified{pool: pool}), dsn: dsn}, nil
}

// Close releases the pool.
func (s *Store) Close() {
	s.pool.Close()
}

// Ping reports whether the database answers, as state.ErrUnavailable when it
// does not.
func (s *Store) Ping(ctx context.Context) error {
	return unavailable(s.pool.Ping(ctx))
}

// Migrate applies the embedded migrations, skipping the ones already recorded.
// goose wants a database/sql handle, so one is opened for the duration only.
// A lock row in goose_lock lets only one server migrate at a time. The others
// wait for it, then find nothing left to apply. The lock is a table row rather
// than an advisory lock because CockroachDB has no advisory locks.
func (s *Store) Migrate(ctx context.Context) error {
	handle, err := sql.Open("pgx", s.dsn)
	if err != nil {
		return fmt.Errorf("open migration connection: %w", err)
	}

	defer handle.Close()

	migrations, err := fs.Sub(migrationFS, "migrations")
	if err != nil {
		return fmt.Errorf("migration filesystem: %w", err)
	}

	locker, err := lock.NewPostgresTableLocker()
	if err != nil {
		return fmt.Errorf("migration lock: %w", err)
	}

	provider, err := goose.NewProvider(goose.DialectPostgres, handle, migrations, goose.WithLocker(locker))
	if err != nil {
		return fmt.Errorf("migration provider: %w", err)
	}

	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("apply migrations: %w", err)
	}

	return nil
}

// -------------------------------------------------------------------------
// TRANSACTIONS
// -------------------------------------------------------------------------

// Serialization failures are retried this many times, the backoff doubling from
// serializationBackoff to serializationBackoffMax with jitter so contenders
// spread out instead of colliding again in lockstep.
const (
	serializationAttempts   = 10
	serializationBackoff    = 5 * time.Millisecond
	serializationBackoffMax = 500 * time.Millisecond
)

// serializationFailure is SQLSTATE 40001. Postgres raises it under serializable
// isolation; CockroachDB raises it for any contended transaction.
const serializationFailure = "40001"

// serializable runs fn in a serializable transaction, retrying it whole on a
// serialization failure.
func (s *Store) serializable(ctx context.Context, fn func(*db.Queries) error) error {
	var err error

	for attempt := range serializationAttempts {
		if attempt > 0 {
			if err := backoff.Sleep(ctx, retryDelay(attempt)); err != nil {
				return err
			}
		}

		err = s.transaction(ctx, fn)
		if !isSerializationFailure(err) {
			return unavailable(err)
		}
	}

	return fmt.Errorf("gave up after %d serialization failures: %w", serializationAttempts, err)
}

// change runs fn in a serializable transaction and saves the event fn returns
// as the transaction's last write. Once the transaction commits, the event is
// published to the broker. fn returns no event when it changed nothing worth
// one.
func (s *Store) change(ctx context.Context, fn func(*db.Queries) (*events.Event, error)) error {
	var written *events.Event

	err := s.serializable(ctx, func(q *db.Queries) error {
		// A retry starts over, so only the attempt that commits leaves an event
		written = nil

		e, err := fn(q)
		if err != nil || e == nil {
			return err
		}

		written = e

		return appendEvent(ctx, q, e)
	})

	if err == nil && written != nil {
		s.Publish(*written)
	}

	return err
}

// unavailable marks err as state.ErrUnavailable when it is the database not
// answering: a connection that could not be opened, one that broke or that the
// driver already closed, or a timeout. Anything else is returned unchanged.
func unavailable(err error) error {
	_, connect := errors.AsType[*pgconn.ConnectError](err)
	_, network := errors.AsType[net.Error](err)

	switch {
	case err == nil:
		return nil
	case connect, network, pgconn.Timeout(err), errors.Is(err, pgconn.ErrConnClosed),
		errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return fmt.Errorf("%w: %w", state.ErrUnavailable, err)
	default:
		return err
	}
}

// retryDelay is a random wait up to the attempt's exponential ceiling. Full
// jitter, so transactions that failed together do not retry together.
func retryDelay(attempt int) time.Duration {
	ceiling := backoff.Exponential(serializationBackoff, serializationBackoffMax, attempt)

	return rand.N(ceiling) + 1 //nolint:gosec // jitter, not a secret
}

// transaction runs fn in one serializable transaction. Rollback after a commit
// is a no-op, so it is deferred unconditionally.
func (s *Store) transaction(ctx context.Context, fn func(*db.Queries) error) error {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}

	defer func() { _ = tx.Rollback(ctx) }()

	if err := fn(s.queries.WithTx(tx)); err != nil {
		return err
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit: %w", err)
	}

	return nil
}

// isSerializationFailure reports whether err is SQLSTATE 40001, which a whole
// transaction retry can resolve.
func isSerializationFailure(err error) bool {
	pgErr, ok := errors.AsType[*pgconn.PgError](err)

	return ok && pgErr.Code == serializationFailure
}

// -------------------------------------------------------------------------
// ROWS
// -------------------------------------------------------------------------

// readErr is the error for a failed read of what: notFound when no row
// matched, the database's own error otherwise.
func readErr(err, notFound error, what string) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("%w: %s", notFound, what)
	}

	return fmt.Errorf("read %s: %w", what, err)
}

// affected is the error for a conditional write to what that changed n rows:
// none when it changed nothing, because its condition no longer held.
func affected(n int64, none error, what string) error {
	if n == 0 {
		return fmt.Errorf("%w: %s", none, what)
	}

	return nil
}

// mapRows maps each row through to, in order, stopping at the first row it
// cannot map.
func mapRows[R, T any](rows []R, to func(*R) (T, error)) ([]T, error) {
	out := make([]T, 0, len(rows))

	for i := range rows {
		v, err := to(&rows[i])
		if err != nil {
			return nil, err
		}

		out = append(out, v)
	}

	return out, nil
}

// nullTime is t as a nullable column takes it: nil for the zero time, which
// ptr.Deref turns back into the zero time on the way out.
func nullTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}

	return &t
}

// metaJSON is a run's metadata as a meta column takes it: the empty object for
// none, which is also every such column's default.
func metaJSON(meta map[string]string) ([]byte, error) {
	if len(meta) == 0 {
		return []byte("{}"), nil
	}

	return json.Marshal(meta)
}

// metaOf reads a meta column back, the empty object as nil, as metadata that
// was never given reads.
func metaOf(raw []byte) (map[string]string, error) {
	var meta map[string]string
	if err := json.Unmarshal(raw, &meta); err != nil || len(meta) == 0 {
		return nil, err
	}

	return meta, nil
}

// -------------------------------------------------------------------------
// SCHEMA
// -------------------------------------------------------------------------

// VerifySchema checks that the database is at exactly the version this binary
// expects. Older means a migration failed partway; newer, an outdated binary.
func (s *Store) VerifySchema(ctx context.Context) error {
	var version int64

	err := s.pool.QueryRow(ctx,
		"SELECT COALESCE(MAX(version_id), 0) FROM goose_db_version WHERE is_applied = true",
	).Scan(&version)
	if err != nil {
		return fmt.Errorf("query schema version: %w", err)
	}

	switch {
	case version < SchemaVersion:
		return fmt.Errorf("database schema is at version %d, older than the %d this binary expects; a migration may have failed partway",
			version, SchemaVersion)

	case version > SchemaVersion:
		return fmt.Errorf("database schema is at version %d, newer than the %d this binary expects; upgrade vagabond",
			version, SchemaVersion)
	}

	return nil
}
