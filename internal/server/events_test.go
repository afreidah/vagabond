// -------------------------------------------------------------------------------
// Event Stream Tests
//
// Author: Alex Freidah
//
// Streaming a namespace's events over the API: in order, narrowed by topic
// and job, resumed from an index or begun at the head; kept open when idle;
// refused when the events after an index were collected; and carried on
// through a failed read.
// -------------------------------------------------------------------------------

package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/afreidah/vagabond/internal/api"
	"github.com/afreidah/vagabond/internal/events"
	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/state/memory"
)

// -------------------------------------------------------------------------
// HELPERS
// -------------------------------------------------------------------------

// helloRegisteredAndStopped registers helloJob and stops it, the stream's
// events 1 and 2.
func (h *harness) helloRegisteredAndStopped(t *testing.T) {
	t.Helper()

	if status := h.call(t, http.MethodPost, "/v1/jobs", api.RegisterRequest{Source: helloJob}, nil); status != http.StatusOK {
		t.Fatalf("register = %d", status)
	}

	if status := h.call(t, http.MethodDelete, "/v1/job/hello", nil, nil); status != http.StatusOK {
		t.Fatalf("stop = %d", status)
	}
}

// nextEvent reads the stream's next event, past any heartbeat.
func nextEvent(t *testing.T, r *bufio.Reader) api.Event {
	t.Helper()

	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			t.Fatalf("reading the stream: %v", err)
		}

		var e api.Event
		if err := json.Unmarshal(line, &e); err != nil {
			t.Fatalf("decoding %q: %v", line, err)
		}

		if e.Index != 0 {
			return e
		}
	}
}

// readEvents is a memory event log whose reads are answered by read instead.
type readEvents struct {
	*memory.EventLog

	read func(f events.Filter) (events.Page, error)
}

// Events answers the read with read.
func (r readEvents) Events(_ context.Context, f events.Filter) (events.Page, error) {
	return r.read(f)
}

// -------------------------------------------------------------------------
// STREAMING
// -------------------------------------------------------------------------

// A stream from index 0 sends every event kept, in order, one from a later
// index resumes after it, and a topic or a job narrows what is sent. An
// execution's event names its task, where it runs and its dispatch.
func TestEventStream_InOrder(t *testing.T) {
	h := newHarness(t)
	h.helloRegisteredAndStopped(t)
	exec := h.startSleepy(t)

	tests := []struct {
		query string
		want  api.Event
	}{
		{"index=0", api.Event{Index: 1, Topic: "job", Job: "hello", JobVersion: 1, Key: "hello", State: events.Registered}},
		{"index=1", api.Event{Index: 2, Topic: "job", Job: "hello", JobVersion: 1, Key: "hello", State: events.Stopped}},
		{"index=0&topic=dispatch,execution&job=sleepy", api.Event{
			Index: 3, Topic: "dispatch", Job: "sleepy", Key: exec.DispatchID, State: string(execution.DispatchRunning),
		}},
		{"index=0&topic=execution", api.Event{
			Index: 4, Topic: "execution", Job: "sleepy", Key: exec.ID, Task: exec.Task, Provider: exec.Provider,
			Node: exec.Node, DispatchID: exec.DispatchID, State: string(execution.StatePending),
		}},
	}

	for _, tt := range tests {
		status, r := h.open(t, "/v1/event/stream?"+tt.query)
		if status != http.StatusOK {
			t.Fatalf("stream?%s = %d, want 200", tt.query, status)
		}

		tt.want.Namespace = "default"

		got := nextEvent(t, r)
		if diff := cmp.Diff(tt.want, got, cmpopts.IgnoreFields(api.Event{}, "Time")); diff != "" || got.Time.IsZero() {
			t.Errorf("stream?%s first, at %v (-want +got):\n%s", tt.query, got.Time, diff)
		}
	}
}

// A stream without an index starts at the head, sending only what is written
// after it opened, and sends an empty object while it has nothing to send.
func TestEventStream_FromTheHead(t *testing.T) {
	h := newHarness(t)

	if status := h.call(t, http.MethodPost, "/v1/jobs", api.RegisterRequest{Source: helloJob}, nil); status != http.StatusOK {
		t.Fatalf("register = %d", status)
	}

	_, r := h.open(t, "/v1/event/stream")

	if line, err := r.ReadString('\n'); err != nil || line != "{}\n" {
		t.Fatalf("idle stream = %q, %v; want an empty object", line, err)
	}

	if status := h.call(t, http.MethodDelete, "/v1/job/hello", nil, nil); status != http.StatusOK {
		t.Fatalf("stop = %d", status)
	}

	if got := nextEvent(t, r); got.Index != 2 || got.State != events.Stopped {
		t.Errorf("first from the head = %+v, want the stop at index 2", got)
	}
}

