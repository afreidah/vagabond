// -------------------------------------------------------------------------------
// Deployer
//
// Author: Alex Freidah
//
// Every server runs the same pass, every 5 seconds and at once after a register
// or stop on it, bringing each service job's deployments in line with its
// current version and the providers that may run it. Each step is a store
// change conditional on the state the server read, or a plugin call safe to
// repeat with the same ID, so servers running the pass at once neither
// duplicate a deployment nor need a lease.
// -------------------------------------------------------------------------------

package server

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/afreidah/vagabond/internal/deployment"
	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/jobs"
	"github.com/afreidah/vagabond/internal/plugin"
	"github.com/afreidah/vagabond/internal/scheduler"
)

// -------------------------------------------------------------------------
// CONSTANTS
// -------------------------------------------------------------------------

// How often the pass runs, how long a deployment may take to become ready
// before it counts as failed, and how long a failed one waits before it is
// deployed again.
const (
	deployInterval = 5 * time.Second
	deployTimeout  = 10 * time.Minute
	deployRetry    = 5 * time.Minute
)

// -------------------------------------------------------------------------
// TYPES
// -------------------------------------------------------------------------

// target is one version of a service job on one provider, which has at most
// one deployment.
type target struct {
	namespace string
	job       string
	version   int64
	provider  string
}

// targetOf is the target r deploys.
func targetOf(r *deployment.Record) target {
	return target{r.Namespace, r.Job, r.Version, r.Provider}
}

// rollout is what one deploy pass has read: the deployments by target, the
// targets the services' current versions want, and each version's job as it
// loaded, so a pass loads each once.
type rollout struct {
	have   map[target]*deployment.Record
	wanted map[target]bool
	specs  map[target]*job.Job
}

// -------------------------------------------------------------------------
// PASSES
// -------------------------------------------------------------------------

// deployPass runs one pass as an upkeep task and returns when the next is due.
// An error or a panic is logged, and the next pass runs as any other.
func (s *Server) deployPass(ctx context.Context) time.Time {
	s.tick(ctx, deployTask, s.deploy)

	return time.Now().Add(deployInterval)
}

// deploy records a deployment for each provider a service's current version
// may run on, then moves every deployment on. One that fails does not hold up
// the others.
func (s *Server) deploy(ctx context.Context) error {
	services, err := s.jobs.ServiceJobs(ctx)
	if err != nil {
		return err
	}

	records, err := s.deployments.Deployments(ctx)
	if err != nil {
		return err
	}

	p := &rollout{
		have:   make(map[target]*deployment.Record, len(records)),
		wanted: make(map[target]bool),
		specs:  make(map[target]*job.Job),
	}

	for _, r := range records {
		p.have[targetOf(r)] = r
	}

	var errs []error

	// Each provider a current version may run on gets a deployment, once
	for _, j := range services {
		created, err := s.want(ctx, p, j)
		if err != nil {
			errs = append(errs, fmt.Errorf("service %q in namespace %q: %w", j.Name, j.Namespace, err))
		}

		records = append(records, created...)
	}

	for _, r := range records {
		if err := s.step(ctx, p, r); err != nil {
			errs = append(errs, fmt.Errorf("deployment %s of %q version %d on %s: %w",
				r.ID, r.Job, r.Version, r.Provider, err))
		}
	}

	return errors.Join(errs...)
}

// want marks where j's current version is deployed to in p, the plan's
// deployable providers, and records a deployment for each such provider
// without one, returning those it recorded.
func (s *Server) want(ctx context.Context, p *rollout, j *jobs.Job) ([]*deployment.Record, error) {
	at := target{namespace: j.Namespace, job: j.Name, version: j.Version}

	spec, err := s.specOf(ctx, p, at)
	if err != nil {
		return nil, err
	}

	req, diags := scheduler.NewRequest(&spec.Tasks[0], spec.Routing, s.tiers)
	if diags.HasErrors() {
		return nil, diags
	}

	plan := scheduler.PlanTask(req, s.registry.Inputs(j.Namespace, s.ledger.Standing))

	var created []*deployment.Record

	for _, provider := range plan.Deployable() {
		at.provider = provider
		if p.wanted[at] {
			continue
		}

		p.wanted[at] = true

		if p.have[at] != nil {
			continue
		}

		r, err := s.createDeployment(ctx, at)
		if err != nil {
			return created, err
		}

		p.have[at] = r
		created = append(created, r)
	}

	return created, nil
}

