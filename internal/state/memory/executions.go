// -------------------------------------------------------------------------------
// Memory Execution Store
//
// Author: Alex Freidah
//
// Dispatches, execution records and their output in maps, for local mode
// without a database and for tests. The same rules as the Postgres store:
// executions and output are written only under the dispatch's lease. Lost
// with the process.
// -------------------------------------------------------------------------------

package memory

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/afreidah/vagabond/internal/events"
	"github.com/afreidah/vagabond/internal/execution"
)

// -------------------------------------------------------------------------
// TYPES
// -------------------------------------------------------------------------

// Executions holds dispatches, execution records and their output by ID, the
// output as chunks by number. It writes an event to events as a dispatch is
// created and ends, and as an execution is created and changes state.
type Executions struct {
	mu         sync.Mutex
	dispatches map[execution.ID]execution.Dispatch
	records    map[execution.ID]execution.Record
	logs       map[execution.ID]map[int64][]byte
	events     *EventLog
}

// NewExecutions returns an empty store.
func NewExecutions() *Executions {
	return &Executions{
		dispatches: make(map[execution.ID]execution.Dispatch),
		records:    make(map[execution.ID]execution.Record),
		logs:       make(map[execution.ID]map[int64][]byte),
	}
}

// -------------------------------------------------------------------------
// DISPATCHES
// -------------------------------------------------------------------------

// CreateDispatch records a run as it starts. An ID already recorded is
// refused.
func (s *Executions) CreateDispatch(_ context.Context, d *execution.Dispatch) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.dispatches[d.ID]; ok {
		return fmt.Errorf("dispatch %s already recorded", d.ID)
	}

	s.dispatches[d.ID] = *dispatchCopy(d)
	s.events.append(events.OfDispatch(d))

	return nil
}

// FinishDispatch records the verdict of a run still running under d's lease,
// and keeps the time it was created.
func (s *Executions) FinishDispatch(_ context.Context, d *execution.Dispatch) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	stored, ok := s.held(d.ID, d.Lease())
	if !ok || stored.State != execution.DispatchRunning {
		return fmt.Errorf("%w: dispatch %s", execution.ErrStale, d.ID)
	}

	stored.State, stored.Error, stored.Ended = d.State, d.Error, d.Ended
	s.dispatches[d.ID] = stored
	s.events.append(events.OfDispatch(&stored))

	return nil
}

// CloseDispatch records under lease that every execution of the dispatch
// finished through release, which ends the lease.
func (s *Executions) CloseDispatch(_ context.Context, id execution.ID, lease execution.Lease, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	stored, ok := s.held(id, lease)
	if !ok {
		return fmt.Errorf("%w: dispatch %s", execution.ErrStale, id)
	}

	stored.Done = at
	s.dispatches[id] = stored

	return nil
}

// RenewDispatch extends lease on an open dispatch to until and returns when a
// cancel was requested, zero if none. Stale once done or claimed.
func (s *Executions) RenewDispatch(
	_ context.Context, id execution.ID, lease execution.Lease, until time.Time,
) (time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	stored, ok := s.held(id, lease)
	if !ok {
		return time.Time{}, fmt.Errorf("%w: dispatch %s", execution.ErrStale, id)
	}

	stored.LeaseUntil = until
	s.dispatches[id] = stored

	return stored.CancelRequested, nil
}

// RequestCancel asks whoever holds an open dispatch to cancel it, and writes a
// stopping event so that server hears of it at once. The first request's time
// stands. A dispatch already done is left alone.
func (s *Executions) RequestCancel(_ context.Context, id execution.ID, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	stored, ok := s.dispatches[id]
	if !ok || !stored.Done.IsZero() {
		return nil
	}

	if stored.CancelRequested.IsZero() {
		stored.CancelRequested = at
		s.dispatches[id] = stored
	}

	s.events.append(events.OfStopRequest(&stored))

	return nil
}

// ClaimDispatches takes every open dispatch whose lease lapsed before now,
// except those in skip, leasing each to owner until until under its next epoch.
func (s *Executions) ClaimDispatches(
	_ context.Context, owner string, now, until time.Time, skip []execution.ID,
) ([]*execution.Dispatch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var claimed []*execution.Dispatch

	for id := range s.dispatches {
		stored := s.dispatches[id]
		if !stored.Done.IsZero() || !stored.LeaseUntil.Before(now) || slices.Contains(skip, id) {
			continue
		}

		stored.Owner, stored.LeaseUntil = owner, until
		stored.Epoch++
		s.dispatches[id] = stored
		claimed = append(claimed, dispatchCopy(&stored))
	}

	return claimed, nil
}

