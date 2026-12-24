// -------------------------------------------------------------------------------
// Pool Services
//
// Author: Alex Freidah
//
// A service on the pool's nodes is its instances: workloads started when a
// request finds none with room, and stopped by their agents once idle. The
// pool keeps nothing for a deployment, so deploying only checks the task
// translates, and undeploying leaves the instances to the server, which has
// them stopped once the deployment's record is gone. A request reaches an
// instance through a tunnel on its node's session, and the nodes' reports say
// which instances run, so any server the nodes report to can route to them.
// -------------------------------------------------------------------------------

package pool

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"sync"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/afreidah/vagabond/internal/agentrpc"
	"github.com/afreidah/vagabond/internal/deployment"
	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/plugin"
)

// -------------------------------------------------------------------------
// CONSTANTS
// -------------------------------------------------------------------------

// How long an instance may take from submission to passing its check, and how
// often it is checked meanwhile.
const (
	startTimeout = 2 * time.Minute
	checkEvery   = 250 * time.Millisecond
)

// Compile-time proof the contract is met.
var _ plugin.Service = (*Provider)(nil)

// -------------------------------------------------------------------------
// DEPLOYMENTS
// -------------------------------------------------------------------------

// Deploy checks that the service's task translates to a workload. Nothing is
// started until a request comes, so the deployment is ready at once.
func (p *Provider) Deploy(_ context.Context, id execution.ID, service *job.Job) (plugin.Deployment, error) {
	if _, err := workloadOf(&service.Tasks[0]); err != nil {
		return plugin.Deployment{}, err
	}

	return plugin.Deployment{ID: id, State: deployment.Ready}, nil
}

// Deployment finds nothing, since the pool keeps nothing for a deployment;
// the deployer then deploys it, which checks its task.
func (p *Provider) Deployment(context.Context, execution.ID) (plugin.Deployment, error) {
	return plugin.Deployment{}, deployment.ErrNotFound
}

// Undeploy removes nothing: once the deployment's record is gone, the server
// answers its nodes' reports by having its instances stopped.
func (p *Provider) Undeploy(context.Context, execution.ID) error {
	return nil
}

// Transport carries the deployment's requests to its instances, starting them
// as requests need, each on the task render gives it.
func (p *Provider) Transport(d plugin.Deployment, service *job.Job, render plugin.Render) http.RoundTripper {
	return &router{
		p: p, deployment: d.ID.String(), service: service, render: render,
		inflight: make(map[execution.ID]int),
		clients:  make(map[execution.ID]*http.Transport),
		started:  make(map[execution.ID]string),
	}
}

// -------------------------------------------------------------------------
// ROUTING
// -------------------------------------------------------------------------

// router carries one deployment's requests, rendering each instance's task
// with render. inflight counts the requests each instance is answering
// through this router, and clients holds a connection pool per running
// instance. started holds the node of each instance this router started that
// no report has shown yet; starting is the start under way, if any.
type router struct {
	p          *Provider
	deployment string
	service    *job.Job
	render     plugin.Render

	mu       sync.Mutex
	inflight map[execution.ID]int
	clients  map[execution.ID]*http.Transport
	started  map[execution.ID]string
	starting *start
}

// start is one instance being started; done closes once it passed its check,
// or failed with err.
type start struct {
	done chan struct{}
	err  error
}

// instance is a running instance and the node it is on.
type instance struct {
	id   execution.ID
	node string
}

// RoundTrip sends req to an instance with room, and holds its place there
// until the response body is closed.
func (r *router) RoundTrip(req *http.Request) (*http.Response, error) {
	inst, err := r.acquire(req.Context())
	if err != nil {
		return nil, err
	}

	// The instance's pool dials its tunnel, whatever the URL names
	out := req.Clone(req.Context())
	out.URL.Scheme, out.URL.Host = "http", inst.id.String()

	resp, err := r.client(inst).RoundTrip(out)
	if err != nil {
		r.release(inst.id)

		return nil, err
	}

	resp.Body = plugin.BodyDone(resp.Body, func() { r.release(inst.id) })

	return resp, nil
}

