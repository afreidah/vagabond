// -------------------------------------------------------------------------------
// HTTP Plumbing
//
// Author: Alex Freidah
//
// Every handler returns a value and an error; wrap encodes the one or maps the
// other to a status and an api.Error body. The mapping from sentinel to status
// lives here once.
// -------------------------------------------------------------------------------

package server

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/hashicorp/hcl/v2"

	"github.com/afreidah/vagabond/internal/api"
	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/jobs"
	"github.com/afreidah/vagabond/internal/panics"
	"github.com/afreidah/vagabond/internal/state"
)

// -------------------------------------------------------------------------
// CONSTANTS
// -------------------------------------------------------------------------

// maxBody bounds a request body. A job file is a few kilobytes, and a payload
// at job.MaxPayload is a third larger again once base64 in JSON.
const maxBody = 1 << 20

// retryAfter is the Retry-After, in seconds, on a 503 the server refused
// without acting, which tells a client the request is safe to send again.
const retryAfter = "5"

// -------------------------------------------------------------------------
// TYPES
// -------------------------------------------------------------------------

// handler is a route that returns what to encode, or an error that wrap maps
// to a status.
type handler func(r *http.Request) (any, error)

// statusError is an error that carries the status and body to answer with.
type statusError struct {
	status int
	body   api.Error
}

// Error returns the message the body carries.
func (e *statusError) Error() string {
	return e.body.Error
}

// -------------------------------------------------------------------------
// ERRORS
// -------------------------------------------------------------------------

// badRequest is a 400 carrying err's message.
func badRequest(err error) error {
	return refuse(http.StatusBadRequest, err)
}

// refuse is an error that wrap answers with status and err's message, for a
// request the server understood but will not act on.
func refuse(status int, err error) error {
	return &statusError{status: status, body: api.Error{Error: err.Error()}}
}

// invalidJob is a 400 carrying a job file's diagnostics, each against its
// line.
func invalidJob(diags hcl.Diagnostics) error {
	body := api.Error{Error: "the job is not valid"}

	for _, d := range diags {
		out := api.Diagnostic{Summary: d.Summary, Detail: d.Detail, Severity: "error"}

		if d.Severity == hcl.DiagWarning {
			out.Severity = "warning"
		}

		if d.Subject != nil {
			out.Range = d.Subject.String()
		}

		body.Diagnostics = append(body.Diagnostics, out)
	}

	return &statusError{status: http.StatusBadRequest, body: body}
}

// fail answers err with its status and body, keeping its message on the call
// for the audit log. Anything unrecognised is a 500 and is logged, since it is
// the server's fault rather than the request's. A refused 503 carries
// Retry-After; one from a store outage does not, since the request may have
// half run.
func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	if c := callOf(r); c != nil {
		c.err = err.Error()
	}

	if known, ok := errors.AsType[*statusError](err); ok {
		if known.status == http.StatusServiceUnavailable {
			w.Header().Set("Retry-After", retryAfter)
		}

		write(w, known.status, known.body)

		return
	}

	status := http.StatusInternalServerError

	switch {
	case errors.Is(err, jobs.ErrNotFound), errors.Is(err, execution.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, jobs.ErrStopped), errors.Is(err, execution.ErrStale):
		status = http.StatusConflict
	case errors.Is(err, state.ErrUnavailable):
		status = http.StatusServiceUnavailable
		s.tel.WarnContext(r.Context(), "store unreachable", "method", r.Method, "path", r.URL.Path, "error", err)
	default:
		s.tel.ErrorContext(r.Context(), "request failed", "method", r.Method, "path", r.URL.Path, "error", err)
	}

	write(w, status, api.Error{Error: err.Error()})
}

// -------------------------------------------------------------------------
// ENCODING
// -------------------------------------------------------------------------

// wrap turns a handler into an http.HandlerFunc: a bounded body in, JSON out,
// 200 on success, with the answer kept on the call for the audit log.
func (s *Server) wrap(h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)

		out, err := h(r)
		if err != nil {
			s.fail(w, r, err)

			return
		}

		if c := callOf(r); c != nil {
			c.answer = out
		}

		write(w, http.StatusOK, out)
	}
}

// write encodes v as JSON with status. A failed encode has nowhere left to be
// reported, the status having been sent.
func write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)

	_ = json.NewEncoder(w).Encode(v)
}

// decode reads a JSON request body into v, or answers 400.
func decode(r *http.Request, v any) error {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		return badRequest(fmt.Errorf("reading the request body: %w", err))
	}

	return nil
}

// -------------------------------------------------------------------------
// REQUEST LOGGING
// -------------------------------------------------------------------------

