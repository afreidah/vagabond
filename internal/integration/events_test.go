//go:build integration

// -------------------------------------------------------------------------------
// Events Across Servers
//
// Author: Alex Freidah
//
// Two servers on one database, each with its own registry, as separate
// processes would have. A stream opened on one sends what the other does, in
// the order the store wrote it.
// -------------------------------------------------------------------------------

package integration

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/afreidah/vagabond/internal/api"
	"github.com/afreidah/vagabond/internal/server"
)

// A stream on one server sends a job registered, run and stopped through
// another, in order: the register, the run's start and end, and the stop.
func TestEvents_StreamedAcrossServers(t *testing.T) {
	first := newHarness(t, functionProvider)
	second := &harness{t: t, registry: providers(t, functionProvider), store: first.store}

	a := first.serve(server.WithOwner("server-a"))
	b := second.serve(server.WithOwner("server-b"))

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	got := make(chan api.Event, 64)
	filter := api.EventFilter{Topics: []string{"job", "dispatch"}, Index: 0}

	stream, err := a.OpenEvents(ctx, "", filter)
	if err != nil {
		t.Fatalf("OpenEvents() = %v", err)
	}

	defer func() { _ = stream.Close() }()

	go func() {
		for {
			e, err := stream.Next()
			if err != nil {
				return
			}

			got <- *e
		}
	}()

	if _, err := b.Register(ctx, "", functionJob); err != nil {
		t.Fatalf("Register() = %v", err)
	}

	started, err := b.Dispatch(ctx, "", "hello", api.DispatchRequest{})
	if err != nil {
		t.Fatalf("Dispatch() = %v", err)
	}

	await(t, b, started.DispatchID)

	if _, err := b.StopJob(ctx, "", "hello", false); err != nil {
		t.Fatalf("StopJob() = %v", err)
	}

	want := []string{
		"job hello registered",
		"dispatch " + started.DispatchID + " running",
		"dispatch " + started.DispatchID + " succeeded",
		"job hello stopped",
	}

	var last int64

	for _, w := range want {
		select {
		case e := <-got:
			if line := fmt.Sprintf("%s %s %s", e.Topic, e.Key, e.State); line != w || e.Index <= last {
				t.Fatalf("event %d = %q, want %q after event %d", e.Index, line, w, last)
			}

			last = e.Index
		case <-time.After(runTimeout):
			t.Fatalf("no event %q on the other server", w)
		}
	}
}
