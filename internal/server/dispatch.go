// -------------------------------------------------------------------------------
// Dispatch Routes
//
// Author: Alex Freidah
//
// Starting runs and reading them back. A run starts in its own goroutine and
// the request returns its dispatch ID; its executions are read from
// /v1/dispatch/{id} as they appear.
// -------------------------------------------------------------------------------

package server

import (
	"context"
	"fmt"
	"net/http"

	"go.opentelemetry.io/otel/attribute"

	"github.com/afreidah/vagabond/internal/api"
	"github.com/afreidah/vagabond/internal/dispatch"
	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/jobs"
	"github.com/afreidah/vagabond/internal/panics"
	"github.com/afreidah/vagabond/internal/telemetry"
)

// -------------------------------------------------------------------------
// ROUTES
// -------------------------------------------------------------------------

// dispatchJob starts a run of a registered job's current version, with its
// metadata checked against what the job declares.
func (s *Server) dispatchJob(_ http.ResponseWriter, r *http.Request) (any, error) {
	var req api.DispatchRequest
	if err := decode(r, &req); err != nil {
		return nil, err
	}

	j, origin, err := s.registered(r, r.PathValue("name"), req.Meta)
	if err != nil {
		return nil, err
	}

	return s.launch(r.Context(), origin, j)
}

// runJob starts a run of a job file without registering it, the API's
// equivalent of job run. A periodic job is refused: only its schedule
// launches it, once it is registered.
func (s *Server) runJob(_ http.ResponseWriter, r *http.Request) (any, error) {
	var req api.RunRequest
	if err := decode(r, &req); err != nil {
		return nil, err
	}

	j, origin, err := s.fromSource(r, req.Source, req.Meta)
	if err != nil {
		return nil, err
	}

	if j.Periodic != nil {
		return nil, badRequest(fmt.Errorf("job %q is periodic; register it with vagabond job register", j.Name))
	}

	return s.launch(r.Context(), origin, j)
}

// dispatchStatus answers with a run's record, including why it got no answer,
// and every execution it has created so far, oldest first.
func (s *Server) dispatchStatus(_ http.ResponseWriter, r *http.Request) (any, error) {
	rec, err := s.dispatchRecord(r)
	if err != nil {
		return nil, err
	}

	runs, err := s.executions.DispatchExecutions(r.Context(), rec.ID)
	if err != nil {
		return nil, err
	}

	return dispatchOf(rec, runs), nil
}

// listDispatches answers with a namespace's most recent dispatches, newest
// first, narrowed by ?job= and ?state=, as many as listLimit allows, without
// their executions, and with their metadata only for ?meta=true.
func (s *Server) listDispatches(_ http.ResponseWriter, r *http.Request) (any, error) {
	ns, err := s.namespace(r, nil)
	if err != nil {
		return nil, err
	}

	query := r.URL.Query()
	f := execution.DispatchFilter{Namespace: ns, Job: query.Get("job")}

	if raw := query.Get("state"); raw != "" {
		if f.State, err = execution.ParseDispatchState(raw); err != nil {
			return nil, badRequest(err)
		}
	}

	if f.Limit, err = listLimit(r); err != nil {
		return nil, err
	}

	dispatches, err := s.executions.ListDispatches(r.Context(), f)
	if err != nil {
		return nil, err
	}

	return listedOf(dispatches, query.Get("meta") == "true"), nil
}

// cancelDispatch stops a run wherever it stands, waiting out a retry's
// backoff included, and answers with it as it stands once asked.
func (s *Server) cancelDispatch(w http.ResponseWriter, r *http.Request) (any, error) {
	rec, err := s.dispatchRecord(r)
	if err != nil {
		return nil, err
	}

	if err := s.stopRun(r.Context(), rec.ID); err != nil {
		return nil, err
	}

	return s.dispatchStatus(w, r)
}

// dispatchRecord reads the dispatch the request names, refused to a caller
// without the route's access to its namespace.
func (s *Server) dispatchRecord(r *http.Request) (*execution.Dispatch, error) {
	id, err := executionID(r)
	if err != nil {
		return nil, err
	}

	rec, err := s.executions.GetDispatch(r.Context(), id)
	if err != nil {
		return nil, err
	}

	if err := s.permit(r, rec.Namespace); err != nil {
		return nil, err
	}

	return rec, nil
}

// -------------------------------------------------------------------------
// RUNNING
// -------------------------------------------------------------------------

// registered loads the current version of job name, in the namespace the
// request names, with meta. Its origin carries the namespace and version.
func (s *Server) registered(r *http.Request, name string, meta map[string]string) (*job.Job, dispatch.Origin, error) {
	ns, err := s.namespace(r, nil)
	if err != nil {
		return nil, dispatch.Origin{}, err
	}

	version, err := jobs.Current(r.Context(), s.jobs, ns, name)
	if err != nil {
		return nil, dispatch.Origin{}, err
	}

	j, err := loadVersion(version, meta)
	if err != nil {
		return nil, dispatch.Origin{}, err
	}

	return j, dispatch.Origin{Namespace: ns, JobVersion: version.Version}, nil
}

