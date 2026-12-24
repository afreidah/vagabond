// -------------------------------------------------------------------------------
// Service Routes
//
// Author: Alex Freidah
//
// The routing table, built in one place from the store: each service job by
// its hostnames, with the newest ready deployment on each provider ranked as
// admission ranks a run, so a provider turned off, unhealthy or failing the
// job's constraints takes none of its requests. A deployment keeps its
// transport and meter from one refresh to the next, and has its block settled
// once it is routed no more.
// -------------------------------------------------------------------------------

package proxy

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/afreidah/vagabond/internal/deployment"
	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/identity"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/jobs"
	"github.com/afreidah/vagabond/internal/plugin"
	"github.com/afreidah/vagabond/internal/scheduler"
)

// errNoService is a ready deployment on a provider that hosts no services.
var errNoService = errors.New("hosts no services")

// -------------------------------------------------------------------------
// REFRESH
// -------------------------------------------------------------------------

// Refresh rebuilds the routes from the store. A host two services declare
// goes to the first in the store's order. A service whose version does not
// load keeps no route, and is reported with every other failure once the
// rest are built. Blocks are settled for deployments routed no more and swept
// for the rest, so a cold deployment's are settled without a request.
func (p *Proxy) Refresh(ctx context.Context) error {
	services, err := p.cfg.Jobs.ServiceJobs(ctx)
	if err != nil {
		return fmt.Errorf("listing services: %w", err)
	}

	records, err := p.cfg.Deployments.Deployments(ctx)
	if err != nil {
		return fmt.Errorf("listing deployments: %w", err)
	}

	ready := newestReady(records)
	hosts := make(map[string]*service)
	live := make(map[execution.ID]bool)

	var errs []error

	// A provider that fails to route leaves the service its other providers
	for _, j := range services {
		svc, err := p.route(ctx, j, ready[version{j.Namespace, j.Name, 0}], live)
		if err != nil {
			errs = append(errs, err)
		}

		if svc == nil {
			continue
		}

		for _, host := range p.hostnames(j, svc.spec) {
			if hosts[host] == nil {
				hosts[host] = svc
			}
		}
	}

	p.mu.Lock()
	p.hosts = hosts
	p.mu.Unlock()

	// Requests still under way on a deployment routed no more end on the target they started on
	for id, t := range p.targets {
		if !live[id] {
			errs = append(errs, t.meter.close(ctx))
			delete(p.targets, id)

			continue
		}

		errs = append(errs, t.meter.sweep(ctx))
	}

	return errors.Join(errs...)
}

// Close settles every block held, once the proxy has stopped taking requests,
// so what they covered is charged now rather than dropped by the reaper.
func (p *Proxy) Close(ctx context.Context) error {
	var errs []error

	for id, t := range p.targets {
		errs = append(errs, t.meter.close(ctx))
		delete(p.targets, id)
	}

	return errors.Join(errs...)
}

// newestReady is the newest ready deployment of each service on each
// provider, by service, which answers for the service there: an older one
// serves until a newer one is ready on the same provider.
func newestReady(records []*deployment.Record) map[version]map[string]*deployment.Record {
	ready := make(map[version]map[string]*deployment.Record)

	for _, r := range records {
		if r.State != deployment.Ready {
			continue
		}

		key := version{r.Namespace, r.Job, 0}
		if ready[key] == nil {
			ready[key] = make(map[string]*deployment.Record)
		}

		if newest := ready[key][r.Provider]; newest == nil || r.Version > newest.Version {
			ready[key][r.Provider] = r
		}
	}

	return ready
}

