// -------------------------------------------------------------------------------
// Event Broker Tests
//
// Author: Alex Freidah
//
// Checks who the broker signals and what it feeds: a waiter is signalled only
// for the events it picked, a feed carries only this server's own events, and
// both stop when their context ends. A feed that falls behind is closed.
// -------------------------------------------------------------------------------

package events

import (
	"context"
	"testing"
	"testing/synctest"
)

// -------------------------------------------------------------------------
// WAKE
// -------------------------------------------------------------------------

// A waiter is signalled for an event it picked, published here or relayed
// from another server, and not for any other event.
func TestWake_SignalsOnlyPickedEvents(t *testing.T) {
	var b Broker

	woke := b.Wake(t.Context(), func(e *Event) bool { return e.Topic == TopicJob })

	b.Publish(Event{Topic: TopicDispatch})
	expectSignals(t, woke, 0, "after a dispatch event")

	b.Publish(Event{Topic: TopicDispatch}, Event{Topic: TopicJob})
	expectSignals(t, woke, 1, "after a job event published here")

	b.Relay(Event{Topic: TopicJob})
	expectSignals(t, woke, 1, "after a job event from another server")
}

// Events published before the waiter reads its channel give it one signal.
func TestWake_MergesSignals(t *testing.T) {
	var b Broker

	woke := b.Wake(t.Context(), func(*Event) bool { return true })

	b.Publish(Event{Index: 1})
	b.Publish(Event{Index: 2})

	expectSignals(t, woke, 1, "after two events")
}

// A waiter whose context ended is no longer signalled.
func TestWake_StopsWithItsContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var b Broker

		ctx, cancel := context.WithCancel(t.Context())
		woke := b.Wake(ctx, func(*Event) bool { return true })

		cancel()
		synctest.Wait()

		b.Publish(Event{Index: 1})
		expectSignals(t, woke, 0, "after its context ended")
	})
}

// -------------------------------------------------------------------------
// FEED
// -------------------------------------------------------------------------

// A feed carries the events published here, and not those relayed from
// another server, which that server already sent everyone.
func TestFeed_CarriesOnlyThisServersEvents(t *testing.T) {
	var b Broker

	feed := b.Feed(t.Context())

	b.Relay(Event{Index: 1})
	b.Publish(Event{Index: 2})

	select {
	case e := <-feed:
		if e.Index != 2 {
			t.Errorf("feed gave event %d, want 2", e.Index)
		}
	default:
		t.Fatal("feed gave nothing, want event 2")
	}

	if len(feed) != 0 {
		t.Errorf("feed holds %d more events, want none", len(feed))
	}
}

// A feed whose reader falls feedBuffer events behind is closed once it has
// given what it holds, and a later publish doesn't block on it.
func TestFeed_ClosedWhenBehind(t *testing.T) {
	var b Broker

	feed := b.Feed(t.Context())

	for i := range feedBuffer + 2 {
		b.Publish(Event{Index: int64(i + 1)})
	}

	held := 0
	for range feed {
		held++
	}

	if held != feedBuffer {
		t.Errorf("feed gave %d events before closing, want %d", held, feedBuffer)
	}
}

// A feed is closed when its context ends.
func TestFeed_ClosedWithItsContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var b Broker

		ctx, cancel := context.WithCancel(t.Context())
		feed := b.Feed(ctx)

		cancel()
		synctest.Wait()

		if _, open := <-feed; open {
			t.Error("feed still open after its context ended")
		}
	})
}

// -------------------------------------------------------------------------
// HELPERS
// -------------------------------------------------------------------------

// expectSignals fails the test unless woke holds want signals, zero or one,
// after what happened.
func expectSignals(t *testing.T, woke <-chan struct{}, want int, after string) {
	t.Helper()

	got := 0

	select {
	case <-woke:
		got = 1
	default:
	}

	if got != want {
		t.Errorf("%d signals %s, want %d", got, after, want)
	}
}
