// -------------------------------------------------------------------------------
// Event Contract
//
// Author: Alex Freidah
//
// The rules every store follows for events: each change writes one, and a
// write that changes nothing writes none; indexes run in order without gaps,
// however many writers race; a read picks by namespace, topic and job while
// its head passes what it skipped; and collection deletes from the oldest up,
// so a resume from before what is kept is known to have missed some.
// -------------------------------------------------------------------------------

package statetest

import (
	"context"
	"fmt"
	"maps"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/afreidah/vagabond/internal/deployment"
	"github.com/afreidah/vagabond/internal/events"
	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/jobs"
)

// -------------------------------------------------------------------------
// CONTRACT
// -------------------------------------------------------------------------

// EventStore is the part of a store whose writes are events, and where they
// are read back and collected.
type EventStore interface {
	Register(
		ctx context.Context, namespace, name string, source []byte, patches []jobs.Patch, spec *job.Job, now time.Time,
	) (int64, bool, error)
	Stop(ctx context.Context, namespace, name string, now time.Time) error
	Purge(ctx context.Context, namespace, name string) error
	CreateDispatch(ctx context.Context, d *execution.Dispatch) error
	FinishDispatch(ctx context.Context, d *execution.Dispatch) error
	CloseDispatch(ctx context.Context, id execution.ID, lease execution.Lease, at time.Time) error
	RequestCancel(ctx context.Context, id execution.ID, at time.Time) error
	Create(ctx context.Context, r *execution.Record, lease execution.Lease) error
	Save(ctx context.Context, r *execution.Record, lease execution.Lease) error
	CreateDeployment(ctx context.Context, r *deployment.Record) (*deployment.Record, error)
	ChangeDeployment(ctx context.Context, id execution.ID, c *deployment.Change) error
	DeleteDeployment(ctx context.Context, id execution.ID) error
	Collect(ctx context.Context, now time.Time, keep execution.Retention) (execution.Collected, error)
	Events(ctx context.Context, f events.Filter) (events.Page, error)
	Feed(ctx context.Context) <-chan events.Event
}

// EventContract runs every event rule against a fresh store from newStore.
func EventContract(t *testing.T, newStore func(t *testing.T) EventStore) {
	check(t, eventRules, newStore)
}

// eventRules are the promises EventContract checks.
var eventRules = []rule[EventStore]{
	{"each change writes one event in order, and a write that changes nothing none", eachChangeOneEvent},
	{"racing writers number their events without gaps", racingWritersNoGaps},
	{"a read picks by namespace, topic and job, and its head passes what it skipped", eventsFiltered},
	{"collection deletes from the oldest up, and a resume from before it missed some", eventsCollected},
	{"each saved event is published, and a stop request writes one until the dispatch is done", publishedOnceSaved},
}

// -------------------------------------------------------------------------
// RULES
// -------------------------------------------------------------------------

// eachChangeOneEvent: a job's register, stop and purge, a dispatch's start
// and end, an execution's creation and change of state, and a deployment's
// creation, change of state and removal each write one event, numbered from
// 1. Registering unchanged source, a save in the same state and a deployment
// change in the same state write none. A dispatch's start carries its
// metadata and its end none; an execution's events carry its task, provider,
// node and dispatch.
func eachChangeOneEvent(t *testing.T, s EventStore) {
	register(t, s, "default", "ci")
	register(t, s, "default", "ci")

	if err := s.Stop(t.Context(), "default", "ci", time.Now()); err != nil {
		t.Fatalf("Stop() = %v", err)
	}

	d := dispatched(t, s, held(), func(d *execution.Dispatch) { d.Meta = map[string]string{"repo": "vagabond"} })
	r := recorded(t, s, d, time.Time{})

	r.UpdatedAt = instant()
	save(t, s, r, d)

	r.State, r.EndedAt = execution.StateSucceeded, instant()
	save(t, s, r, d)

	d.State, d.Ended = execution.DispatchSucceeded, instant()
	if err := s.FinishDispatch(t.Context(), d); err != nil {
		t.Fatalf("FinishDispatch() = %v", err)
	}

	web := createDeployment(t, s, 1, "homelab")
	change(t, s, web.ID, &deployment.Change{From: deployment.Deploying, To: deployment.Ready, At: instant()})
	change(t, s, web.ID, &deployment.Change{From: deployment.Ready, To: deployment.Ready, Endpoint: "x", At: instant()})

	if err := s.DeleteDeployment(t.Context(), web.ID); err != nil {
		t.Fatalf("DeleteDeployment() = %v", err)
	}

	if err := s.Purge(t.Context(), "default", "ci"); err != nil {
		t.Fatalf("Purge() = %v", err)
	}

	want := []seen{
		{1, events.TopicJob, "ci", events.Registered},
		{2, events.TopicJob, "ci", events.Stopped},
		{3, events.TopicDispatch, d.ID.String(), string(execution.DispatchRunning)},
		{4, events.TopicExecution, r.ID.String(), string(execution.StateRunning)},
		{5, events.TopicExecution, r.ID.String(), string(execution.StateSucceeded)},
		{6, events.TopicDispatch, d.ID.String(), string(execution.DispatchSucceeded)},
		{7, events.TopicDeployment, web.ID.String(), string(deployment.Deploying)},
		{8, events.TopicDeployment, web.ID.String(), string(deployment.Ready)},
		{9, events.TopicDeployment, web.ID.String(), events.Removed},
		{10, events.TopicJob, "ci", events.Purged},
	}

	page := eventsIn(t, s, events.Filter{Namespace: "default"})
	if diff := cmp.Diff(want, seenIn(page)); diff != "" || page.Head != 10 || page.First != 1 {
		t.Fatalf("Events() head %d, first %d (-want +got):\n%s", page.Head, page.First, diff)
	}

	if started, ended := page.Events[2], page.Events[5]; !maps.Equal(started.Meta, d.Meta) || ended.Meta != nil {
		t.Errorf("dispatch events carry %v, then %v; want %v at the start only", started.Meta, ended.Meta, d.Meta)
	}

	e := page.Events[4]
	if e.Job != "ci" || e.Task != "test" || e.Provider != "box" || e.Node != "box-1" || e.Dispatch != d.ID.String() ||
		e.Time.IsZero() {
		t.Errorf("execution event = %+v, want its job, task, provider, node, dispatch and time", e)
	}
}

