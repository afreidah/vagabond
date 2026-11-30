// -------------------------------------------------------------------------------
// Listing Contract
//
// Author: Alex Freidah
//
// What an execution store promises about listing records: a namespace's newest
// first up to a limit, narrowed by job, state and provider, and a dispatch's
// oldest first; and dispatches the same way, narrowed by job and state, each
// with the metadata it was given. Also whether a job has a dispatch still
// running.
// -------------------------------------------------------------------------------

package statetest

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/afreidah/vagabond/internal/execution"
)

// -------------------------------------------------------------------------
// CONTRACT
// -------------------------------------------------------------------------

// ListContract runs every listing rule against a fresh store from newStore.
func ListContract(t *testing.T, newStore func(t *testing.T) Store) {
	check(t, listRules, newStore)
}

// listRules are the promises ListContract checks.
var listRules = []rule[Store]{
	{"a namespace lists newest first, up to the limit", newestFirst},
	{"job, state and provider each narrow the list", filtersNarrow},
	{"a dispatch lists oldest first", dispatchOldestFirst},
	{"a job has a running dispatch until its verdict", runningUntilVerdict},
	{"dispatches list newest first, narrowed by job and state", dispatchesListed},
	{"a dispatch keeps the metadata it was given", dispatchKeepsMeta},
}

// -------------------------------------------------------------------------
// RULES
// -------------------------------------------------------------------------

// newestFirst: of three records in default and one in research, default's
// listing is its own newest two, carrying their dispatch and job version.
func newestFirst(t *testing.T, s Store) {
	d := dispatched(t, s, held())

	first := recorded(t, s, d, time.Time{})
	second := recorded(t, s, d, time.Time{})
	third := recorded(t, s, d, time.Time{}, func(r *execution.Record) { r.JobVersion = 3 })

	recorded(t, s, d, time.Time{}, func(r *execution.Record) { r.Namespace = "research" })

	got := listed(t, s, execution.Filter{Namespace: "default", Limit: 2})
	if diff := cmp.Diff(ids(third, second), ids(got...)); diff != "" {
		t.Fatalf("ListExecutions(default, limit 2) (-want +got):\n%s", diff)
	}

	if got[0].Dispatch != d.ID || got[0].Job != d.Job || got[0].JobVersion != 3 {
		t.Errorf("record = %+v, want dispatch %s of %s at version 3", got[0], d.ID, d.Job)
	}

	if all := listed(t, s, execution.Filter{Namespace: "default", Limit: 10}); len(all) != 3 || all[2].ID != first.ID {
		t.Errorf("ListExecutions(default, limit 10) = %v, want all three, oldest last", ids(all...))
	}
}

// filtersNarrow: each of job, state and provider picks only its record, and
// all three together pick only the record matching every one.
func filtersNarrow(t *testing.T, s Store) {
	d := dispatched(t, s, held())

	plain := recorded(t, s, d, time.Time{})
	deploy := recorded(t, s, d, time.Time{}, func(r *execution.Record) { r.Job = "deploy" })
	done := recorded(t, s, d, time.Now().UTC().Truncate(time.Microsecond))
	cloud := recorded(t, s, d, time.Time{}, func(r *execution.Record) { r.Provider = "cloud" })

	cases := []struct {
		filter execution.Filter
		want   *execution.Record
	}{
		{execution.Filter{Job: "deploy"}, deploy},
		{execution.Filter{State: execution.StateSucceeded}, done},
		{execution.Filter{Provider: "cloud"}, cloud},
		{execution.Filter{Job: "ci", State: execution.StateRunning, Provider: "box"}, plain},
	}

	for _, c := range cases {
		c.filter.Namespace, c.filter.Limit = "default", 10

		if diff := cmp.Diff(ids(c.want), ids(listed(t, s, c.filter)...)); diff != "" {
			t.Errorf("ListExecutions(%+v) (-want +got):\n%s", c.filter, diff)
		}
	}
}

// dispatchOldestFirst: a dispatch's executions come back in the order they
// were created, and none of another dispatch's.
func dispatchOldestFirst(t *testing.T, s Store) {
	d := dispatched(t, s, held())

	first := recorded(t, s, d, time.Time{})
	second := recorded(t, s, d, time.Time{})

	recorded(t, s, dispatched(t, s, held()), time.Time{})

	got, err := s.DispatchExecutions(t.Context(), d.ID)
	if err != nil {
		t.Fatalf("DispatchExecutions() = %v", err)
	}

	if diff := cmp.Diff(ids(first, second), ids(got...)); diff != "" {
		t.Errorf("DispatchExecutions() (-want +got):\n%s", diff)
	}
}

