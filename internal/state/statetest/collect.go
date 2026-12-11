// -------------------------------------------------------------------------------
// Collection Contract
//
// Author: Alex Freidah
//
// What an execution store promises about collection: output goes once its
// execution ended longer ago than the output retention, while its record
// stays, and a dispatch done longer ago than the record retention goes with
// its executions and their output. Nothing running or not yet done goes, and
// a second pass finds nothing.
// -------------------------------------------------------------------------------

package statetest

import (
	"errors"
	"testing"
	"time"

	"github.com/afreidah/vagabond/internal/execution"
)

// -------------------------------------------------------------------------
// CONTRACT
// -------------------------------------------------------------------------

// CollectContract runs every collection rule against a fresh store from
// newStore.
func CollectContract(t *testing.T, newStore func(t *testing.T) Store) {
	check(t, collectRules, newStore)
}

// collectRules are the promises CollectContract checks.
var collectRules = []rule[Store]{
	{"output goes after its retention", collectsOutput},
	{"done dispatches go after theirs, with their executions", collectsDispatches},
}

// day is the retention the rules collect past, and forever one nothing in a
// rule is old enough for.
const (
	day     = 24 * time.Hour
	forever = 100 * 365 * day
)

// -------------------------------------------------------------------------
// RULES
// -------------------------------------------------------------------------

// collectsOutput: the output of an execution that ended over a day ago goes
// and its record stays; recent and running executions keep theirs.
func collectsOutput(t *testing.T, s Store) {
	now := time.Now().UTC().Truncate(time.Second)
	keep := execution.Retention{Logs: day, Executions: forever}

	old := logged(t, s, now.Add(-2*day))
	recent := logged(t, s, now.Add(-time.Minute))
	running := logged(t, s, time.Time{})

	for _, o := range []output{old, recent, running} {
		appendAll(t, s, o, 0, "output")
	}

	collect(t, s, now, keep, execution.Collected{Logs: 1})

	if got := read(t, s, old, 0); got != "" {
		t.Errorf("read %q of the collected output, want nothing", got)
	}

	get(t, s, old.id)

	for _, o := range []output{recent, running} {
		if got := read(t, s, o, 0); got != "output" {
			t.Errorf("read %q of %s, want its output kept", got, o.id)
		}
	}

	collect(t, s, now, keep, execution.Collected{})
}

// collectsDispatches: a dispatch done over a day ago goes with both its
// executions and their output; one done a minute ago stays, as does one whose
// executions ended long ago but which is not done.
func collectsDispatches(t *testing.T, s Store) {
	now := time.Now().UTC().Truncate(time.Second)
	keep := execution.Retention{Logs: forever, Executions: day}

	old := dispatched(t, s, held())
	first, second := recorded(t, s, old, now.Add(-3*day)), recorded(t, s, old, now.Add(-3*day))
	appendAll(t, s, output{id: first.ID, lease: old.Lease()}, 0, "output")
	closeUnder(t, s, old, now.Add(-2*day))

	recent := dispatched(t, s, held())
	kept := recorded(t, s, recent, now.Add(-time.Hour))
	closeUnder(t, s, recent, now.Add(-time.Minute))

	open := dispatched(t, s, held())
	recorded(t, s, open, now.Add(-3*day))

	collect(t, s, now, keep, execution.Collected{Dispatches: 1, Executions: 2})

	if _, err := s.GetDispatch(t.Context(), old.ID); !errors.Is(err, execution.ErrNotFound) {
		t.Errorf("GetDispatch() of the collected dispatch = %v, want ErrNotFound", err)
	}

	for _, r := range []*execution.Record{first, second} {
		if _, err := s.Get(t.Context(), r.ID); !errors.Is(err, execution.ErrNotFound) {
			t.Errorf("Get(%s) of a collected execution = %v, want ErrNotFound", r.ID, err)
		}
	}

	if got := read(t, s, output{id: first.ID}, 0); got != "" {
		t.Errorf("read %q of a collected execution, want nothing", got)
	}

	getDispatch(t, s, recent.ID)
	getDispatch(t, s, open.ID)
	get(t, s, kept.ID)

	collect(t, s, now, keep, execution.Collected{})
}

// -------------------------------------------------------------------------
// HELPERS
// -------------------------------------------------------------------------

// collect runs one collection at now under keep, failing the test unless it
// deleted what want counts.
func collect(t *testing.T, s Store, now time.Time, keep execution.Retention, want execution.Collected) {
	t.Helper()

	got, err := s.Collect(t.Context(), now, keep)
	if err != nil || got != want {
		t.Fatalf("Collect() = %+v, %v; want %+v", got, err, want)
	}
}
