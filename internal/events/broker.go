// -------------------------------------------------------------------------------
// Event Broker
//
// Author: Alex Freidah
//
// The broker tells the parts of a server that are waiting for a change when the
// change happens, so they don't have to keep asking the store. The store
// publishes each event to it right after saving the change, and events other
// servers send over the peer connection are relayed to it as well. A waiter is
// only told that something changed and then reads the store, so a missed or
// combined signal never gives it wrong data. Other servers receive this
// server's events through a feed.
// -------------------------------------------------------------------------------

package events

import (
	"context"
	"slices"
	"sync"
)

// feedBuffer is how many events a feed holds for its reader. A reader that
// falls this far behind has its feed closed.
const feedBuffer = 1024

// Broker passes events to the code waiting on them. It is safe to use from many
// goroutines, and its zero value is ready to use.
type Broker struct {
	mu      sync.Mutex
	waiters map[*waiter]struct{}
	feeds   map[chan Event]struct{}
}

// waiter is one caller of Wake. pick decides which events the caller cares
// about, and woke is the channel it is signalled on.
type waiter struct {
	pick func(*Event) bool
	woke chan struct{}
}

// Publish passes events this server has just saved to every waiter that cares
// about one of them, and to every feed.
func (b *Broker) Publish(evs ...Event) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.wake(evs)

	// A full feed means its reader is stuck, so it is closed rather than waited on
	for feed := range b.feeds {
		if !send(feed, evs) {
			b.close(feed)
		}
	}
}

// Relay passes events another server saved to every waiter that cares about
// one of them. They don't go to the feeds, which carry only this server's own
// events, so a server never sends another server's events back out.
func (b *Broker) Relay(evs ...Event) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.wake(evs)
}

// Wake returns a channel that is signalled each time an event pick accepts is
// published or relayed, until ctx ends. The channel holds one signal at most,
// so several events arriving before the caller reads it give a single signal.
func (b *Broker) Wake(ctx context.Context, pick func(*Event) bool) <-chan struct{} {
	w := &waiter{pick: pick, woke: make(chan struct{}, 1)}

	b.mu.Lock()
	if b.waiters == nil {
		b.waiters = make(map[*waiter]struct{})
	}

	b.waiters[w] = struct{}{}
	b.mu.Unlock()

	// Once the caller is done, stop signalling a channel nobody reads
	context.AfterFunc(ctx, func() {
		b.mu.Lock()
		defer b.mu.Unlock()

		delete(b.waiters, w)
	})

	return w.woke
}

// Feed returns every event this server publishes from now on. Two changes
// saved at the same moment may arrive in either order. The channel is closed
// when ctx ends, or when its reader falls feedBuffer events behind.
func (b *Broker) Feed(ctx context.Context) <-chan Event {
	feed := make(chan Event, feedBuffer)

	b.mu.Lock()
	if b.feeds == nil {
		b.feeds = make(map[chan Event]struct{})
	}

	b.feeds[feed] = struct{}{}
	b.mu.Unlock()

	context.AfterFunc(ctx, func() {
		b.mu.Lock()
		defer b.mu.Unlock()

		b.close(feed)
	})

	return feed
}

// wake signals every waiter that cares about at least one of evs. A waiter
// that already has a signal waiting keeps just that one.
func (b *Broker) wake(evs []Event) {
	for w := range b.waiters {
		if !slices.ContainsFunc(evs, func(e Event) bool { return w.pick(&e) }) {
			continue
		}

		select {
		case w.woke <- struct{}{}:
		default:
		}
	}
}

// close removes feed and closes it, unless that already happened. The caller
// holds mu.
func (b *Broker) close(feed chan Event) {
	if _, ok := b.feeds[feed]; ok {
		delete(b.feeds, feed)
		close(feed)
	}
}

// send puts evs on feed without waiting, and reports false when the feed
// filled up before they all fit.
func send(feed chan Event, evs []Event) bool {
	for i := range evs {
		select {
		case feed <- evs[i]:
		default:
			return false
		}
	}

	return true
}
