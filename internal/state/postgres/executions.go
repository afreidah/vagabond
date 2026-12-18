// -------------------------------------------------------------------------------
// Execution Persistence
//
// Author: Alex Freidah
//
// One row per attempt, written only under its dispatch's lease. Each write
// carries the whole record under the serializable retry, so repeating one
// changes nothing, and writes an event when it creates the record or changes
// its state.
// -------------------------------------------------------------------------------

package postgres

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/afreidah/vagabond/internal/events"
	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/ptr"
	"github.com/afreidah/vagabond/internal/quota"
	db "github.com/afreidah/vagabond/internal/state/postgres/sqlc"
)

// -------------------------------------------------------------------------
// WRITES
// -------------------------------------------------------------------------

// Create records a new execution while its dispatch is held under lease.
// Recording an ID twice fails; a lease no longer held is execution.ErrStale.
func (s *Store) Create(ctx context.Context, r *execution.Record, lease execution.Lease) error {
	params := rowOf(r)
	params.Owner, params.Epoch = lease.Owner, lease.Epoch

	return s.serializable(ctx, func(q *db.Queries) error {
		created, err := q.CreateExecution(ctx, params)
		if err != nil {
			return fmt.Errorf("create execution %s: %w", r.ID, err)
		}

		if err := held(created, r.ID); err != nil {
			return err
		}

		return appendEvents(ctx, q, events.OfExecution(r))
	})
}

// Save writes r over the stored record while r's dispatch is still held under
// lease, whatever state the stored record is in, and writes an event when the
// state changed.
func (s *Store) Save(ctx context.Context, r *execution.Record, lease execution.Lease) error {
	row := rowOf(r)

	params := db.SaveExecutionParams{
		State:         row.State,
		ProviderID:    row.ProviderID,
		Failure:       row.Failure,
		StartedAt:     row.StartedAt,
		EndedAt:       row.EndedAt,
		UpdatedAt:     row.UpdatedAt,
		ExitCode:      row.ExitCode,
		DurationMs:    row.DurationMs,
		BilledCpu:     row.BilledCpu,
		BilledMemory:  row.BilledMemory,
		BilledMs:      row.BilledMs,
		LogsTruncated: row.LogsTruncated,
		Reason:        row.Reason,
		LogsStart:     row.LogsStart,
		LogsAt:        row.LogsAt,
		ReleasedAt:    row.ReleasedAt,
		ID:            row.ID,
		Owner:         lease.Owner,
		Epoch:         lease.Epoch,
	}

	return s.serializable(ctx, func(q *db.Queries) error {
		stored, err := q.ExecutionState(ctx, params.ID)
		if err != nil {
			return fmt.Errorf("read the state of execution %s: %w", r.ID, err)
		}

		saved, err := q.SaveExecution(ctx, params)
		if err != nil {
			return fmt.Errorf("save execution %s: %w", r.ID, err)
		}

		if err := held(saved, r.ID); err != nil {
			return err
		}

		// A save that only moves output or billing along is no event
		if len(stored) == 0 || stored[0] == params.State {
			return nil
		}

		return appendEvents(ctx, q, events.OfExecution(r))
	})
}

// held turns a write to id that changed nothing into execution.ErrStale: its
// dispatch is no longer held under the caller's lease.
func held(changed int64, id execution.ID) error {
	return affected(changed, execution.ErrStale, id.String()+" is no longer held under this lease")
}

// -------------------------------------------------------------------------
// READS
// -------------------------------------------------------------------------

// Get reads the record for id.
func (s *Store) Get(ctx context.Context, id execution.ID) (*execution.Record, error) {
	row, err := s.queries.GetExecution(ctx, id.String())
	if err != nil {
		return nil, readErr(err, execution.ErrNotFound, "execution "+id.String())
	}

	return recordOf(&row)
}

// ListExecutions returns the records f picks, newest first, at most f.Limit of
// them.
func (s *Store) ListExecutions(ctx context.Context, f execution.Filter) ([]*execution.Record, error) {
	rows, err := s.queries.ListExecutions(ctx, db.ListExecutionsParams{
		Namespace: f.Namespace,
		Job:       f.Job,
		State:     string(f.State),
		Provider:  f.Provider,
		MaxRows:   int32(min(f.Limit, math.MaxInt32)), //nolint:gosec // bounded above
	})
	if err != nil {
		return nil, fmt.Errorf("list executions in %s: %w", f.Namespace, err)
	}

	return mapRows(rows, recordOf)
}

// DispatchExecutions returns every execution of one dispatch, oldest first.
func (s *Store) DispatchExecutions(ctx context.Context, dispatch execution.ID) ([]*execution.Record, error) {
	rows, err := s.queries.ListDispatchExecutions(ctx, dispatch.String())
	if err != nil {
		return nil, fmt.Errorf("list executions of dispatch %s: %w", dispatch, err)
	}

	return mapRows(rows, recordOf)
}

