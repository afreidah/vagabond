// -------------------------------------------------------------------------------
// Event Persistence
//
// Author: Alex Freidah
//
// Each change's transaction writes its events last: it advances the one
// counter row, which waits on any other transaction that advanced it until
// that one commits, then numbers its events up to the new head. Indexes
// therefore follow commit order without gaps, on Postgres and CockroachDB
// alike, and the row is held for as little of each transaction as it can be.
// -------------------------------------------------------------------------------

package postgres

import (
	"context"
	"fmt"
	"math"

	"github.com/afreidah/vagabond/internal/events"
	db "github.com/afreidah/vagabond/internal/state/postgres/sqlc"
)

// appendEvents numbers evs after the head and writes them, in the caller's
// transaction, so they commit with the change they record or not at all.
func appendEvents(ctx context.Context, q *db.Queries, evs ...events.Event) error {
	if len(evs) == 0 {
		return nil
	}

	head, err := q.AdvanceEventHead(ctx, int64(len(evs)))
	if err != nil {
		return fmt.Errorf("advance the event head: %w", err)
	}

	for i := range evs {
		e := &evs[i]

		meta, err := metaJSON(e.Meta)
		if err != nil {
			return fmt.Errorf("encode the metadata of %s event of %s: %w", e.Topic, e.Key, err)
		}

		err = q.InsertEvent(ctx, db.InsertEventParams{
			Idx: head - int64(len(evs)-1-i), Topic: string(e.Topic), Namespace: e.Namespace, Job: e.Job,
			JobVersion: e.JobVersion, Key: e.Key, Task: e.Task, Provider: e.Provider, Node: e.Node,
			DispatchID: e.Dispatch, Meta: meta, State: e.State, Detail: storable(e.Detail),
		})
		if err != nil {
			return fmt.Errorf("write %s event of %s: %w", e.Topic, e.Key, err)
		}
	}

	return nil
}

// Events returns the events f picks after f.After, oldest first and at most
// f.Limit of them, with the head and the oldest index kept, all read from one
// snapshot.
func (s *Store) Events(ctx context.Context, f events.Filter) (events.Page, error) {
	var page events.Page

	topics := make([]string, 0, len(f.Topics))
	for _, t := range f.Topics {
		topics = append(topics, string(t))
	}

	limit := int32(math.MaxInt32)
	if f.Limit > 0 {
		limit = int32(min(f.Limit, math.MaxInt32)) //nolint:gosec // bounded above
	}

	err := s.serializable(ctx, func(q *db.Queries) error {
		bounds, err := q.EventBounds(ctx)
		if err != nil {
			return fmt.Errorf("read the event head: %w", err)
		}

		rows, err := q.ListEvents(ctx, db.ListEventsParams{
			After: f.After, Namespace: f.Namespace, Topics: topics, Job: f.Job, MaxRows: limit,
		})
		if err != nil {
			return fmt.Errorf("list events in %s: %w", f.Namespace, err)
		}

		page = events.Page{Head: bounds.Head, First: bounds.First}
		page.Events, err = mapRows(rows, eventOf)

		return err
	})

	return page, err
}

// eventOf rebuilds an event from its row.
func eventOf(row *db.ListEventsRow) (events.Event, error) {
	meta, err := metaOf(row.Meta)
	if err != nil {
		return events.Event{}, fmt.Errorf("event %d metadata: %w", row.Idx, err)
	}

	return events.Event{
		Index: row.Idx, Time: row.CreatedAt, Topic: events.Topic(row.Topic), Namespace: row.Namespace,
		Job: row.Job, JobVersion: row.JobVersion, Key: row.Key, Task: row.Task, Provider: row.Provider,
		Node: row.Node, Dispatch: row.DispatchID, Meta: meta, State: row.State, Detail: row.Detail,
	}, nil
}
