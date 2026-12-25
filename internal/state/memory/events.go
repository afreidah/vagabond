// -------------------------------------------------------------------------------
// Memory Event Log
//
// Author: Alex Freidah
//
// The events the memory stores write, numbered from one counter, and the
// stores built to share it. A store appends while it holds its own lock, so
// events are numbered in the order the changes were made, as the Postgres
// store's counter row numbers them in commit order. Lost with the process.
// -------------------------------------------------------------------------------

package memory

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/afreidah/vagabond/internal/events"
)

// -------------------------------------------------------------------------
// STORES
// -------------------------------------------------------------------------

// Stores is every memory store, writing to one event log, as one Postgres
// store is every store.
type Stores struct {
	Jobs        *Jobs
	Executions  *Executions
	Deployments *Deployments
	Disabled    *Disabled
	Events      *EventLog
	SigningKeys *SigningKeys
}

// NewStores returns empty stores that write their events to one log.
func NewStores() *Stores {
	log := &EventLog{}

	jobs, executions, deployments := NewJobs(), NewExecutions(), NewDeployments()
	jobs.events, executions.events, deployments.events = log, log, log

	return &Stores{
		Jobs: jobs, Executions: executions, Deployments: deployments, Disabled: NewDisabled(), Events: log,
		SigningKeys: NewSigningKeys(),
	}
}

// -------------------------------------------------------------------------
// LOG
// -------------------------------------------------------------------------

// EventLog holds events oldest first, their indexes without gaps. Its broker
// is given each event as it is kept, so waiters hear of the change. A nil log
// keeps none, which is what a store built alone writes to.
type EventLog struct {
	events.Broker

	mu   sync.Mutex
	head int64
	kept []events.Event
}

// append numbers each of evs after the head, keeps it timed now, and then
// publishes it.
func (l *EventLog) append(evs ...events.Event) {
	if l == nil {
		return
	}

	l.mu.Lock()

	now := time.Now()

	for i := range evs {
		l.head++
		evs[i].Index, evs[i].Time = l.head, now
	}

	l.kept = append(l.kept, evs...)
	l.mu.Unlock()

	l.Publish(evs...)
}

// Events returns the events f picks after f.After, oldest first and at most
// f.Limit of them, with the head and the oldest index kept.
func (l *EventLog) Events(_ context.Context, f events.Filter) (events.Page, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	page := events.Page{Head: l.head, First: l.head + 1}
	if len(l.kept) > 0 {
		page.First = l.kept[0].Index
	}

	for i := range l.kept {
		if e := &l.kept[i]; e.Index > f.After && f.Matches(e) {
			page.Events = append(page.Events, *e)
		}

		if f.Limit > 0 && len(page.Events) == f.Limit {
			break
		}
	}

	return page, nil
}

// prune deletes every event up to the newest one written before cutoff, so
// the events kept stay without gaps, and returns how many it deleted.
func (l *EventLog) prune(cutoff time.Time) int {
	if l == nil {
		return 0
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	n := 0

	for i := range l.kept {
		if l.kept[i].Time.Before(cutoff) {
			n = i + 1
		}
	}

	l.kept = slices.Clone(l.kept[n:])

	return n
}
