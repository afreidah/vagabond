// -------------------------------------------------------------------------------
// Store Contract Fixtures
//
// Author: Alex Freidah
//
// The store surface the contracts cover, and the dispatches and records they
// are run on. Each contract builds what it needs from these, so a rule reads
// as the writes it makes.
// -------------------------------------------------------------------------------

package statetest

import (
	"context"
	"testing"
	"time"

	"github.com/afreidah/vagabond/internal/execution"
)

// -------------------------------------------------------------------------
// INTERFACE
// -------------------------------------------------------------------------

// Store is the part of an execution store the contracts cover.
type Store interface {
	CreateDispatch(ctx context.Context, d *execution.Dispatch) error
	FinishDispatch(ctx context.Context, d *execution.Dispatch) error
	CloseDispatch(ctx context.Context, id execution.ID, lease execution.Lease, at time.Time) error
	RenewDispatch(ctx context.Context, id execution.ID, lease execution.Lease, until time.Time) (time.Time, error)
	RequestCancel(ctx context.Context, id execution.ID, at time.Time) error
	ClaimDispatches(ctx context.Context, owner string, now, until time.Time, skip []execution.ID) ([]*execution.Dispatch, error)
	GetDispatch(ctx context.Context, id execution.ID) (*execution.Dispatch, error)
	RunningDispatch(ctx context.Context, namespace, job string) (bool, error)
	ListDispatches(ctx context.Context, f execution.DispatchFilter) ([]*execution.Dispatch, error)

	Create(ctx context.Context, r *execution.Record, lease execution.Lease) error
	Save(ctx context.Context, r *execution.Record, lease execution.Lease) error
	Get(ctx context.Context, id execution.ID) (*execution.Record, error)
	DispatchExecutions(ctx context.Context, dispatch execution.ID) ([]*execution.Record, error)
	ListExecutions(ctx context.Context, f execution.Filter) ([]*execution.Record, error)

	AppendLog(ctx context.Context, id execution.ID, seq int64, data []byte, keepFrom int64, lease execution.Lease) error
	ReadLog(ctx context.Context, id execution.ID, fromSeq int64, each func(seq int64, data []byte) error) error

	Collect(ctx context.Context, now time.Time, keep execution.Retention) (execution.Collected, error)
}

// rule is one promise a store of type S makes, checked against a fresh store.
type rule[S any] struct {
	name  string
	check func(t *testing.T, s S)
}

// check runs each of rules against a fresh store from newStore.
func check[S any](t *testing.T, rules []rule[S], newStore func(t *testing.T) S) {
	for _, r := range rules {
		t.Run(r.name, func(t *testing.T) { r.check(t, newStore(t)) })
	}
}

// -------------------------------------------------------------------------
// FIXTURES
// -------------------------------------------------------------------------

// owner is who the contracts' dispatches are leased to when they begin, and
// claimer another server that claims them.
const (
	owner   = "server:a:1"
	claimer = "server:b:2"
)

// newID returns a fresh ID, failing the test if one cannot be made.
func newID(t *testing.T) execution.ID {
	t.Helper()

	id, err := execution.NewID()
	if err != nil {
		t.Fatalf("NewID() = %v", err)
	}

	return id
}

// dispatched records a running dispatch leased to owner under its first epoch
// until leaseUntil, after each of changes, and returns it.
func dispatched(
	t *testing.T, s interface {
		CreateDispatch(ctx context.Context, d *execution.Dispatch) error
	}, leaseUntil time.Time, changes ...func(*execution.Dispatch),
) *execution.Dispatch {
	t.Helper()

	now := time.Now().UTC().Truncate(time.Microsecond)

	d := &execution.Dispatch{
		ID:         newID(t),
		Namespace:  "default",
		Job:        "ci",
		Tasks:      1,
		State:      execution.DispatchRunning,
		Owner:      owner,
		Epoch:      1,
		LeaseUntil: leaseUntil.UTC().Truncate(time.Microsecond),
		Created:    now,
	}

	for _, change := range changes {
		change(d)
	}

	if err := s.CreateDispatch(t.Context(), d); err != nil {
		t.Fatalf("CreateDispatch() = %v", err)
	}

	return d
}

// recorded records an execution of d under d's lease, ended at ended when
// that is set and running otherwise, after each of changes, and returns it.
func recorded(
	t *testing.T, s interface {
		Create(ctx context.Context, r *execution.Record, lease execution.Lease) error
	}, d *execution.Dispatch, ended time.Time, changes ...func(*execution.Record),
) *execution.Record {
	t.Helper()

	id := newID(t)

	r := &execution.Record{
		ID:        id,
		State:     execution.StateRunning,
		UpdatedAt: time.Now().UTC().Truncate(time.Microsecond),
		Namespace: d.Namespace,
		Job:       d.Job,
		Dispatch:  d.ID,
		Task:      "test",
		Provider:  "box",
		Node:      "box-1",
		Attempt:   1,
	}

	if !ended.IsZero() {
		r.State, r.StartedAt, r.EndedAt = execution.StateSucceeded, ended.Add(-time.Second), ended
	}

	for _, change := range changes {
		change(r)
	}

	if err := s.Create(t.Context(), r, d.Lease()); err != nil {
		t.Fatalf("Create() = %v", err)
	}

	return r
}

// lapsed is a lease end already past, so a claim takes the dispatch.
func lapsed() time.Time {
	return time.Now().Add(-time.Minute)
}

// held is a lease end well ahead, so no claim takes the dispatch.
func held() time.Time {
	return time.Now().Add(time.Hour)
}