// racingWritersNoGaps: eight jobs registered at once write events 1 to 8,
// one each.
func racingWritersNoGaps(t *testing.T, s EventStore) {
	const writers = 8

	var wg sync.WaitGroup

	for i := range writers {
		wg.Go(func() { register(t, s, "default", fmt.Sprintf("job-%d", i)) })
	}

	wg.Wait()

	page := eventsIn(t, s, events.Filter{Namespace: "default"})
	jobs := make(map[string]bool)

	for i := range page.Events {
		e := &page.Events[i]
		if e.Index != int64(i+1) || jobs[e.Job] {
			t.Errorf("event %d = index %d of %s, want index %d of a job not yet seen", i, e.Index, e.Job, i+1)
		}

		jobs[e.Job] = true
	}

	if len(jobs) != writers || page.Head != writers {
		t.Errorf("Events() = %d jobs, head %d; want %d of each", len(jobs), page.Head, writers)
	}
}

// eventsFiltered: a read in one namespace sees none of another's events, a
// job or topic narrows it, a limit cuts it short at the last event read, and
// the head counts every event, picked or not.
func eventsFiltered(t *testing.T, s EventStore) {
	register(t, s, "default", "a")
	register(t, s, "default", "b")
	register(t, s, "other", "c")
	d := dispatched(t, s, held(), func(d *execution.Dispatch) { d.Job = "a" })

	tests := []struct {
		filter events.Filter
		want   []seen
		next   int64
	}{
		{
			filter: events.Filter{Namespace: "default", Job: "a"},
			want: []seen{
				{1, events.TopicJob, "a", events.Registered},
				{4, events.TopicDispatch, d.ID.String(), string(execution.DispatchRunning)},
			},
			next: 4,
		},
		{
			filter: events.Filter{Namespace: "default", Topics: []events.Topic{events.TopicDispatch}},
			want:   []seen{{4, events.TopicDispatch, d.ID.String(), string(execution.DispatchRunning)}},
			next:   4,
		},
		{
			filter: events.Filter{Namespace: "other"},
			want:   []seen{{3, events.TopicJob, "c", events.Registered}},
			next:   4,
		},
		{
			filter: events.Filter{Namespace: "default", After: 1, Limit: 1},
			want:   []seen{{2, events.TopicJob, "b", events.Registered}},
			next:   2,
		},
	}

	for _, tt := range tests {
		page := eventsIn(t, s, tt.filter)
		if diff := cmp.Diff(tt.want, seenIn(page)); diff != "" || page.Next(&tt.filter) != tt.next {
			t.Errorf("Events(%+v) next %d, want %d (-want +got):\n%s", tt.filter, page.Next(&tt.filter), tt.next, diff)
		}
	}
}