// acquire takes a place on the least busy running instance with room. With
// none, it waits for an instance to start, starting one itself below the
// service's max_instances. At the limit, or when no instance can start, the
// least busy instance takes the request beyond its concurrency.
func (r *router) acquire(ctx context.Context) (instance, error) {
	svc := r.service.Tasks[0].Service

	for {
		r.mu.Lock()

		running := r.running()
		best, ok := r.leastBusy(running)
		room := ok && r.inflight[best.id] < svc.PerInstance()

		// Below the limit, the first request without room starts an instance and later ones wait on it
		pending := r.starting
		if !room && pending == nil && len(running) < svc.InstanceLimit() {
			pending = &start{done: make(chan struct{})}
			r.starting = pending

			go r.startInstance(ctx, pending)
		}

		if room || (ok && pending == nil) {
			r.inflight[best.id]++
			r.mu.Unlock()

			return best, nil
		}

		r.mu.Unlock()

		select {
		case <-pending.done:
		case <-ctx.Done():
			return instance{}, ctx.Err()
		}

		if pending.err == nil {
			continue
		}

		// A failed start leaves the busy instance, if there is one, to take the request
		if !ok {
			return instance{}, pending.err
		}

		r.mu.Lock()
		r.inflight[best.id]++
		r.mu.Unlock()

		return best, nil
	}
}

// running is every running instance of the deployment the pool's nodes report,
// with those this router started that no report shows yet. One a report shows
// is dropped from started, since the reports are now its record, and the
// connection pool of one no longer running is closed. Called with mu held.
func (r *router) running() []instance {
	reported, out := r.reported()

	for id, node := range r.started {
		if reported[id.String()] {
			delete(r.started, id)

			continue
		}

		out = append(out, instance{id: id, node: node})
	}

	// A client is kept only for an instance still running
	for id, client := range r.clients {
		if !slices.ContainsFunc(out, func(inst instance) bool { return inst.id == id }) {
			client.CloseIdleConnections()
			delete(r.clients, id)
		}
	}

	return out
}

// reported is every instance of the deployment the pool's nodes report, by
// execution ID, and those of them still running.
func (r *router) reported() (map[string]bool, []instance) {
	var running []instance

	reported := make(map[string]bool)

	for _, conn := range r.p.conns.InPool(r.p.cfg.Pool, r.p.executor) {
		for _, h := range conn.Node.GetHeld() {
			if h.GetDeploymentId() != r.deployment {
				continue
			}

			reported[h.GetExecutionId()] = true

			if id, err := execution.ParseID(h.GetExecutionId()); err == nil && h.GetRunning() {
				running = append(running, instance{id: id, node: conn.Node.GetName()})
			}
		}
	}

	return reported, running
}

// leastBusy is the instance answering the fewest of this router's requests.
// Called with mu held.
func (r *router) leastBusy(running []instance) (instance, bool) {
	var (
		best  instance
		found bool
	)

	for _, inst := range running {
		if !found || r.inflight[inst.id] < r.inflight[best.id] {
			best, found = inst, true
		}
	}

	return best, found
}

// release gives back a place on instance id.
func (r *router) release(id execution.ID) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.inflight[id]--; r.inflight[id] <= 0 {
		delete(r.inflight, id)
	}
}

// client is the connection pool to inst, whose connections are tunnels on its
// node's session as it stands when each is dialled. Idle connections close
// well within the pool's idle time, so they keep no instance from stopping.
func (r *router) client(inst instance) *http.Transport {
	r.mu.Lock()
	defer r.mu.Unlock()

	if client, ok := r.clients[inst.id]; ok {
		return client
	}

	client := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return r.tunnel(ctx, inst)
		},
		IdleConnTimeout: r.p.idle / 2,
	}
	r.clients[inst.id] = client

	return client
}