// route is the service j with a target for each ready deployment, in the
// order admission ranks their providers for the version registered now. Each
// deployment with a target is marked in live, ranked or not, so one whose
// provider is out for a while keeps its meter. A deployment no target can be
// built for is left out, and its error returned beside the service.
func (p *Proxy) route(
	ctx context.Context, j *jobs.Job, ready map[string]*deployment.Record, live map[execution.ID]bool,
) (*service, error) {
	spec, err := p.spec(ctx, j.Namespace, j.Name, j.Version)
	if err != nil {
		return nil, err
	}

	svc := &service{namespace: j.Namespace, name: j.Name, spec: spec}
	targets := make(map[string]*target)

	var (
		inputs []scheduler.Input
		errs   []error
	)

	all := p.cfg.Providers.Inputs(j.Namespace, p.cfg.Ledger.Standing)

	for i := range all {
		in := &all[i]

		r := ready[in.Provider]
		if r == nil {
			continue
		}

		t, err := p.target(ctx, r, in.Capabilities.Billing)
		if err != nil {
			errs = append(errs, err)

			continue
		}

		live[r.ID] = true
		targets[in.Provider] = t
		inputs = append(inputs, *in)
	}

	req, diags := scheduler.NewRequest(&spec.Tasks[0], spec.Routing, p.cfg.Tiers)
	if diags.HasErrors() {
		return nil, diags
	}

	// A pool is ranked once for each node it could start an instance on
	for _, provider := range scheduler.PlanTask(req, inputs).Ranking.Providers() {
		if t := targets[provider]; !slices.Contains(svc.targets, t) {
			svc.targets = append(svc.targets, t)
		}
	}

	return svc, errors.Join(errs...)
}

// target is the deployment r's target, built the first time it is ready and
// kept after.
func (p *Proxy) target(ctx context.Context, r *deployment.Record, billing plugin.Billing) (*target, error) {
	if t := p.targets[r.ID]; t != nil {
		return t, nil
	}

	spec, err := p.spec(ctx, r.Namespace, r.Job, r.Version)
	if err != nil {
		return nil, err
	}

	provider, _ := p.cfg.Providers.Provider(r.Provider)

	host, ok := provider.(plugin.Service)
	if !ok {
		return nil, fmt.Errorf("provider %s: %w", r.Provider, errNoService)
	}

	d := plugin.Deployment{ID: r.ID, State: r.State, Endpoint: r.Endpoint, Detail: r.Detail}
	m := newMeter(p.cfg.Ledger, r.Namespace, r.Provider, spec, billing)

	// Each instance is rendered as a workload of its own, in the deployment's namespace and job
	render := func(ctx context.Context, id execution.ID, task *job.Task) (*job.Task, error) {
		return p.cfg.Render(ctx, identity.Workload{
			Namespace: r.Namespace, Job: r.Job, Task: task.Name, Execution: id.String(),
		}, task)
	}

	t := &target{provider: r.Provider, meter: m, proxy: p.reverseProxy(r.ID, host.Transport(d, spec, render), m, r.Provider)}
	p.targets[r.ID] = t

	return t, nil
}

// spec is a registered version of a service, loaded once.
func (p *Proxy) spec(ctx context.Context, namespace, name string, v int64) (*job.Job, error) {
	key := version{namespace, name, v}
	if spec, ok := p.specs[key]; ok {
		return spec, nil
	}

	spec, err := p.cfg.Spec(ctx, namespace, name, v)
	if err != nil {
		return nil, fmt.Errorf("loading service %s version %d in namespace %s: %w", name, v, namespace, err)
	}

	p.specs[key] = spec

	return spec, nil
}

// hostnames are where service j answers: <job>.<namespace>.<domain> with a
// domain configured, and each hostname it declares, in lower case.
func (p *Proxy) hostnames(j *jobs.Job, spec *job.Job) []string {
	var hosts []string

	if p.cfg.Domain != "" {
		hosts = append(hosts, j.Name+"."+j.Namespace+"."+p.cfg.Domain)
	}

	hosts = append(hosts, spec.Tasks[0].Service.Hostnames...)

	for i := range hosts {
		hosts[i] = strings.ToLower(strings.TrimSuffix(hosts[i], "."))
	}

	return hosts
}