// runningUntilVerdict: a job with a dispatch still running has one, another
// job does not, and once the verdict is recorded neither does.
func runningUntilVerdict(t *testing.T, s Store) {
	d := dispatched(t, s, held())

	running := func(job string) bool {
		t.Helper()

		got, err := s.RunningDispatch(t.Context(), d.Namespace, job)
		if err != nil {
			t.Fatalf("RunningDispatch(%s) = %v", job, err)
		}

		return got
	}

	if !running(d.Job) || running("deploy") {
		t.Fatalf("before the verdict: %s running %v, deploy running %v; want true, false",
			d.Job, running(d.Job), running("deploy"))
	}

	verdict := *d
	verdict.State, verdict.Ended = execution.DispatchFailed, time.Now().UTC().Truncate(time.Microsecond)

	if err := s.FinishDispatch(t.Context(), &verdict); err != nil {
		t.Fatalf("FinishDispatch() = %v", err)
	}

	if running(d.Job) {
		t.Errorf("RunningDispatch(%s) after the verdict = true, want false", d.Job)
	}
}

// dispatchesListed: of four dispatches in default and one in research,
// default's listing is newest first up to the limit, and each of job and
// state picks only its own.
func dispatchesListed(t *testing.T, s Store) {
	first := dispatched(t, s, held())
	deploy := dispatched(t, s, held(), func(d *execution.Dispatch) { d.Job = "deploy" })
	failed := dispatched(t, s, held(), func(d *execution.Dispatch) { d.State = execution.DispatchFailed })
	newest := dispatched(t, s, held())

	dispatched(t, s, held(), func(d *execution.Dispatch) { d.Namespace = "research" })

	cases := []struct {
		filter execution.DispatchFilter
		want   []*execution.Dispatch
	}{
		{execution.DispatchFilter{Limit: 2}, []*execution.Dispatch{newest, failed}},
		{execution.DispatchFilter{Limit: 10}, []*execution.Dispatch{newest, failed, deploy, first}},
		{execution.DispatchFilter{Job: "deploy", Limit: 10}, []*execution.Dispatch{deploy}},
		{execution.DispatchFilter{State: execution.DispatchFailed, Limit: 10}, []*execution.Dispatch{failed}},
		{execution.DispatchFilter{Job: "ci", State: execution.DispatchRunning, Limit: 10}, []*execution.Dispatch{newest, first}},
	}

	for _, c := range cases {
		c.filter.Namespace = "default"

		if diff := cmp.Diff(dispatchIDs(c.want...), dispatchIDs(dispatchesIn(t, s, c.filter)...)); diff != "" {
			t.Errorf("ListDispatches(%+v) (-want +got):\n%s", c.filter, diff)
		}
	}
}

// dispatchKeepsMeta: a dispatch reads back, listed, read alone and claimed,
// with the metadata it was given, and one given none reads back with none.
func dispatchKeepsMeta(t *testing.T, s Store) {
	want := map[string]string{"repo": "afreidah/munchbox", "labels": "self-hosted,tf-deep"}

	given := dispatched(t, s, lapsed(), func(d *execution.Dispatch) { d.Meta = want })
	none := dispatched(t, s, held())

	got, err := s.GetDispatch(t.Context(), given.ID)
	if err != nil {
		t.Fatalf("GetDispatch() = %v", err)
	}

	if diff := cmp.Diff(want, got.Meta); diff != "" {
		t.Errorf("GetDispatch() metadata (-want +got):\n%s", diff)
	}

	all := dispatchesIn(t, s, execution.DispatchFilter{Namespace: "default", Limit: 10})
	if len(all) != 2 || all[0].Meta != nil || !cmp.Equal(want, all[1].Meta) {
		t.Errorf("ListDispatches() metadata = %v, want none on the newest and the given on the other", all)
	}

	claimed, err := s.ClaimDispatches(t.Context(), claimer, time.Now(), held(), []execution.ID{none.ID})
	if err != nil || len(claimed) != 1 || !cmp.Equal(want, claimed[0].Meta) {
		t.Errorf("ClaimDispatches() = %v, %v; want the lapsed one with its metadata", claimed, err)
	}
}

// -------------------------------------------------------------------------
// HELPERS
// -------------------------------------------------------------------------

// dispatchesIn lists the dispatches f picks, failing the test on an error.
func dispatchesIn(t *testing.T, s Store, f execution.DispatchFilter) []*execution.Dispatch {
	t.Helper()

	got, err := s.ListDispatches(t.Context(), f)
	if err != nil {
		t.Fatalf("ListDispatches() = %v", err)
	}

	return got
}

// dispatchIDs is the IDs of dispatches, in order, for comparing listings.
func dispatchIDs(dispatches ...*execution.Dispatch) []string {
	out := make([]string, 0, len(dispatches))
	for _, d := range dispatches {
		out = append(out, d.ID.String())
	}

	return out
}

// listed lists what f picks, failing the test on an error.
func listed(t *testing.T, s Store, f execution.Filter) []*execution.Record {
	t.Helper()

	got, err := s.ListExecutions(t.Context(), f)
	if err != nil {
		t.Fatalf("ListExecutions() = %v", err)
	}

	return got
}

// ids is the IDs of records, in order, for comparing listings.
func ids(records ...*execution.Record) []string {
	out := make([]string, 0, len(records))
	for _, r := range records {
		out = append(out, r.ID.String())
	}

	return out
}