// createDeployment stores a new deployment of at, or reads the one another
// server stored first.
func (s *Server) createDeployment(ctx context.Context, at target) (*deployment.Record, error) {
	id, err := execution.NewID()
	if err != nil {
		return nil, err
	}

	return s.deployments.CreateDeployment(ctx, &deployment.Record{
		ID: id, Namespace: at.namespace, Job: at.job, Version: at.version, Provider: at.provider,
		Created: s.now(),
	})
}

// -------------------------------------------------------------------------
// STEPS
// -------------------------------------------------------------------------

// step moves one deployment on. One being removed is removed, even if wanted
// again, and the next pass deploys anew. One wanted is deployed, watched or
// retried. A ready one of an older version keeps serving until the current
// version is ready on the same provider. Any other is removed. One on a
// provider no longer configured is forgotten.
func (s *Server) step(ctx context.Context, p *rollout, r *deployment.Record) error {
	svc, err := s.service(r.Provider)

	switch {
	case errors.Is(err, errNotConfigured):
		return s.forget(ctx, r)
	case err != nil:
		return err
	case r.State == deployment.Removing:
		return s.remove(ctx, svc, r)
	case p.wanted[targetOf(r)]:
		return s.advance(ctx, p, svc, r)
	case r.State == deployment.Ready && p.replacing(r):
		return nil
	default:
		return s.remove(ctx, svc, r)
	}
}

// replacing reports whether a newer version of r's service is wanted on r's
// provider and not ready there yet.
func (p *rollout) replacing(r *deployment.Record) bool {
	for at := range p.wanted {
		if at.namespace == r.Namespace && at.job == r.Job && at.provider == r.Provider && at.version > r.Version {
			next := p.have[at]

			return next == nil || next.State != deployment.Ready
		}
	}

	return false
}

// advance deploys a wanted deployment. One deploying is asked after, and
// deployed when the platform holds nothing under its ID, as after a server
// stopped between recording and deploying it. A deploy the platform refuses
// fails, and so does one not ready within deployTimeout; an error asking
// after it is only logged. One failed is deployed again after deployRetry.
func (s *Server) advance(ctx context.Context, p *rollout, svc plugin.Service, r *deployment.Record) error {
	retry := r.State == deployment.Failed
	if retry {
		if s.now().Sub(r.Updated) < deployRetry {
			return nil
		}

		if err := s.change(ctx, r, &deployment.Change{To: deployment.Deploying}); err != nil {
			return err
		}
	}

	if r.State != deployment.Deploying {
		return nil
	}

	// A retry deploys at once, since the platform still reports the failure
	var (
		d   plugin.Deployment
		err error
	)

	if !retry {
		d, err = svc.Deployment(ctx, r.ID)
	}

	if retry || errors.Is(err, deployment.ErrNotFound) {
		if d, err = s.deployTo(ctx, p, svc, r); err != nil {
			return s.change(ctx, r, &deployment.Change{To: deployment.Failed, Detail: err.Error()})
		}
	}

	switch {
	case err == nil && (d.State == deployment.Ready || d.State == deployment.Failed):
		return s.change(ctx, r, &deployment.Change{To: d.State, Endpoint: d.Endpoint, Detail: d.Detail})
	case s.now().Sub(r.Updated) > deployTimeout:
		return s.change(ctx, r, &deployment.Change{
			To: deployment.Failed, Detail: fmt.Sprintf("not ready after %s", deployTimeout),
		})
	}

	return err
}