// A stream sends an event as soon as it is written, without waiting for its
// next heartbeat, which here is an hour away.
func TestEventStream_WokenByAWrite(t *testing.T) {
	reg, led := fixtures(t)

	s := New(reg, led, memoryStores(), nil)
	s.heartbeat = time.Hour

	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)

	h := &harness{url: srv.URL}
	_, r := h.open(t, "/v1/event/stream")

	// With an hour between heartbeats, the first line the stream sends is the event
	line := make(chan string, 1)
	go func() {
		got, _ := r.ReadString('\n')
		line <- got
	}()

	if status := h.call(t, http.MethodPost, "/v1/jobs", api.RegisterRequest{Source: helloJob}, nil); status != http.StatusOK {
		t.Fatalf("register = %d", status)
	}

	select {
	case got := <-line:
		var e api.Event
		if err := json.Unmarshal([]byte(got), &e); err != nil || e.State != events.Registered {
			t.Errorf("first line = %q, want the register", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stream sent nothing after the register")
	}
}

// A topic that is none, and an index that is not a count, are refused with
// 400; an index whose next events were collected, or one past the head, is
// refused with 410, while one at the head still streams.
func TestEventStream_Refusals(t *testing.T) {
	h := newHarness(t)
	h.helloRegisteredAndStopped(t)

	keep := execution.Retention{Logs: time.Hour, Executions: time.Hour, Events: time.Hour}
	if _, err := h.executions.Collect(t.Context(), time.Now().Add(2*time.Hour), keep); err != nil {
		t.Fatalf("Collect() = %v", err)
	}

	tests := []struct {
		query  string
		status int
		error  string
	}{
		{"topic=job,node", http.StatusBadRequest, `unknown topic "node": valid topics are job, dispatch, execution, deployment`},
		{"index=-1", http.StatusBadRequest, ""},
		{"index=x", http.StatusBadRequest, ""},
		{"index=0", http.StatusGone, "events after index 0 are not kept; the newest is 2"},
		{"index=9", http.StatusGone, "events after index 9 are not kept; the newest is 2"},
		{"index=2", http.StatusOK, ""},
	}

	for _, tt := range tests {
		status, r := h.open(t, "/v1/event/stream?"+tt.query)
		if status != tt.status {
			t.Errorf("stream?%s = %d, want %d", tt.query, status, tt.status)
		}

		if tt.error == "" {
			continue
		}

		var refused api.Error
		if err := json.NewDecoder(r).Decode(&refused); err != nil || refused.Error != tt.error {
			t.Errorf("stream?%s refused with %q, %v; want %q", tt.query, refused.Error, err, tt.error)
		}
	}
}

// A read that fails is tried again from the same index, and a stream that
// finds the events after its index collected ends, so resuming is refused.
func TestSendEvents_RetriesThenEnds(t *testing.T) {
	reg, led := fixtures(t)
	s := New(reg, led, memoryStores(), nil)

	var afters []int64

	s.events = readEvents{EventLog: &memory.EventLog{}, read: func(f events.Filter) (events.Page, error) {
		afters = append(afters, f.After)

		switch len(afters) {
		case 1:
			return events.Page{}, errors.New("store unreachable")
		case 2:
			return events.Page{Events: []events.Event{{Index: 6, Topic: events.TopicJob}}, Head: 6, First: 1}, nil
		default:
			return events.Page{Head: 9, First: 8}, nil
		}
	}}

	// A closed channel is always ready, so every pause ends at once
	woke := make(chan struct{})
	close(woke)

	w := httptest.NewRecorder()
	s.sendEvents(t.Context(), &flushing{w: w, rc: http.NewResponseController(w)},
		events.Filter{After: 5, Limit: eventBatch}, events.Page{Head: 5, First: 1}, woke)

	var sent api.Event
	if err := json.Unmarshal(w.Body.Bytes(), &sent); err != nil || sent.Index != 6 || len(afters) != 3 || afters[1] != 5 {
		t.Errorf("sent %q after reads from %v, want event 6 once, read again from 5", w.Body.String(), afters)
	}
}
