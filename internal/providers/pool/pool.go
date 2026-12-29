// -------------------------------------------------------------------------------
// Node Providers
//
// Author: Alex Freidah
//
// A provider made of the agent nodes that joined a pool and run its type's
// executor: containerd's containers, or vagabond-firecracker's microVMs. Its
// capabilities are those nodes, each judged on its own by admission and placed
// as a candidate of its own, in the order its placement setting gives them.
// Target returns the same provider pointed at one node, which every call for an
// execution on that node goes through.
// -------------------------------------------------------------------------------

package pool

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/hashicorp/hcl/v2"

	"github.com/afreidah/vagabond/internal/agentrpc"
	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/hclx"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/nodes"
	"github.com/afreidah/vagabond/internal/plugin"
)

// -------------------------------------------------------------------------
// CONSTANTS
// -------------------------------------------------------------------------

// What a provider block names to select this plugin: the executor its nodes
// run its work with.
const (
	TypeContainerd  = agentrpc.ExecutorContainerd
	TypeFirecracker = agentrpc.ExecutorFirecracker
)

// How a provider orders its nodes among equally scored candidates: spread
// puts the most free memory first, pack the least.
const (
	PlacementSpread = "spread"
	PlacementPack   = "pack"
)

// isolation is how each type keeps a workload from the others on its node.
var isolation = map[string]string{
	TypeContainerd:  plugin.IsolationContainer,
	TypeFirecracker: plugin.IsolationVM,
}

// -------------------------------------------------------------------------
// TYPES
// -------------------------------------------------------------------------

// Compile-time proof the contract is met.
var (
	_ plugin.Provider    = (*Provider)(nil)
	_ plugin.Live        = (*Provider)(nil)
	_ plugin.Targeter    = (*Provider)(nil)
	_ plugin.Reserver    = (*Provider)(nil)
	_ plugin.LogCapturer = (*Provider)(nil)
	_ plugin.Releaser    = (*Provider)(nil)
)

// Config is the provider's optional block. Pool names the agents it draws
// on, those started with that -pool, and defaults to the provider's label.
// Idle is how long a service's instance may go without a request before its
// agent stops it.
type Config struct {
	Pool      string        `hcl:"pool,optional"`
	Placement string        `hcl:"placement,optional"`
	Idle      *job.Duration `hcl:"idle,optional"`
}

// defaultIdle is how long an instance waits for a request when idle is unset.
const defaultIdle = 5 * time.Minute

// Provider is one declared provider over a pool of nodes, running its work
// with executor. node is the node its executions are on, set by Target and
// empty on the provider itself. place ranks the nodes a service's instance
// may start on, and idle is how long one waits for a request.
type Provider struct {
	name     string
	executor string
	cfg      Config
	conns    *nodes.Conns
	node     string
	now      func() time.Time
	place    func(service *job.Job) []string
	idle     time.Duration
}

// -------------------------------------------------------------------------
// CONSTRUCTOR
// -------------------------------------------------------------------------

// New builds the provider named name of providerType, TypeContainerd or
// TypeFirecracker, over the server's connected nodes, placing a service's
// instances with place.
func New(
	name, providerType string, body hcl.Body, conns *nodes.Conns, place func(*job.Job) []string,
) (*Provider, hcl.Diagnostics) {
	cfg, diags := plugin.DecodeConfig[Config](name, providerType, body, "")
	if cfg == nil {
		return nil, diags
	}

	cfg.Pool = cmp.Or(cfg.Pool, name)
	cfg.Placement = cmp.Or(cfg.Placement, PlacementSpread)

	if cfg.Placement != PlacementSpread && cfg.Placement != PlacementPack {
		return nil, append(diags, hclx.Error("Unknown placement", fmt.Sprintf(
			"Provider %q sets placement to %q; it is %q or %q.", name, cfg.Placement, PlacementSpread, PlacementPack)))
	}

	if cfg.Idle != nil {
		if idle, err := cfg.Idle.Std(); err != nil || idle == 0 {
			return nil, append(diags, hclx.Error("Invalid idle", fmt.Sprintf(
				"Provider %q sets idle to %q; give a positive duration such as \"5m\".", name, *cfg.Idle)))
		}
	}

	return &Provider{
		name: name, executor: providerType, cfg: *cfg, conns: conns, now: time.Now,
		place: place, idle: cfg.Idle.StdOr(defaultIdle),
	}, diags
}

// Name returns the provider's label.
func (p *Provider) Name() string {
	return p.name
}

// Target returns the provider for executions on node.
func (p *Provider) Target(node string) plugin.Provider {
	return p.on(node)
}

// on is the provider for workloads on node, typed so the pool's own callers
// reach what the plugin contract does not carry.
func (p *Provider) on(node string) *Provider {
	on := *p
	on.node = node

	return &on
}

// -------------------------------------------------------------------------
// CAPABILITIES
// -------------------------------------------------------------------------

// Capabilities returns the provider as it stands now. Reading it calls
// nothing, so it is also what LiveCapabilities returns.
func (p *Provider) Capabilities(context.Context) (plugin.Capabilities, error) {
	return p.LiveCapabilities()
}

