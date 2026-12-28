// -------------------------------------------------------------------------------
// The Agent
//
// Author: Alex Freidah
//
// The process that runs on a node, apart from the server. Dials a server,
// registers the node, and serves its executions and tunnels to its service
// instances on the same connection until it drops, then dials again, trying
// each server it was given in turn.
// Workloads outlive the connection: they belong to containerd or
// vagabond-firecracker, and the agent reports what it still holds each time
// it registers, with each executor it cannot reach marked unavailable.
// -------------------------------------------------------------------------------

package agent

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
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

// Config is how an agent reaches its servers and what it calls its node. The
// agent connects to one of Servers at a time, trying them in turn.
type Config struct {
	Servers []string
	Pool    string
	Name    string
	Labels  map[string]string
	TLS     *tls.Config
	Version string
}

// Agent is one node's connection to its server, and the service instances it
// started, which outlive any one connection. first is the index in
// cfg.Servers of the server to try first: the last one that answered.
type Agent struct {
	cfg       Config
	node      fingerprint.Node
	exec      *executors
	instances *instances
	tel       *telemetry.Telemetry
	first     int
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
	tel.Logger = tel.With("node", cfg.Name, "server_addr", strings.Join(cfg.Servers, ","))

	return &Agent{cfg: *cfg, node: node, exec: exec, instances: newInstances(exec), tel: tel}, nil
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
	session, addr, err := a.dial(ctx)
	if err != nil {
		return err
	}

	defer func() { _ = session.Close() }()

	changed := make(chan struct{}, 1)
	local := newExecutions(a.exec, &agentrpc.Resources{Cpu: a.node.CPU, Memory: a.node.Memory}, changed, a.instances)

	// The server calls this endpoint, and opens tunnels to instances, down the session the agent opened
	srv := agentrpc.NewServer(a.tel)
	agentrpc.RegisterAgentExecutionsServer(srv, local)

	go func() { _ = session.Serve(srv, a.instances.connect) }()
	defer srv.Stop()

	if err := a.register(ctx, session, local); err != nil {
		return err
	}

	a.tel.Metrics.Agent.Connected.Set(1)
	defer a.tel.Metrics.Agent.Connected.Set(0)

	a.tel.InfoContext(ctx, "connected", "pool", a.cfg.Pool, "connected_to", addr)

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

		a.stopIdle(ctx, local)

		// Not fatal: the next report carries everything; a dead session ends via Done.
		if err := a.register(ctx, session, local); err != nil {
			a.tel.Metrics.Agent.ReportFailures.Inc()
			a.tel.WarnContext(ctx, "reporting workloads failed", "error", err)
		}
	}
}

// dial connects to the first server that answers, starting with the one that
// answered last time, and returns the session and that server's address. It
// fails only when no server answers.
func (a *Agent) dial(ctx context.Context) (*agentrpc.Session, string, error) {
	var errs []error

	for i := range a.cfg.Servers {
		n := (a.first + i) % len(a.cfg.Servers)
		addr := a.cfg.Servers[n]

		session, err := agentrpc.Dial(ctx, addr, a.cfg.TLS, a.tel)
		if err == nil {
			a.first = n

			return session, addr, nil
		}

		errs = append(errs, err)
	}

	return nil, "", errors.Join(errs...)
}

// register checks the node's executors and reports them, and every workload
// they hold, to the server, then does what the server answers. Sent once on
// connecting and again on every change, so the server's view of what is
// placed where, how much room is left, and which executors take new work,
// follows the node's.
func (a *Agent) register(ctx context.Context, session *agentrpc.Session, local *executions) error {
	execs, changed, held := a.exec.report(ctx)

	// Logged once each time an executor stops or starts answering, not on every report.
	for _, e := range changed {
		if e.GetUnavailable() != "" {
			a.tel.WarnContext(ctx, "executor unavailable, no new workloads are placed on it",
				"executor", e.GetName(), "error", e.GetUnavailable())
		} else {
			a.tel.InfoContext(ctx, "executor available again", "executor", e.GetName())
		}
	}

	a.instances.mark(held)

	answer, err := agentrpc.NewNodeClient(session.Peer()).Register(ctx, &agentrpc.NodeRegisterRequest{
		Name:         a.cfg.Name,
		Pool:         a.cfg.Pool,
		Labels:       a.cfg.Labels,
		Architecture: a.node.Architecture,
		Capacity:     local.capacity,
		Version:      a.cfg.Version,
		Held:         held,
		Executors:    execs,
	})
	if err != nil {
		return fmt.Errorf("registering: %w", err)
	}

	a.apply(ctx, local, answer)

	return nil
}

// stopIdle stops each service instance no request has used for its idle time.
// Its exit shows on the next report, and the server then has it released. One
// that fails to stop is logged and tried again on the next report.
func (a *Agent) stopIdle(ctx context.Context, local *executions) {
	for _, id := range a.instances.idle() {
		stopped, err := local.stop(ctx, id)

		switch {
		case err != nil:
			a.tel.WarnContext(ctx, "stopping an idle service instance failed", "execution_id", id, "error", err)
			a.instances.retry(id)
		case stopped:
			a.tel.InfoContext(ctx, "stopped an idle service instance", "execution_id", id)
		}
	}
}

// apply releases the workloads the server has no use for and stops those it
// cancelled: past the node's drain deadline, or instances of a service no
// longer deployed. One that fails is logged; the server names it again on the
// next report.
func (a *Agent) apply(ctx context.Context, local *executions, answer *agentrpc.NodeRegisterResponse) {
	// Released as the server would, so the next report shows the room free.
	for _, id := range answer.GetRelease() {
		if _, err := local.Release(ctx, &agentrpc.ExecutionRequest{ExecutionId: id}); err != nil {
			a.tel.WarnContext(ctx, "releasing a workload the server has no use for failed", "execution_id", id, "error", err)

			continue
		}

		a.tel.InfoContext(ctx, "released a workload the server has no use for", "execution_id", id)
	}

	// Stopped so their jobs can run elsewhere, or their service is gone; one that ended first keeps its outcome.
	for _, id := range answer.GetCancel() {
		stopped, err := local.stop(ctx, id)

		switch {
		case err != nil:
			a.tel.WarnContext(ctx, "cancelling a workload the server stopped failed", "execution_id", id, "error", err)
		case stopped:
			a.tel.InfoContext(ctx, "cancelled a workload the server stopped", "execution_id", id)
		}
	}
}

// -------------------------------------------------------------------------
// HEALTH
// -------------------------------------------------------------------------

// Health answers GET /v1/health: 200 when every executor passed its last
// check, 503 when one did not, naming each such executor with its reason, for
// a restart check to act on.
func (a *Agent) Health(w http.ResponseWriter, _ *http.Request) {
	down := a.exec.unavailable()

	status := http.StatusOK
	if len(down) > 0 {
		status = http.StatusServiceUnavailable
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)

	_ = json.NewEncoder(w).Encode(struct{ Unavailable map[string]string }{down})
}