// held returns the dispatch for id when it is open and held under lease.
// Callers hold the mutex.
func (s *Executions) held(id execution.ID, lease execution.Lease) (execution.Dispatch, bool) {
	stored, ok := s.dispatches[id]

	return stored, ok && stored.Done.IsZero() && stored.Lease() == lease
}

// GetDispatch returns a copy of the dispatch record for id.
func (s *Executions) GetDispatch(_ context.Context, id execution.ID) (*execution.Dispatch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	stored, ok := s.dispatches[id]
	if !ok {
		return nil, fmt.Errorf("%w: dispatch %s", execution.ErrNotFound, id)
	}

	return dispatchCopy(&stored), nil
}

// ListDispatches returns copies of the dispatches f picks, newest first. IDs
// are UUIDv7, so their order is the order they were created in.
func (s *Executions) ListDispatches(_ context.Context, f execution.DispatchFilter) ([]*execution.Dispatch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := collect(s.dispatches, f.Matches, dispatchCopy)
	slices.Reverse(out)

	return out[:min(f.Limit, len(out))], nil
}

// dispatchCopy is d with a metadata map of its own, so neither the store nor
// its caller sees the other change it.
func dispatchCopy(d *execution.Dispatch) *execution.Dispatch {
	out := *d
	out.Meta = maps.Clone(d.Meta)

	return &out
}

// RunningDispatch reports whether any dispatch of a job has no verdict yet,
// whichever server owns it.
func (s *Executions) RunningDispatch(_ context.Context, namespace, job string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for id := range s.dispatches {
		if d := s.dispatches[id]; d.Namespace == namespace && d.Job == job && d.State == execution.DispatchRunning {
			return true, nil
		}
	}

	return false, nil
}

// Ping reports the store reachable, which memory always is.
func (s *Executions) Ping(context.Context) error {
	return nil
}

// -------------------------------------------------------------------------
// RECORDS
// -------------------------------------------------------------------------

// Create records a new execution while its dispatch is held under lease.
// Recording an ID twice fails; a lease no longer held is execution.ErrStale.
func (s *Executions) Create(_ context.Context, r *execution.Record, lease execution.Lease) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.records[r.ID]; ok {
		return fmt.Errorf("execution %s already recorded", r.ID)
	}

	if _, ok := s.held(r.Dispatch, lease); !ok {
		return stale(r.ID)
	}

	s.records[r.ID] = clone(r)
	s.events.append(events.OfExecution(r))

	return nil
}

// Save writes r over the stored record, whatever its state, while r's
// dispatch is held under lease; otherwise execution.ErrStale. A change of
// state writes an event.
func (s *Executions) Save(_ context.Context, r *execution.Record, lease execution.Lease) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.holds(r.ID, lease) {
		return stale(r.ID)
	}

	if s.records[r.ID].State != r.State {
		s.events.append(events.OfExecution(r))
	}

	s.records[r.ID] = clone(r)

	return nil
}

// Get returns a copy of the record for id.
func (s *Executions) Get(_ context.Context, id execution.ID) (*execution.Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	stored, ok := s.records[id]
	if !ok {
		return nil, fmt.Errorf("%w: %s", execution.ErrNotFound, id)
	}

	out := clone(&stored)

	return &out, nil
}

// DispatchExecutions returns copies of every record of one dispatch, oldest
// first.
func (s *Executions) DispatchExecutions(_ context.Context, dispatch execution.ID) ([]*execution.Record, error) {
	return s.matching(func(r *execution.Record) bool { return r.Dispatch == dispatch }), nil
}

// ListExecutions returns copies of the records f picks, newest first, at most
// f.Limit of them.
func (s *Executions) ListExecutions(_ context.Context, f execution.Filter) ([]*execution.Record, error) {
	out := s.matching(f.Matches)
	slices.Reverse(out)

	return out[:min(f.Limit, len(out))], nil
}

// matching returns copies of the records keep picks, oldest first.
func (s *Executions) matching(keep func(*execution.Record) bool) []*execution.Record {
	s.mu.Lock()
	defer s.mu.Unlock()

	return collect(s.records, keep, func(r *execution.Record) *execution.Record {
		out := clone(r)

		return &out
	})
}