// LiveCapabilities builds the provider from its connected nodes: one member
// per node whose agent can reach the executor, sized by the room it has left
// and in placement order. No such node is an error, which marks the provider
// unhealthy. An instance is billed while it waits out its idle time, to the
// millisecond.
func (p *Provider) LiveCapabilities() (plugin.Capabilities, error) {
	conns := slices.DeleteFunc(p.conns.InPool(p.cfg.Pool, p.executor), func(conn *nodes.Conn) bool {
		return conn.Node.Executor(p.executor).GetUnavailable() != ""
	})
	if len(conns) == 0 {
		return plugin.Capabilities{}, fmt.Errorf("no node in pool %q has %s available", p.cfg.Pool, p.executor)
	}

	out := plugin.Capabilities{
		ObservedAt: p.now(),
		Billing:    plugin.Billing{Linger: p.idle, Increment: time.Millisecond},
	}

	for _, conn := range conns {
		out.Members = append(out.Members, p.member(conn))
	}

	// Stable, so nodes with the same room stay in name order
	slices.SortStableFunc(out.Members, func(a, b plugin.Member) int {
		order := cmp.Compare(*b.Capabilities.MaxResources.Memory, *a.Capabilities.MaxResources.Memory)
		if p.cfg.Placement == PlacementPack {
			return -order
		}

		return order
	})

	return out, nil
}

// member describes one node as admission sees it. MaxResources is the room it
// has left for one more workload after the executor's overhead, not its size,
// so a busy node is rejected for a task that would fit it empty, and a full one
// for any task. It hosts services when its executor's workloads have
// addresses of their own, and keeps caches when its executor does.
func (p *Provider) member(conn *nodes.Conn) plugin.Member {
	cpu, memory := p.conns.Free(conn.Node.GetName())
	overhead := p.overhead(conn)
	cpu, memory = cpu-overhead.GetCpu(), memory-overhead.GetMemory()

	// Workloads share the node's network, so both are reachable, and both executors place rendered files
	features := plugin.FeatureInternetEgress | plugin.FeaturePrivateNetwork | plugin.FeatureArbitraryImages |
		plugin.FeatureFiles
	if conn.Node.Executor(p.executor).GetServes() {
		features |= plugin.FeatureServices
	}

	if conn.Node.Executor(p.executor).GetCaches() {
		features |= plugin.FeatureCaches
	}

	return plugin.Member{
		Name:   conn.Node.GetName(),
		Labels: conn.Node.GetLabels(),
		Capabilities: plugin.Capabilities{
			Drivers:       []job.DriverName{job.DriverContainer},
			Architectures: []job.Arch{job.Arch(conn.Node.GetArchitecture())},
			// Reservations can take the room below zero; none left is zero.
			MaxResources: plugin.Limits{
				CPU:    new(int(max(cpu, 0))),
				Memory: new(int(max(memory, 0))),
			},
			DefaultResources: defaultResources,
			Features:         features,
			Isolation:        isolation[p.executor],
			ObservedAt:       p.now(),
		},
	}
}

// -------------------------------------------------------------------------
// SUBMITTING
// -------------------------------------------------------------------------

// Reserve holds room on the node for the task, at the size it runs at with
// the executor's overhead, until the node reports the workload.
func (p *Provider) Reserve(ctx context.Context, id execution.ID, task *job.Task) error {
	conn, ok := p.conns.Get(p.node)
	if !ok {
		return fmt.Errorf("%w: node %s is not connected", plugin.ErrNoRoom, p.node)
	}

	size := resourcesOf(plugin.Declared(task).Or(defaultResources))

	if err := p.conns.Reserve(ctx, p.node, id.String(), agentrpc.Charge(size, p.overhead(conn))); err != nil {
		return fmt.Errorf("%w: %w", plugin.ErrNoRoom, err)
	}

	return nil
}

// Submit starts the task on the node. A task that does not translate, or a
// node that refuses it, gives the reservation back.
func (p *Provider) Submit(ctx context.Context, id execution.ID, task *job.Task) (plugin.Submission, error) {
	return p.submit(ctx, id, task, nil)
}

// submit translates the task, sends it to the node for the provider's
// executor, and reads the state it answers with; service is set when the
// workload is a service's instance. A finished workload reports running,
// since terminal needs a result. Any failure gives the reservation back.
func (p *Provider) submit(
	ctx context.Context, id execution.ID, task *job.Task, service *agentrpc.WorkloadService,
) (_ plugin.Submission, err error) {
	defer func() {
		if err != nil {
			p.conns.Unreserve(ctx, p.node, id.String())
		}
	}()

	workload, err := workloadOf(task)
	if err != nil {
		return plugin.Submission{}, err
	}

	workload.Executor = p.executor
	workload.Service = service

	conn, err := p.connected()
	if err != nil {
		return plugin.Submission{}, err
	}

	sub, err := conn.Executions.Submit(ctx, &agentrpc.SubmitRequest{ExecutionId: id.String(), Workload: workload})
	if err != nil {
		return plugin.Submission{}, p.failure(id, err)
	}

	state, err := execution.ParseState(sub.GetState())
	if err != nil {
		return plugin.Submission{}, plugin.Internal(fmt.Errorf("node %s: %w", p.node, err))
	}

	if state.Terminal() {
		state = execution.StateRunning
	}

	return plugin.Submission{ProviderID: sub.GetProviderId(), State: state}, nil
}

// overhead is what each workload of the provider's executor takes of conn's
// node beyond what it declared.
func (p *Provider) overhead(conn *nodes.Conn) *agentrpc.Resources {
	return conn.Node.Executor(p.executor).GetOverhead()
}