// deployTo asks svc to deploy r's version of its service.
func (s *Server) deployTo(
	ctx context.Context, p *rollout, svc plugin.Service, r *deployment.Record,
) (plugin.Deployment, error) {
	spec, err := s.specOf(ctx, p, targetOf(r))
	if err != nil {
		return plugin.Deployment{}, err
	}

	s.tel.InfoContext(ctx, "deploying service", "deployment_id", r.ID, "namespace", r.Namespace,
		"job", r.Job, "job_version", r.Version, "provider", r.Provider)

	return svc.Deploy(ctx, r.ID, spec)
}

// remove undeploys a deployment no longer wanted and deletes its record. It is
// marked removing first, so the proxy stops sending it requests and a server
// that stops partway finishes on its next pass. One another server moved on
// first is left for the next pass to decide again.
func (s *Server) remove(ctx context.Context, svc plugin.Service, r *deployment.Record) error {
	if r.State != deployment.Removing {
		if err := s.change(ctx, r, &deployment.Change{To: deployment.Removing}); err != nil {
			return err
		}
	}

	if r.State != deployment.Removing {
		return nil
	}

	if err := svc.Undeploy(ctx, r.ID); err != nil {
		return err
	}

	s.tel.InfoContext(ctx, "removed service deployment", "deployment_id", r.ID, "namespace", r.Namespace,
		"job", r.Job, "job_version", r.Version, "provider", r.Provider)

	return s.deployments.DeleteDeployment(ctx, r.ID)
}

// forget deletes the record of a deployment on a provider the configuration
// no longer names. That provider cannot be asked to undeploy, so whatever it
// deployed is left on its platform, and the warning says so.
func (s *Server) forget(ctx context.Context, r *deployment.Record) error {
	s.tel.WarnContext(ctx, "deleting a deployment on a provider no longer configured; "+
		"anything it deployed is left on the platform", "deployment_id", r.ID, "provider", r.Provider)

	return s.deployments.DeleteDeployment(ctx, r.ID)
}

// -------------------------------------------------------------------------
// HELPERS
// -------------------------------------------------------------------------

// errNotConfigured reports a deployment on a provider the configuration no
// longer names, or on one that hosts no services and so cannot hold it.
var errNotConfigured = errors.New("provider is not configured")

// change moves r from the state it was read in, recording the change on r. A
// change another server made first is no error: the next pass reads it.
func (s *Server) change(ctx context.Context, r *deployment.Record, c *deployment.Change) error {
	c.From, c.At = r.State, s.now()

	err := s.deployments.ChangeDeployment(ctx, r.ID, c)
	if errors.Is(err, deployment.ErrStale) {
		return nil
	}

	if err != nil {
		return err
	}

	switch c.To {
	case deployment.Ready:
		s.tel.InfoContext(ctx, "service deployment ready", "deployment_id", r.ID,
			"provider", r.Provider, "endpoint", c.Endpoint)
	case deployment.Failed:
		s.tel.WarnContext(ctx, "service deployment failed", "deployment_id", r.ID,
			"provider", r.Provider, "detail", c.Detail)
	}

	r.State, r.Endpoint, r.Detail, r.Updated = c.To, c.Endpoint, c.Detail, c.At

	return nil
}

// service returns the provider named, as a host of services. A provider
// missing, or one that hosts none, is errNotConfigured.
func (s *Server) service(name string) (plugin.Service, error) {
	p, _ := s.registry.Provider(name)

	svc, ok := p.(plugin.Service)
	if !ok {
		return nil, fmt.Errorf("%w as a host of services: %s", errNotConfigured, name)
	}

	return svc, nil
}

// specOf loads the job at's version declares, once per pass.
func (s *Server) specOf(ctx context.Context, p *rollout, at target) (*job.Job, error) {
	at.provider = ""
	if spec, ok := p.specs[at]; ok {
		return spec, nil
	}

	spec, err := s.serviceSpec(ctx, at.namespace, at.job, at.version)
	if err != nil {
		return nil, err
	}

	p.specs[at] = spec

	return spec, nil
}

// jobsChanged makes the next periodic and deploy passes run at once, after a
// register or stop. A wake already waiting covers this one, so it never
// blocks.
func (s *Server) jobsChanged() {
	for _, wake := range []chan struct{}{s.wake, s.redeploy} {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
}