// -------------------------------------------------------------------------
// MAPPING
// -------------------------------------------------------------------------

// rowOf flattens a record into the columns an insert writes, leaving the lease
// to the caller. Zero times and an absent result are nulls. The output is
// stored apart, so a result's own copy of it is not.
func rowOf(r *execution.Record) db.CreateExecutionParams {
	row := db.CreateExecutionParams{
		ID:            r.ID.String(),
		Namespace:     r.Namespace,
		Job:           r.Job,
		JobVersion:    r.JobVersion,
		Task:          r.Task,
		Provider:      r.Provider,
		Node:          r.Node,
		Attempt:       int64(r.Attempt),
		Cpu:           int64(r.CPU),
		Memory:        int64(r.Memory),
		TimeoutMs:     r.Timeout.Milliseconds(),
		State:         string(r.State),
		ProviderID:    storable(r.ProviderID),
		Failure:       r.Failure,
		CreatedAt:     r.ID.Created(),
		StartedAt:     nullTime(r.StartedAt),
		EndedAt:       nullTime(r.EndedAt),
		UpdatedAt:     r.UpdatedAt,
		ReleasedAt:    nullTime(r.Released),
		LogsAt:        nullTime(r.LogsAt),
		LogsStart:     r.LogsStart,
		LogsTruncated: r.LogsTruncated,
	}

	if !r.Previous.IsZero() {
		row.PreviousID = r.Previous.String()
	}

	if !r.Dispatch.IsZero() {
		row.DispatchID = r.Dispatch.String()
	}

	result := r.Result
	if result == nil {
		return row
	}

	row.DurationMs = new(result.Duration.Milliseconds())
	row.Reason = storable(result.Reason)

	if result.ExitCode != nil {
		row.ExitCode = new(int64(*result.ExitCode))
	}

	if b := result.Billed; b != nil {
		row.BilledCpu = new(int64(b.CPU))
		row.BilledMemory = new(int64(b.Memory))
		row.BilledMs = new(b.Duration.Milliseconds())
	}

	return row
}

// recordOf rebuilds a record from its row. A null duration means no result was
// recorded.
func recordOf(row *db.Execution) (*execution.Record, error) {
	id, err := execution.ParseID(row.ID)
	if err != nil {
		return nil, fmt.Errorf("execution row: %w", err)
	}

	r := &execution.Record{
		ID:         id,
		State:      execution.State(row.State),
		ProviderID: row.ProviderID,
		StartedAt:  ptr.Deref(row.StartedAt),
		EndedAt:    ptr.Deref(row.EndedAt),
		UpdatedAt:  row.UpdatedAt,
		Namespace:  row.Namespace,
		Job:        row.Job,
		JobVersion: row.JobVersion,
		Task:       row.Task,
		Provider:   row.Provider,
		Node:       row.Node,
		Attempt:    int(row.Attempt),
		CPU:        int(row.Cpu),
		Memory:     int(row.Memory),
		Timeout:    time.Duration(row.TimeoutMs) * time.Millisecond,
		Failure:    row.Failure,
		Released:   ptr.Deref(row.ReleasedAt),

		LogsAt:        ptr.Deref(row.LogsAt),
		LogsStart:     row.LogsStart,
		LogsTruncated: row.LogsTruncated,
	}

	if row.PreviousID != "" {
		if r.Previous, err = execution.ParseID(row.PreviousID); err != nil {
			return nil, fmt.Errorf("execution row previous: %w", err)
		}
	}

	if row.DispatchID != "" {
		if r.Dispatch, err = execution.ParseID(row.DispatchID); err != nil {
			return nil, fmt.Errorf("execution row dispatch: %w", err)
		}
	}

	if row.DurationMs == nil {
		return r, nil
	}

	r.Result = &execution.Result{
		ID:       id,
		Duration: time.Duration(*row.DurationMs) * time.Millisecond,
		Reason:   row.Reason,
	}

	if row.ExitCode != nil {
		r.Result.ExitCode = new(int(*row.ExitCode))
	}

	if row.BilledMs != nil {
		r.Result.Billed = &quota.Usage{
			CPU:      int(ptr.Deref(row.BilledCpu)),
			Memory:   int(ptr.Deref(row.BilledMemory)),
			Duration: time.Duration(*row.BilledMs) * time.Millisecond,
		}
	}

	return r, nil
}

// storable is s as a TEXT column takes it. Postgres refuses NUL and invalid
// UTF-8 there for good, so a platform's wording could otherwise leave a write
// retried forever; NUL is dropped and invalid bytes replaced.
func storable(s string) string {
	return strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), string(utf8.RuneError))
}