// statusRecorder remembers the status a handler wrote, for the request log.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

// WriteHeader records status before passing it on.
func (r *statusRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

// Unwrap exposes the writer underneath, so a ResponseController can flush a
// live output stream through the request log.
func (r *statusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

// recoverRequests answers a handler's panic with a 500 in the API's error
// body, never the panic value. A response already under way cannot change its
// status, so its connection is cut instead.
func (s *Server) recoverRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := &startedWriter{ResponseWriter: w}

		defer panics.Catch(r.Context(), s.tel, r.Method+" "+r.URL.Path, func(error) {
			if started.started {
				panic(http.ErrAbortHandler)
			}

			write(w, http.StatusInternalServerError, api.Error{Error: "internal error"})
		})

		next.ServeHTTP(started, r)
	})
}

// startedWriter records whether a response has begun, which decides whether
// a panic can still be answered with a status.
type startedWriter struct {
	http.ResponseWriter
	started bool
}

// WriteHeader marks the response begun before passing status on.
func (w *startedWriter) WriteHeader(status int) {
	w.started = true
	w.ResponseWriter.WriteHeader(status)
}

// Write marks the response begun before passing p on.
func (w *startedWriter) Write(p []byte) (int, error) {
	w.started = true

	return w.ResponseWriter.Write(p)
}

// Unwrap exposes the writer underneath, so a ResponseController can flush a
// live output stream through it.
func (w *startedWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// observeRequests serves every request under a server span named for its
// route, counts it by route and status with how long it took, and logs it at
// debug level. The health check is not traced, since whatever watches the
// server asks it every few seconds.
func (s *Server) observeRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}

		var end func(route string, status int)
		if r.URL.Path != healthPath {
			r, end = s.tel.StartRequest(r)
		}

		next.ServeHTTP(rec, r)

		// The route table names the pattern on the request it routed
		route, took := cmp.Or(r.Pattern, "unmatched"), time.Since(started)
		if end != nil {
			end(route, rec.status)
		}

		s.tel.Metrics.HTTP.Requests.WithLabelValues(route, strconv.Itoa(rec.status)).Inc()
		s.tel.Metrics.HTTP.Duration.WithLabelValues(route).Observe(took.Seconds())
		s.tel.DebugContext(r.Context(), "request",
			"method", r.Method, "path", r.URL.Path, "status", rec.status, "duration", took)
	})
}

// -------------------------------------------------------------------------
// REQUEST VALUES
// -------------------------------------------------------------------------

// namespace resolves the namespace for j from ?namespace=, and refuses with a
// 403 a token without the route's access there. A nil j is a request naming a
// registered job, which lives where it was registered; any other is a job its
// body carried, whose name the call keeps for the audit log.
func (s *Server) namespace(r *http.Request, j *job.Job) (string, error) {
	if j == nil {
		j = &job.Job{}
	} else if c := callOf(r); c != nil {
		c.job = j.Name
	}

	ns, err := jobs.Namespace(r.URL.Query().Get("namespace"), j, s.registry.HasNamespace)
	if err != nil {
		return "", badRequest(err)
	}

	if err := s.permit(r, ns); err != nil {
		return "", err
	}

	return ns, nil
}

// How many records a listing answers with: defaultListed without ?limit=, and
// never more than maxListed. A job's status carries defaultListed of each.
const (
	defaultListed = 20
	maxListed     = 1000
)

// listLimit is how many records the listing r asks for answers with: ?limit=,
// defaultListed when it is absent, and never more than maxListed.
func listLimit(r *http.Request) (int, error) {
	limit, err := count(r, "limit", defaultListed)

	return int(min(limit, maxListed)), err
}

// count parses ?name= as a whole number of at least zero, answering 400 for
// anything else, and def when it is absent.
func count(r *http.Request, name string, def int64) (int64, error) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return def, nil
	}

	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 {
		return 0, badRequest(fmt.Errorf("%s %q is not a whole number of at least zero", name, raw))
	}

	return n, nil
}

// duration parses ?name= as a duration of at least zero, such as 90m, answering
// 400 for anything else, and def when it is absent.
func duration(r *http.Request, name string, def time.Duration) (time.Duration, error) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return def, nil
	}

	d, err := job.Duration(raw).Std()
	if err != nil {
		return 0, badRequest(fmt.Errorf("%s: %w", name, err))
	}

	return d, nil
}

// executionID parses the {id} path value, answering 400 for one that is not an
// execution ID.
func executionID(r *http.Request) (execution.ID, error) {
	id, err := execution.ParseID(r.PathValue("id"))
	if err != nil {
		return execution.ID{}, badRequest(err)
	}

	return id, nil
}