// eventsCollected: events within the retention are kept; past it, they are
// deleted from the oldest up, a resume from before the first kept missed
// some, one from the head did not, and the next event follows on.
func eventsCollected(t *testing.T, s EventStore) {
	register(t, s, "default", "a")
	register(t, s, "default", "b")

	keep := execution.Retention{Logs: forever, Executions: forever, Events: day}

	if c := collectAt(t, s, time.Now(), keep); c.Events != 0 {
		t.Errorf("Collect(now) deleted %d events, want 0", c.Events)
	}

	if c := collectAt(t, s, time.Now().Add(2*day), keep); c.Events != 2 {
		t.Errorf("Collect(two days on) deleted %d events, want 2", c.Events)
	}

	page := eventsIn(t, s, events.Filter{Namespace: "default"})
	if len(page.Events) != 0 || page.Head != 2 || page.First != 3 || !page.Missed(1) || page.Missed(2) {
		t.Errorf("Events() after collection = %+v, want none, head 2, first 3, missed only before 2", page)
	}

	register(t, s, "default", "c")

	want := []seen{{3, events.TopicJob, "c", events.Registered}}
	if diff := cmp.Diff(want, seenIn(eventsIn(t, s, events.Filter{Namespace: "default", After: 2}))); diff != "" {
		t.Errorf("Events() after the head (-want +got):\n%s", diff)
	}
}

// -------------------------------------------------------------------------
// HELPERS
// -------------------------------------------------------------------------

// seen is what a rule checks of an event.
type seen struct {
	Index int64
	Topic events.Topic
	Key   string
	State string
}

// publishedOnceSaved: each event a store saves reaches its broker's feed with
// its number by the time the write returns. A stop request on an open
// dispatch writes a stopping event, and one on a dispatch already done writes
// nothing.
func publishedOnceSaved(t *testing.T, s EventStore) {
	feed := s.Feed(t.Context())

	register(t, s, "default", "ci")
	d := dispatched(t, s, held())

	if err := s.RequestCancel(t.Context(), d.ID, instant()); err != nil {
		t.Fatalf("RequestCancel() = %v", err)
	}

	d.State, d.Ended = execution.DispatchFailed, instant()
	if err := s.FinishDispatch(t.Context(), d); err != nil {
		t.Fatalf("FinishDispatch() = %v", err)
	}

	if err := s.CloseDispatch(t.Context(), d.ID, d.Lease(), instant()); err != nil {
		t.Fatalf("CloseDispatch() = %v", err)
	}

	if err := s.RequestCancel(t.Context(), d.ID, instant()); err != nil {
		t.Fatalf("RequestCancel() once done = %v", err)
	}

	want := []seen{
		{1, events.TopicJob, "ci", events.Registered},
		{2, events.TopicDispatch, d.ID.String(), string(execution.DispatchRunning)},
		{3, events.TopicDispatch, d.ID.String(), events.Stopping},
		{4, events.TopicDispatch, d.ID.String(), string(execution.DispatchFailed)},
	}

	// Every write has returned, so everything it published is already on the feed
	var got []seen

	for drained := false; !drained; {
		select {
		case e := <-feed:
			got = append(got, seen{e.Index, e.Topic, e.Key, e.State})
		default:
			drained = true
		}
	}

	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("published (-want +got):\n%s", diff)
	}
}

// seenIn is what a rule checks of each of page's events, in order.
func seenIn(page events.Page) []seen {
	out := make([]seen, 0, len(page.Events))
	for i := range page.Events {
		e := &page.Events[i]
		out = append(out, seen{e.Index, e.Topic, e.Key, e.State})
	}

	return out
}

// register registers a fixed source as job name in namespace, failing the
// test if the store refuses.
func register(t *testing.T, s EventStore, namespace, name string) {
	t.Helper()

	_, _, err := s.Register(t.Context(), namespace, name, []byte(`job "`+name+`" {}`), nil, &job.Job{}, instant())
	if err != nil {
		t.Errorf("Register(%s) = %v", name, err)
	}
}

// save writes r under d's lease, failing the test if the store refuses.
func save(t *testing.T, s EventStore, r *execution.Record, d *execution.Dispatch) {
	t.Helper()

	if err := s.Save(t.Context(), r, d.Lease()); err != nil {
		t.Fatalf("Save() = %v", err)
	}
}

// change applies c to deployment id, failing the test if the store refuses.
func change(t *testing.T, s EventStore, id execution.ID, c *deployment.Change) {
	t.Helper()

	if err := s.ChangeDeployment(t.Context(), id, c); err != nil {
		t.Fatalf("ChangeDeployment(%s) = %v", c.To, err)
	}
}

// eventsIn reads the events f picks, failing the test if the store cannot.
func eventsIn(t *testing.T, s EventStore, f events.Filter) events.Page {
	t.Helper()

	page, err := s.Events(t.Context(), f)
	if err != nil {
		t.Fatalf("Events() = %v", err)
	}

	return page
}

// collectAt collects at now under keep, failing the test if the store cannot.
func collectAt(t *testing.T, s EventStore, now time.Time, keep execution.Retention) execution.Collected {
	t.Helper()

	c, err := s.Collect(t.Context(), now, keep)
	if err != nil {
		t.Fatalf("Collect() = %v", err)
	}

	return c
}
