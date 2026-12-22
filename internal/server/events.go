// -------------------------------------------------------------------------------
// Event Stream
//
// Author: Alex Freidah
//
// Sends a namespace's events as they are written, one JSON object per line,
// read from the store every server shares, so any server answers and two
// servers send the same events in the same order. Each read starts after the
// last index sent, or after the head the read before reached, past events the
// filter skipped, so a client resuming from the last index it saw misses
// nothing still kept. The stream reads the store again when the broker says a
// matching event was written, here or on another server, and otherwise once
// per heartbeat in case that signal was lost.
// -------------------------------------------------------------------------------

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/afreidah/vagabond/internal/events"
)

// eventBatch is the most events one read sends, so a client far behind
// catches up in reads of bounded size. defaultHeartbeat is how long a stream
// sends nothing before an empty object keeps it open through a proxy that
// closes idle connections, and the longest it goes without reading the store.
// fromHead is where a stream asked for without an index starts: past every
// event, so its first read finds none and the next starts at the head.
const (
	eventBatch       = 1000
	defaultHeartbeat = 10 * time.Second
	fromHead         = math.MaxInt64
)

// eventStream sends the events the request's filter picks, from after
// ?index= or from the head without it, until the client goes or the server
// shuts down. An index whose next events are not kept is refused with 410.
func (s *Server) eventStream(w http.ResponseWriter, r *http.Request) {
	f, err := s.eventFilter(r)
	if err != nil {
		s.fail(w, r, err)

		return
	}

	// Listen before the first read, so an event written between the two still wakes the stream
	woke := s.events.Wake(r.Context(), f.Matches)

	// The first read is made before anything is sent, so a refusal still has its status
	page, err := s.events.Events(r.Context(), f)
	if err == nil && f.After != fromHead && page.Missed(f.After) {
		err = refuse(http.StatusGone, fmt.Errorf("events after index %d are not kept; the newest is %d", f.After, page.Head))
	}

	if err != nil {
		s.fail(w, r, err)

		return
	}

	w.Header().Set("Content-Type", "application/x-ndjson")
	w.WriteHeader(http.StatusOK)

	out := &flushing{w: w, rc: http.NewResponseController(w)}
	if err := out.rc.Flush(); err != nil {
		return
	}

	s.sendEvents(r.Context(), out, f, page, woke)
}

// sendEvents writes page, then reads and writes the next page each time woke
// is signalled or a heartbeat passes, or at once when the last page was full.
// It ends when the client goes, the server shuts down, or events not yet sent
// are no longer kept, so that resuming is refused. A failed read is tried
// again.
func (s *Server) sendEvents(ctx context.Context, out *flushing, f events.Filter, page events.Page, woke <-chan struct{}) {
	sent := time.Now()

	for {
		var err error
		if sent, err = s.writeEvents(out, &page, sent); err != nil {
			return
		}

		full := len(page.Events) == f.Limit
		f.After = page.Next(&f)

		if !full && !s.pause(ctx, woke, s.heartbeat) {
			return
		}

		next, err := s.events.Events(ctx, f)

		switch {
		case err != nil:
			page = events.Page{Head: f.After}
		case next.Missed(f.After):
			return
		default:
			page = next
		}
	}
}

// writeEvents writes page's events one line each or, when it has none and
// nothing was written since sent for a heartbeat, an empty object, and
// returns when the stream last had something written.
func (s *Server) writeEvents(out *flushing, page *events.Page, sent time.Time) (time.Time, error) {
	var lines bytes.Buffer

	enc := json.NewEncoder(&lines)
	for i := range page.Events {
		_ = enc.Encode(eventOf(&page.Events[i]))
	}

	if lines.Len() == 0 && time.Since(sent) >= s.heartbeat {
		lines.WriteString("{}\n")
	}

	if lines.Len() == 0 {
		return sent, nil
	}

	_, err := out.Write(lines.Bytes())

	return time.Now(), err
}

// eventFilter reads the namespace, ?topic=, a comma-separated list, ?job=
// and ?index= a stream sends events for. Without ?index= it starts after
// every event, which the first read turns into the head.
func (s *Server) eventFilter(r *http.Request) (events.Filter, error) {
	ns, err := s.namespace(r, nil)
	if err != nil {
		return events.Filter{}, err
	}

	query := r.URL.Query()
	f := events.Filter{Namespace: ns, Job: query.Get("job"), After: fromHead, Limit: eventBatch}

	if raw := query.Get("topic"); raw != "" {
		for name := range strings.SplitSeq(raw, ",") {
			topic, err := events.ParseTopic(name)
			if err != nil {
				return events.Filter{}, badRequest(err)
			}

			f.Topics = append(f.Topics, topic)
		}
	}

	if query.Has("index") {
		f.After, err = count(r, "index", 0)
	}

	return f, err
}
