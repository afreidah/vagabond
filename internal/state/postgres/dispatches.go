// -------------------------------------------------------------------------------
// Dispatch Persistence
//
// Author: Alex Freidah
//
// One row per run of a job. The owner's writes are conditional on the row
// still held under the caller's lease, its owner and epoch, so how a run ended
// is written once, by whoever holds it, with its event. The lease is held
// until the dispatch is done; a lapsed one is claimed in one statement, under
// the next epoch.
// -------------------------------------------------------------------------------

package postgres

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/afreidah/vagabond/internal/events"
	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/ptr"
	db "github.com/afreidah/vagabond/internal/state/postgres/sqlc"
)

// -------------------------------------------------------------------------
// WRITES
// -------------------------------------------------------------------------

// CreateDispatch records a run as it starts, leased to its owner, with its
// metadata. The ID is the primary key, so recording one twice fails.
func (s *Store) CreateDispatch(ctx context.Context, d *execution.Dispatch) error {
	meta, err := metaJSON(d.Meta)
	if err != nil {
		return fmt.Errorf("encode the metadata of dispatch %s: %w", d.ID, err)
	}

	return s.change(ctx, func(q *db.Queries) (*events.Event, error) {
		err := q.CreateDispatch(ctx, db.CreateDispatchParams{
			DispatchID: d.ID.String(),
			Namespace:  d.Namespace,
			Job:        d.Job,
			JobVersion: d.JobVersion,
			State:      string(d.State),
			CreatedAt:  d.Created,
			Tasks:      int64(d.Tasks),
			Owner:      d.Owner,
			LeaseUntil: d.LeaseUntil,
			Epoch:      d.Epoch,
			Meta:       meta,
		})
		if err != nil {
			return nil, fmt.Errorf("create dispatch %s: %w", d.ID, err)
		}

		return new(events.OfDispatch(d)), nil
	})
}

// FinishDispatch records how a run ended, only while it is still running and
// still held under d's lease.
func (s *Store) FinishDispatch(ctx context.Context, d *execution.Dispatch) error {
	return s.change(ctx, func(q *db.Queries) (*events.Event, error) {
		finished, err := q.FinishDispatch(ctx, db.FinishDispatchParams{
			State:      string(d.State),
			Error:      storable(d.Error),
			EndedAt:    nullTime(d.Ended),
			DispatchID: d.ID.String(),
			Owner:      d.Owner,
			Epoch:      d.Epoch,
		})
		if err != nil {
			return nil, fmt.Errorf("finish dispatch %s: %w", d.ID, err)
		}

		if err := affected(finished, execution.ErrStale, dispatchNamed(d.ID)); err != nil {
			return nil, err
		}

		return new(events.OfDispatch(d)), nil
	})
}

// CloseDispatch records under lease that every execution of the dispatch
// finished through release, which ends the lease.
func (s *Store) CloseDispatch(ctx context.Context, id execution.ID, lease execution.Lease, at time.Time) error {
	return s.serializable(ctx, func(q *db.Queries) error {
		closed, err := q.CloseDispatch(ctx, db.CloseDispatchParams{
			DoneAt:     &at,
			DispatchID: id.String(),
			Owner:      lease.Owner,
			Epoch:      lease.Epoch,
		})
		if err != nil {
			return fmt.Errorf("close dispatch %s: %w", id, err)
		}

		return affected(closed, execution.ErrStale, dispatchNamed(id))
	})
}

