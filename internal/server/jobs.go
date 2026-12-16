// -------------------------------------------------------------------------------
// Job Routes
//
// Author: Alex Freidah
//
// Registering, listing, reading and stopping registered jobs. Registering
// validates the job in full before storing it.
// -------------------------------------------------------------------------------

package server

import (
	"context"
	"net/http"

	"github.com/afreidah/vagabond/internal/api"
	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/jobs"
)

// registerJob stores a job's source as a new version when it changed, and
// answers with the version it is at and, for a periodic job, when it next
// launches.
func (s *Server) registerJob(r *http.Request) (any, error) {
	var req api.RegisterRequest
	if err := decode(r, &req); err != nil {
		return nil, err
	}

	parsed, diags := jobs.ForRegister("job", []byte(req.Source))

	j, ns, err := s.submitted(r, parsed, diags)
	if err != nil {
		return nil, err
	}

	version, changed, err := s.jobs.Register(r.Context(), ns, j.Name, []byte(req.Source), j, s.now())
	if err != nil {
		return nil, err
	}

	s.jobsChanged()

	resp := api.RegisterResponse{Namespace: ns, Name: j.Name, Version: version, Changed: changed}

	// The next launch counts from the last launch the store kept for the job
	if j.Periodic.Active() {
		stored, err := s.jobs.Job(r.Context(), ns, j.Name)
		if err != nil {
			return nil, err
		}

		resp.NextLaunch = jobOf(stored).NextLaunch
	}

	return resp, nil
}

// listJobs answers with every job registered in the namespace, stopped ones
// included.
func (s *Server) listJobs(r *http.Request) (any, error) {
	ns, err := s.namespace(r, nil)
	if err != nil {
		return nil, err
	}

	all, err := s.jobs.Jobs(r.Context(), ns)
	if err != nil {
		return nil, err
	}

	out := make([]api.Job, 0, len(all))
	for _, j := range all {
		out = append(out, jobOf(j))
	}

	return out, nil
}

// jobStatus answers with a job, its versions newest first, its most recent
// dispatches, without their metadata, and executions, and a service's
// deployments.
func (s *Server) jobStatus(r *http.Request) (any, error) {
	ns, err := s.namespace(r, nil)
	if err != nil {
		return nil, err
	}

	name := r.PathValue("name")

	j, err := s.jobs.Job(r.Context(), ns, name)
	if err != nil {
		return nil, err
	}

	versions, err := s.jobs.Versions(r.Context(), ns, name)
	if err != nil {
		return nil, err
	}

	dispatches, err := s.executions.ListDispatches(r.Context(), execution.DispatchFilter{Namespace: ns, Job: name, Limit: defaultListed})
	if err != nil {
		return nil, err
	}

	runs, err := s.executions.ListExecutions(r.Context(), execution.Filter{Namespace: ns, Job: name, Limit: defaultListed})
	if err != nil {
		return nil, err
	}

	status := api.JobStatus{
		Job:        jobOf(j),
		Versions:   make([]api.JobVersion, 0, len(versions)),
		Dispatches: listedOf(dispatches, false),
		Executions: executionsOf(runs),
	}

	for _, v := range versions {
		status.Versions = append(status.Versions, versionOf(v))
	}

	if j.Service {
		if status.Deployments, err = s.deploymentsOf(r.Context(), ns, name); err != nil {
			return nil, err
		}
	}

	return status, nil
}

// deploymentsOf is every deployment of the service name in ns, each with the
// instances the connected nodes report running for it.
func (s *Server) deploymentsOf(ctx context.Context, ns, name string) ([]api.Deployment, error) {
	records, err := s.deployments.Deployments(ctx)
	if err != nil {
		return nil, err
	}

	instances := make(map[string]int)

	for _, conn := range s.nodeConns.All() {
		for _, h := range conn.Node.GetHeld() {
			if h.GetDeploymentId() != "" && h.GetRunning() {
				instances[h.GetDeploymentId()]++
			}
		}
	}

	out := make([]api.Deployment, 0)

	for _, r := range records {
		if r.Namespace == ns && r.Job == name {
			out = append(out, api.Deployment{
				ID: r.ID.String(), Provider: r.Provider, Version: r.Version, State: string(r.State),
				Endpoint: r.Endpoint, Detail: r.Detail, Instances: instances[r.ID.String()], Updated: r.Updated.UTC(),
			})
		}
	}

	return out, nil
}

// stopJob deregisters a job and answers with its standing. Versions are kept,
// and registering it again revives it; with ?purge=true the job and its
// versions are deleted instead, and the answer is its standing before.
func (s *Server) stopJob(r *http.Request) (any, error) {
	ns, err := s.namespace(r, nil)
	if err != nil {
		return nil, err
	}

	name := r.PathValue("name")

	j, err := s.jobs.Job(r.Context(), ns, name)
	if err != nil {
		return nil, err
	}

	if r.URL.Query().Get("purge") == "true" {
		err = s.jobs.Purge(r.Context(), ns, name)
	} else {
		j.Stopped, j.Updated = true, s.now()
		err = s.jobs.Stop(r.Context(), ns, name, j.Updated)
	}

	if err != nil {
		return nil, err
	}

	s.jobsChanged()

	return jobOf(j), nil
}
