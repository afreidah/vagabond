// -------------------------------------------------------------------------------
// Execution Routes
//
// Author: Alex Freidah
//
// Reading one execution, its output stored or followed as it is stored, and
// cancelling it. A cancel stops the whole dispatch: at once when this process
// is running it, otherwise through the dispatch's lease, so only its holder
// acts on the provider.
// -------------------------------------------------------------------------------

package server

import (
	"context"
	"errors"
	"net/http"

	"github.com/afreidah/vagabond/internal/execution"
)

// -------------------------------------------------------------------------
// LISTING
// -------------------------------------------------------------------------

// listExecutions answers with a namespace's most recent executions, newest
// first, narrowed by ?job=, ?state= and ?provider=, and as many as listLimit
// allows.
func (s *Server) listExecutions(r *http.Request) (any, error) {
	ns, err := s.namespace(r, nil)
	if err != nil {
		return nil, err
	}

	query := r.URL.Query()
	f := execution.Filter{Namespace: ns, Job: query.Get("job"), Provider: query.Get("provider")}

	if raw := query.Get("state"); raw != "" {
		if f.State, err = execution.ParseState(raw); err != nil {
			return nil, badRequest(err)
		}
	}

	if f.Limit, err = listLimit(r); err != nil {
		return nil, err
	}

	runs, err := s.executions.ListExecutions(r.Context(), f)
	if err != nil {
		return nil, err
	}

	return executionsOf(runs), nil
}

// -------------------------------------------------------------------------
// STATUS
// -------------------------------------------------------------------------

// executionStatus answers with one execution's record, result fields included
// once it has one.
func (s *Server) executionStatus(r *http.Request) (any, error) {
	rec, err := s.record(r)
	if err != nil {
		return nil, err
	}

	return executionOf(rec), nil
}

// record reads the execution the {id} path value names, refused to a caller
// without the route's access to its namespace.
func (s *Server) record(r *http.Request) (*execution.Record, error) {
	return owned(s, r, s.executions.Get, func(rec *execution.Record) string { return rec.Namespace })
}

// owned reads what the {id} path value names with get, and refuses with a
// 403 a token without the route's access in the namespace it belongs to.
func owned[T any](
	s *Server,
	r *http.Request,
	get func(context.Context, execution.ID) (*T, error),
	namespace func(*T) string,
) (*T, error) {
	id, err := executionID(r)
	if err != nil {
		return nil, err
	}

	v, err := get(r.Context(), id)
	if err != nil {
		return nil, err
	}

	if err := s.permit(r, namespace(v)); err != nil {
		return nil, err
	}

	return v, nil
}

// -------------------------------------------------------------------------
// OUTPUT
// -------------------------------------------------------------------------

// executionLogs writes an execution's stored output as plain text from the
// requested byte offset on, as much as has been stored; with follow, it sends
// what is stored after until the output is complete. The Vagabond-Logs-Start
// header says where the body begins, past the offset when the output there
// was dropped past the ceiling. Not wrapped, since the body is not JSON.
func (s *Server) executionLogs(w http.ResponseWriter, r *http.Request) {
	rec, offset, err := s.logsRequest(r)
	if err != nil {
		s.fail(w, r, err)

		return
	}

	// Headers wait for the first write, so a read that fails at once can still set a status
	out := newLogsResponse(w, offset)

	err = s.sendLogs(r.Context(), rec, out, r.URL.Query().Get("follow") == "true")

	switch {
	case err == nil, errors.Is(err, errMoved):
	case !out.wrote:
		s.fail(w, r, err)
	case r.Context().Err() == nil:
		s.tel.WarnContext(r.Context(), "reading stored output ended early", "execution_id", rec.ID, "error", err)
	}
}

// logsRequest reads which execution's output a request asks for, and from
// which byte.
func (s *Server) logsRequest(r *http.Request) (*execution.Record, int64, error) {
	rec, err := s.record(r)
	if err != nil {
		return nil, 0, err
	}

	offset, err := count(r, "offset", 0)

	return rec, offset, err
}

// -------------------------------------------------------------------------
// CANCELLATION
// -------------------------------------------------------------------------

// cancelExecution stops an execution's dispatch and answers with its record as
// it stands. One already ended leaves its dispatch to carry on.
func (s *Server) cancelExecution(r *http.Request) (any, error) {
	rec, err := s.record(r)
	if err != nil {
		return nil, err
	}

	if !rec.Terminal() {
		if err := s.stopRun(r.Context(), rec.Dispatch); err != nil {
			return nil, err
		}
	}

	return executionOf(rec), nil
}