// fromSource loads a job file sent with the request, with meta, and resolves
// the namespace it runs in: its own, else the one the request names.
func (s *Server) fromSource(r *http.Request, source string, meta map[string]string) (*job.Job, dispatch.Origin, error) {
	parsed, diags := jobs.Load("job", []byte(source), meta)
	if diags.HasErrors() {
		return nil, dispatch.Origin{}, invalidJob(diags)
	}

	j := &parsed.Spec.Jobs[0]

	ns, err := s.namespace(r, j)
	if err != nil {
		return nil, dispatch.Origin{}, err
	}

	return j, dispatch.Origin{Namespace: ns}, nil
}

// loadVersion loads a registered version of a job with meta, refusing
// metadata the job does not declare. A refusal and a version that no longer
// loads are both the caller's to fix.
func loadVersion(v *jobs.Version, meta map[string]string) (*job.Job, error) {
	parsed, diags, err := jobs.ForDispatch(fmt.Sprintf("%s (version %d)", v.Name, v.Version), v.Source, meta)
	if err != nil {
		return nil, badRequest(err)
	}

	if diags.HasErrors() {
		return nil, invalidJob(diags)
	}

	return &parsed.Spec.Jobs[0], nil
}

// launch records a run of j and starts it in the background. The record exists
// before this returns, and the run's own context outlives the request.
func (s *Server) launch(ctx context.Context, origin dispatch.Origin, j *job.Job) (api.DispatchResponse, error) {
	origin, err := s.dispatcher.Begin(ctx, origin, j)
	if err != nil {
		return api.DispatchResponse{}, err
	}

	s.background(ctx, "dispatch", origin, func(ctx context.Context) error {
		s.tel.InfoContext(ctx, "dispatch started")

		outcome, err := s.dispatcher.Run(ctx, origin, j)
		s.dispatcher.Finish(ctx, origin, outcome, err)
		s.logFinished(ctx, outcome, err)

		return err
	})

	return api.DispatchResponse{
		Namespace:  origin.Namespace,
		Job:        j.Name,
		JobVersion: origin.JobVersion,
		DispatchID: origin.Dispatch.String(),
	}, nil
}

// background runs fn for the dispatch o names, in the background, on a
// context detached from ctx so the run outlives the request or pass that
// started it. Every line logged with that context names the dispatch, the
// dispatcher's own included, and fn runs under a span named span that starts
// the dispatch's own trace, linked to ctx's. However fn ends, panicking
// included, the dispatch is cancelled and forgotten and the span ends with
// fn's error.
func (s *Server) background(ctx context.Context, span string, o dispatch.Origin, fn func(ctx context.Context) error) {
	ctx = telemetry.With(context.WithoutCancel(ctx),
		"dispatch_id", o.Dispatch, "namespace", o.Namespace, "job", o.Job, "job_version", o.JobVersion)

	ctx, end := s.tel.Start(ctx, telemetry.Op{Name: span, Root: true, Attrs: []attribute.KeyValue{
		telemetry.AttrDispatchID.String(o.Dispatch.String()), telemetry.AttrNamespace.String(o.Namespace),
		telemetry.AttrJob.String(o.Job),
	}})

	ctx, cancel := context.WithCancel(ctx)
	s.track(o.Dispatch, cancel)

	go func() {
		var err error

		defer func() {
			cancel()
			s.untrack(o.Dispatch)
			end(err)
		}()
		defer panics.Catch(ctx, s.tel, span, func(p error) { err = p })

		err = fn(ctx)
	}()
}

// logFinished records how a dispatch ended: how many tasks ran, whether they
// all succeeded, and the error when the run never got an answer.
func (s *Server) logFinished(ctx context.Context, outcome *dispatch.JobOutcome, err error) {
	var ran int

	succeeded := false
	if outcome != nil {
		ran = len(outcome.Tasks)
		succeeded = outcome.Succeeded()
	}

	if err != nil {
		s.tel.WarnContext(ctx, "dispatch finished without an answer", "tasks", ran, "error", err)

		return
	}

	s.tel.InfoContext(ctx, "dispatch finished", "tasks", ran, "succeeded", succeeded)
}

// track records the cancel function of a dispatch starting in this process,
// so cancelling one of its executions can stop it, and counts it running.
func (s *Server) track(id execution.ID, cancel context.CancelFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.running[id] = cancel
	s.tel.Metrics.Dispatch.Running.Inc()
}

// untrack forgets a dispatch once its run has returned, whatever the
// outcome.
func (s *Server) untrack(id execution.ID) {
	s.mu.Lock()
	defer s.mu.Unlock()

	delete(s.running, id)
	s.tel.Metrics.Dispatch.Running.Dec()
}

// runningIDs returns every dispatch running in this process.
func (s *Server) runningIDs() []execution.ID {
	s.mu.Lock()
	defer s.mu.Unlock()

	ids := make([]execution.ID, 0, len(s.running))
	for id := range s.running {
		ids = append(ids, id)
	}

	return ids
}

// stopRun cancels dispatch id: at once when it runs in this process, any other
// through its lease, which its holder renews within LeaseRenew. One already
// done is left as it is.
func (s *Server) stopRun(ctx context.Context, id execution.ID) error {
	s.mu.Lock()
	cancel, ok := s.running[id]
	s.mu.Unlock()

	if ok {
		cancel()

		return nil
	}

	if err := s.executions.RequestCancel(ctx, id, s.now()); err != nil {
		return fmt.Errorf("requesting the cancel of %s: %w", id, err)
	}

	return nil
}
