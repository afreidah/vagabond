// -------------------------------------------------------------------------------
// The Agent
//
// Author: Alex Freidah
//
// The process that runs on a node, apart from the server. Dials the server,
// registers the node, and serves its executions on the same connection until
// it drops, then dials again. Workloads outlive the connection: they belong to
// containerd or vagabond-firecracker, and the agent reports what it still
// holds each time it registers.
// -------------------------------------------------------------------------------

package agent

import (
	"context"
	"crypto/tls"
	"fmt"
	"time"

	"github.com/afreidah/vagabond/internal/agent/fingerprint"
	"github.com/afreidah/vagabond/internal/agentrpc"
	"github.com/afreidah/vagabond/internal/backoff"
	"github.com/afreidah/vagabond/internal/telemetry"
)

// -------------------------------------------------------------------------
// CONSTANTS
// -------------------------------------------------------------------------

// Reconnection backs off from reconnectMin to reconnectMax.
const (
	reconnectMin = time.Second
	reconnectMax = 30 * time.Second
)

// reportEvery is how often the agent reports its workloads when nothing has
// told it they changed, which catches a workload finishing on its own.
const reportEvery = 10 * time.Second

// -------------------------------------------------------------------------
// TYPES
// -------------------------------------------------------------------------

// Config is how an agent reaches its server and what it calls its node.
type Config struct {
	Server  string
	Pool    string
	Name    string
	Labels  map[string]string
	TLS     *tls.Config
	Version string
}

// Agent is one node's connection to its server.
type Agent struct {
	cfg  Config
	node fingerprint.Node
	exec *executors
	tel  *telemetry.Telemetry
}

// -------------------------------------------------------------------------
// CONSTRUCTOR
// -------------------------------------------------------------------------

// New builds an agent reporting node and running work on execs, once each of
// them has said what it is. One that does not answer stops it. It logs, traces
// and counts through tel, every line naming the node and its server, or
// nowhere when tel is nil.
func New(
	ctx context.Context, cfg *Config, node fingerprint.Node, tel *telemetry.Telemetry, execs ...Executor,
) (*Agent, error) {
	exec, err := newExecutors(ctx, execs...)
	if err != nil {
		return nil, err
	}

	tel = tel.Named("agent")
	tel.Logger = tel.With("node", cfg.Name, "server_addr", cfg.Server)

	return &Agent{cfg: *cfg, node: node, exec: exec, tel: tel}, nil
}

// -------------------------------------------------------------------------
// RUNNING
// -------------------------------------------------------------------------

// Run stays connected to the server until ctx is done, dialling again with
// backoff whenever the connection drops or cannot be made.
func (a *Agent) Run(ctx context.Context) error {
	for failures := 0; ; failures++ {
		err := a.connect(ctx)
		if ctx.Err() != nil {
			return nil
		}

		// A session that got going and then dropped starts the backoff over
		if err == nil {
			a.tel.WarnContext(ctx, "lost the server")
			failures = 0
		}

		wait := backoff.Exponential(reconnectMin, reconnectMax, failures)

		if err != nil {
			a.tel.Metrics.Agent.ConnectFailures.Inc()
			a.tel.WarnContext(ctx, "connecting to the server failed", "error", err, "retry_in", wait)
		}

		if backoff.Sleep(ctx, wait) != nil {
			return nil
		}
	}
}

// connect holds one session: serve executions, register, then report again
// whenever the workloads change, until the connection or ctx ends. An error is
// a session that never got going.
func (a *Agent) connect(ctx context.Context) error {
	session, err := agentrpc.Dial(ctx, a.cfg.Server, a.cfg.TLS, a.tel)
	if err != nil {
		return err
	}

	defer func() { _ = session.Close() }()

	changed := make(chan struct{}, 1)
	local := newExecutions(a.exec, &agentrpc.Resources{Cpu: a.node.CPU, Memory: a.node.Memory}, changed)

	// The server calls this endpoint down the session the agent opened; a handler's panic answers Internal.
	srv := agentrpc.NewServer(a.tel)
	agentrpc.RegisterAgentExecutionsServer(srv, local)

	go func() { _ = session.Serve(srv) }()
	defer srv.Stop()

	if err := a.register(ctx, session, local); err != nil {
		return err
	}

	a.tel.Metrics.Agent.Connected.Set(1)
	defer a.tel.Metrics.Agent.Connected.Set(0)

	a.tel.InfoContext(ctx, "connected", "pool", a.cfg.Pool)

	ticker := time.NewTicker(reportEvery)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-session.Done():
			return nil
		case <-changed:
		case <-ticker.C:
		}

		// Not fatal: the next report carries everything; a dead session ends via Done.
		if err := a.register(ctx, session, local); err != nil {
			a.tel.Metrics.Agent.ReportFailures.Inc()
			a.tel.WarnContext(ctx, "reporting workloads failed", "error", err)
		}
	}
}

// register reports the node and every workload it holds to the server, then
// does what the server answers. Sent once on connecting and again on every
// change, so the server's view of what is placed where, and how much room is
// left, follows the node's.
func (a *Agent) register(ctx context.Context, session *agentrpc.Session, local *executions) error {
	held, err := a.exec.Held(ctx)
	if err != nil {
		return fmt.Errorf("listing workloads: %w", err)
	}

	answer, err := agentrpc.NewNodeClient(session.Peer()).Register(ctx, &agentrpc.NodeRegisterRequest{
		Name:         a.cfg.Name,
		Pool:         a.cfg.Pool,
		Labels:       a.cfg.Labels,
		Architecture: a.node.Architecture,
		Capacity:     local.capacity,
		Version:      a.cfg.Version,
		Held:         held,
		Executors:    a.exec.info,
	})
	if err != nil {
		return fmt.Errorf("registering: %w", err)
	}

	a.apply(ctx, local, answer)

	return nil
}

// apply releases the workloads the server has no use for and stops those
// still running past the node's drain deadline. One that fails is logged; the
// server names it again on the next report.
func (a *Agent) apply(ctx context.Context, local *executions, answer *agentrpc.NodeRegisterResponse) {
	// Released as the server would, so the next report shows the room free.
	for _, id := range answer.GetRelease() {
		if _, err := local.Release(ctx, &agentrpc.ExecutionRequest{ExecutionId: id}); err != nil {
			a.tel.WarnContext(ctx, "releasing a workload the server has no use for failed", "execution_id", id, "error", err)

			continue
		}

		a.tel.InfoContext(ctx, "released a workload the server has no use for", "execution_id", id)
	}

	// Stopped so their jobs can run elsewhere; one that ended first keeps its outcome.
	for _, id := range answer.GetCancel() {
		stopped, err := local.stop(ctx, id)

		switch {
		case err != nil:
			a.tel.WarnContext(ctx, "cancelling a workload past its node's drain deadline failed", "execution_id", id, "error", err)
		case stopped:
			a.tel.InfoContext(ctx, "cancelled a workload past its node's drain deadline", "execution_id", id)
		}
	}
}