// RenewDispatch extends lease on an open dispatch to until and returns when a
// cancel was requested, zero if none. Stale once done or claimed.
func (s *Store) RenewDispatch(
	ctx context.Context, id execution.ID, lease execution.Lease, until time.Time,
) (time.Time, error) {
	var requested time.Time

	err := s.serializable(ctx, func(q *db.Queries) error {
		at, err := q.RenewDispatch(ctx, db.RenewDispatchParams{
			LeaseUntil: until,
			DispatchID: id.String(),
			Owner:      lease.Owner,
			Epoch:      lease.Epoch,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%w: dispatch %s", execution.ErrStale, id)
		}

		if err != nil {
			return fmt.Errorf("renew dispatch %s: %w", id, err)
		}

		requested = ptr.Deref(at)

		return nil
	})

	return requested, err
}

// RequestCancel asks whoever holds an open dispatch to cancel it, and writes a
// stopping event so that server hears of it at once. The first request's time
// stands. A dispatch already done is left alone.
func (s *Store) RequestCancel(ctx context.Context, id execution.ID, at time.Time) error {
	return s.change(ctx, func(q *db.Queries) (*events.Event, error) {
		rows, err := q.RequestCancel(ctx, db.RequestCancelParams{RequestedAt: &at, DispatchID: id.String()})
		if err != nil {
			return nil, fmt.Errorf("request cancel of dispatch %s: %w", id, err)
		}

		// A dispatch already done has nothing to stop
		if len(rows) == 0 {
			return nil, nil
		}

		d, err := dispatchOf(&rows[0])
		if err != nil {
			return nil, err
		}

		return new(events.OfStopRequest(d)), nil
	})
}

// ClaimDispatches takes over every dispatch not yet done whose lease lapsed
// before now, except those in skip, leasing each to owner until until under
// its next epoch, and returns them.
func (s *Store) ClaimDispatches(
	ctx context.Context, owner string, now, until time.Time, skip []execution.ID,
) ([]*execution.Dispatch, error) {
	var claimed []*execution.Dispatch

	skipped := make([]string, 0, len(skip))
	for _, id := range skip {
		skipped = append(skipped, id.String())
	}

	err := s.serializable(ctx, func(q *db.Queries) error {
		rows, err := q.ClaimDispatches(ctx, db.ClaimDispatchesParams{
			Owner: owner, LeaseUntil: until, Now: now, Skip: skipped,
		})
		if err != nil {
			return fmt.Errorf("claim dispatches: %w", err)
		}

		claimed, err = mapRows(rows, dispatchOf)

		return err
	})

	return claimed, err
}

// -------------------------------------------------------------------------
// READS
// -------------------------------------------------------------------------

// GetDispatch reads the record of one run.
func (s *Store) GetDispatch(ctx context.Context, id execution.ID) (*execution.Dispatch, error) {
	row, err := s.queries.GetDispatch(ctx, id.String())
	if err != nil {
		return nil, readErr(err, execution.ErrNotFound, dispatchNamed(id))
	}

	return dispatchOf(&row)
}

// ListDispatches returns the dispatches f picks, newest first.
func (s *Store) ListDispatches(ctx context.Context, f execution.DispatchFilter) ([]*execution.Dispatch, error) {
	rows, err := s.queries.ListDispatches(ctx, db.ListDispatchesParams{
		Namespace: f.Namespace,
		Job:       f.Job,
		State:     string(f.State),
		MaxRows:   int32(min(f.Limit, math.MaxInt32)), //nolint:gosec // bounded above
	})
	if err != nil {
		return nil, fmt.Errorf("list dispatches in %s: %w", f.Namespace, err)
	}

	return mapRows(rows, dispatchOf)
}

// RunningDispatch reports whether any dispatch of a job has no verdict yet,
// whichever server owns it.
func (s *Store) RunningDispatch(ctx context.Context, namespace, job string) (bool, error) {
	running, err := s.queries.RunningDispatch(ctx, db.RunningDispatchParams{Namespace: namespace, Job: job})
	if err != nil {
		return false, fmt.Errorf("look for a running dispatch of %s: %w", job, err)
	}

	return running, nil
}

// dispatchOf rebuilds a dispatch from its row. A null end is a run still
// going, a null done one whose executions are still finishing.
func dispatchOf(row *db.Dispatch) (*execution.Dispatch, error) {
	id, err := execution.ParseID(row.DispatchID)
	if err != nil {
		return nil, fmt.Errorf("dispatch row: %w", err)
	}

	d := &execution.Dispatch{
		ID:         id,
		Namespace:  row.Namespace,
		Job:        row.Job,
		JobVersion: row.JobVersion,
		Tasks:      int(row.Tasks),
		State:      execution.DispatchState(row.State),
		Error:      row.Error,
		Owner:      row.Owner,
		Epoch:      row.Epoch,
		LeaseUntil: row.LeaseUntil,
		Created:    row.CreatedAt,
	}

	d.Ended = ptr.Deref(row.EndedAt)
	d.CancelRequested = ptr.Deref(row.CancelRequestedAt)
	d.Done = ptr.Deref(row.DoneAt)

	if d.Meta, err = metaOf(row.Meta); err != nil {
		return nil, fmt.Errorf("dispatch %s metadata: %w", id, err)
	}

	return d, nil
}

// dispatchNamed is how an error names dispatch id, so a stale write and a
// missing read word it the same.
func dispatchNamed(id execution.ID) string {
	return "dispatch " + id.String()
}

// -------------------------------------------------------------------------
// COLLECTION
// -------------------------------------------------------------------------

// Collect deletes the output of executions that ended keep.Logs before now,
// then every dispatch done keep.Executions before now, with its executions
// and their output, then the events written keep.Events before now, in one
// transaction.
func (s *Store) Collect(ctx context.Context, now time.Time, keep execution.Retention) (execution.Collected, error) {
	var c execution.Collected

	err := s.serializable(ctx, func(q *db.Queries) error {
		logs, err := q.PruneExecutionLogs(ctx, new(now.Add(-keep.Logs)))
		if err != nil {
			return fmt.Errorf("collect output: %w", err)
		}

		gone, err := q.CollectDispatches(ctx, new(now.Add(-keep.Executions)))
		if err != nil {
			return fmt.Errorf("collect dispatches: %w", err)
		}

		pruned, err := q.PruneEvents(ctx, now.Add(-keep.Events))
		if err != nil {
			return fmt.Errorf("collect events: %w", err)
		}

		c = execution.Collected{
			Logs: int(logs), Dispatches: int(gone.Dispatches), Executions: int(gone.Executions), Events: int(pruned),
		}

		return nil
	})

	return c, err
}