// collect returns copies of the values in m that keep picks, oldest first.
// IDs are UUIDv7, so their order is the order the values were created in.
// Callers hold the mutex.
func collect[V any](m map[execution.ID]V, keep func(*V) bool, copyOf func(*V) *V) []*V {
	var out []*V

	for _, id := range slices.SortedFunc(maps.Keys(m), execution.ID.Compare) {
		if v := m[id]; keep(&v) {
			out = append(out, copyOf(&v))
		}
	}

	return out
}

// holds reports whether the dispatch of execution id is open and held under
// lease. Callers hold the mutex.
func (s *Executions) holds(id execution.ID, lease execution.Lease) bool {
	stored, ok := s.records[id]
	if !ok {
		return false
	}

	_, held := s.held(stored.Dispatch, lease)

	return held
}

// -------------------------------------------------------------------------
// OUTPUT
// -------------------------------------------------------------------------

// AppendLog stores chunk seq of id's output under lease, dropping every chunk
// before keepFrom and every one from seq on, so a write at 0 starts over.
func (s *Executions) AppendLog(
	_ context.Context, id execution.ID, seq int64, data []byte, keepFrom int64, lease execution.Lease,
) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.holds(id, lease) {
		return stale(id)
	}

	chunks, ok := s.logs[id]
	if !ok {
		chunks = make(map[int64][]byte)
		s.logs[id] = chunks
	}

	maps.DeleteFunc(chunks, func(k int64, _ []byte) bool { return k < keepFrom || k >= seq })
	chunks[seq] = bytes.Clone(data)

	return nil
}

// ReadLog hands each of id's stored chunks from fromSeq on to each, in order,
// with its number. An execution with none hands over nothing.
func (s *Executions) ReadLog(_ context.Context, id execution.ID, fromSeq int64, each func(seq int64, data []byte) error) error {
	// A write replaces a chunk's slice rather than changing it, so they are read outside the lock
	s.mu.Lock()
	chunks := maps.Clone(s.logs[id])
	s.mu.Unlock()

	for _, seq := range slices.Sorted(maps.Keys(chunks)) {
		if seq < fromSeq {
			continue
		}

		if err := each(seq, chunks[seq]); err != nil {
			return err
		}
	}

	return nil
}

// -------------------------------------------------------------------------
// COLLECTION
// -------------------------------------------------------------------------

// Collect deletes the output of executions that ended keep.Logs before now,
// then every dispatch done keep.Executions before now, with its executions
// and their output, and the events written keep.Events before now.
func (s *Executions) Collect(_ context.Context, now time.Time, keep execution.Retention) (execution.Collected, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var c execution.Collected

	c.Logs = deleteWhere(s.logs, func(id execution.ID, _ map[int64][]byte) bool {
		return before(s.records[id].EndedAt, now.Add(-keep.Logs))
	})

	c.Dispatches = deleteWhere(s.dispatches, func(_ execution.ID, d execution.Dispatch) bool {
		return before(d.Done, now.Add(-keep.Executions))
	})

	// Every record was created under its dispatch, so one whose dispatch is gone was just collected
	c.Executions = deleteWhere(s.records, func(id execution.ID, r execution.Record) bool {
		_, kept := s.dispatches[r.Dispatch]
		if !kept {
			delete(s.logs, id)
		}

		return !kept
	})

	c.Events = s.events.prune(now.Add(-keep.Events))

	return c, nil
}

// -------------------------------------------------------------------------
// HELPERS
// -------------------------------------------------------------------------

// deleteWhere deletes the entries of m that gone picks and returns how many
// it deleted. Callers hold the mutex.
func deleteWhere[V any](m map[execution.ID]V, gone func(execution.ID, V) bool) int {
	n := len(m)
	maps.DeleteFunc(m, gone)

	return n - len(m)
}

// before reports whether t is set and earlier than cutoff; the zero time,
// something not yet happened, never is.
func before(t, cutoff time.Time) bool {
	return !t.IsZero() && t.Before(cutoff)
}

// stale reports a write to id refused because its dispatch is no longer held
// under the caller's lease.
func stale(id execution.ID) error {
	return fmt.Errorf("%w: %s is no longer held under this lease", execution.ErrStale, id)
}

// clone copies r so neither the caller nor the store can change the other's.
// A result's own copy of the output is not kept: output is stored apart.
func clone(r *execution.Record) execution.Record {
	out := *r

	if r.Result != nil {
		result := *r.Result
		result.Logs, result.LogsTruncated = nil, false
		out.Result = &result
	}

	return out
}
