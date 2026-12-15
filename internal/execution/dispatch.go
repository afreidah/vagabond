// -------------------------------------------------------------------------------
// Dispatch Record
//
// Author: Alex Freidah
//
// One run of a job, above its executions. A run refused before any task was
// submitted has no executions, so this is the only trace of it and of why.
// -------------------------------------------------------------------------------

package execution

import (
	"errors"
	"slices"
	"time"
)

// DispatchState is where a run of a job stands.
type DispatchState string

// The states a run of a job moves through.
const (
	DispatchRunning    DispatchState = "running"
	DispatchSucceeded  DispatchState = "succeeded"  // every task ran and passed
	DispatchFailed     DispatchState = "failed"     // a task ran and failed
	DispatchUnanswered DispatchState = "unanswered" // no answer: refused, unreachable or interrupted
)

// dispatchStates are the states a run records, in the order it reaches them.
var dispatchStates = []DispatchState{DispatchRunning, DispatchSucceeded, DispatchFailed, DispatchUnanswered}

// ErrUnknownDispatchState is the sentinel behind every unrecognized dispatch
// state name.
var ErrUnknownDispatchState = errors.New("unknown dispatch state")

// DispatchStates returns the states a run records, in the order it reaches
// them, as a copy.
func DispatchStates() []DispatchState {
	return slices.Clone(dispatchStates)
}

// ParseDispatchState converts in into a DispatchState, or reports that it is
// not one, listing those that are.
func ParseDispatchState(in string) (DispatchState, error) {
	s := DispatchState(in)
	if !slices.Contains(dispatchStates, s) {
		return "", unknownName(ErrUnknownDispatchState, in, dispatchStates)
	}

	return s, nil
}

// Dispatch is one run of a job. Error says why an unanswered run got no
// answer; Ended is zero while it runs. Tasks is how many the job declares.
// Meta is the metadata it was given, nil for none.
//
// The owner renews LeaseUntil until the dispatch is done; a lapsed lease is
// claimed by another server. Epoch counts claims. Ended is the verdict, Done
// when every execution finished through release. CancelRequested is a cancel
// for the owner to act on.
type Dispatch struct {
	ID         ID
	Namespace  string
	Job        string
	JobVersion int64
	Tasks      int
	Meta       map[string]string
	State      DispatchState
	Error      string
	Owner      string
	Epoch      int64
	LeaseUntil time.Time
	Created    time.Time
	Ended      time.Time

	CancelRequested time.Time
	Done            time.Time
}

// DispatchFilter picks the dispatches a listing returns: those in Namespace,
// narrowed by each of Job and State that is set, newest first and at most
// Limit of them.
type DispatchFilter struct {
	Namespace string
	Job       string
	State     DispatchState
	Limit     int
}

// Matches reports whether d is a dispatch the filter picks, its limit aside.
func (f *DispatchFilter) Matches(d *Dispatch) bool {
	return d.Namespace == f.Namespace &&
		(f.Job == "" || d.Job == f.Job) &&
		(f.State == "" || d.State == f.State)
}

// Lease is the process holding a dispatch and the claim it holds it under.
type Lease struct {
	Owner string
	Epoch int64
}

// Lease returns the lease d is held under: its owner and the claim it holds
// it by.
func (d *Dispatch) Lease() Lease {
	return Lease{Owner: d.Owner, Epoch: d.Epoch}
}