// tunnel opens a connection to inst's port through its node's session.
func (r *router) tunnel(ctx context.Context, inst instance) (net.Conn, error) {
	conn, err := r.p.on(inst.node).connected()
	if err != nil {
		return nil, err
	}

	return conn.Session.Tunnel(ctx, inst.id.String())
}

// -------------------------------------------------------------------------
// STARTING
// -------------------------------------------------------------------------

// startInstance starts one instance and waits for it to pass its check,
// recording it in started, then ends pending with the outcome. It outlives
// the request that began it, which other requests may be waiting on.
func (r *router) startInstance(ctx context.Context, pending *start) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), startTimeout)
	defer cancel()

	inst, err := r.submit(ctx)
	if err == nil {
		err = r.ready(ctx, inst)
	}

	// One that never answered is cancelled, so it holds no room while it idles
	if err != nil && inst.node != "" {
		_ = r.p.on(inst.node).Cancel(context.WithoutCancel(ctx), inst.id)
	}

	r.mu.Lock()
	if err == nil {
		r.started[inst.id] = inst.node
	}

	pending.err = err
	r.starting = nil
	r.mu.Unlock()

	close(pending.done)
}

// submit renders the task for a new instance, then starts it on the first
// node, in rank order, with room for it. A node that refuses it has failed
// rather than run out of room, so the start ends there, its error scrubbed of
// what was rendered.
func (r *router) submit(ctx context.Context) (instance, error) {
	id, err := execution.NewID()
	if err != nil {
		return instance{}, err
	}

	task, err := r.render(ctx, id, &r.service.Tasks[0])
	if err != nil {
		return instance{}, fmt.Errorf("rendering instance %s: %w", id, err)
	}

	service := &agentrpc.WorkloadService{
		DeploymentId: r.deployment, Idle: durationpb.New(r.p.idle),
		Port: int32(task.Service.Port), //nolint:gosec // validated to 1-65535
	}

	var refusals []error

	for _, node := range r.p.place(r.service) {
		on := r.p.on(node)

		if err := on.Reserve(ctx, id, task); err != nil {
			refusals = append(refusals, err)

			continue
		}

		if _, err := on.submit(ctx, id, task, service); err != nil {
			return instance{}, task.Scrub(err)
		}

		return instance{id: id, node: node}, nil
	}

	return instance{}, fmt.Errorf("pool %s has no node for an instance: %w", r.p.cfg.Pool,
		errors.Join(append(refusals, plugin.ErrNoRoom)...))
}

// ready waits for inst to pass its check: a GET of the service's check path
// answered below 400, or with none, a connection to its port. An instance
// that ends first has failed.
func (r *router) ready(ctx context.Context, inst instance) error {
	path := r.service.Tasks[0].Service.CheckPath()

	for {
		err := r.check(ctx, inst, path)
		if err == nil {
			return nil
		}

		if st, statusErr := r.p.on(inst.node).Status(ctx, inst.id); statusErr == nil && st.State.Terminal() {
			return fmt.Errorf("instance %s on node %s ended %s before it answered: %w", inst.id, inst.node, st.State, err)
		}

		select {
		case <-ctx.Done():
			return fmt.Errorf("instance %s on node %s did not answer within %s: %w", inst.id, inst.node, startTimeout, err)
		case <-time.After(checkEvery):
		}
	}
}

// check makes one attempt at inst's check.
func (r *router) check(ctx context.Context, inst instance, path string) error {
	if path == "" {
		conn, err := r.tunnel(ctx, inst)
		if err != nil {
			return err
		}

		return conn.Close()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, path, http.NoBody)
	if err != nil {
		return err
	}

	// The instance's pool dials its tunnel, whatever the URL names
	req.URL.Scheme, req.URL.Host = "http", inst.id.String()

	resp, err := r.client(inst).RoundTrip(req)
	if err != nil {
		return err
	}

	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()

	if resp.StatusCode >= http.StatusBadRequest {
		return fmt.Errorf("check %s answered %s", path, resp.Status)
	}

	return nil
}
