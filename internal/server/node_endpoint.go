// -------------------------------------------------------------------------------
// Node Endpoint
//
// Author: Alex Freidah
//
// The server's side of its agents and of the other servers it joins. It
// serves agent connections, and tells each node which of its workloads no
// execution or deployment needs any more and which ran past its drain
// deadline. It serves other servers' connections and joins theirs, so each
// server can use every server's nodes. GET /v1/nodes lists the nodes on every
// server, and POST /v1/node/{name}/disable, /enable and /drain turn one off
// and on for every server sharing the store.
// -------------------------------------------------------------------------------

package server

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"

	"github.com/afreidah/vagabond/internal/agentrpc"
	"github.com/afreidah/vagabond/internal/api"
	"github.com/afreidah/vagabond/internal/deployment"
	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/nodes"
	"github.com/afreidah/vagabond/internal/state"
)

// -------------------------------------------------------------------------
// AGENTS
// -------------------------------------------------------------------------

// ServeAgents accepts agent connections on listener until ctx is done, then
// closes every session.
func (s *Server) ServeAgents(ctx context.Context, listener net.Listener) error {
	return s.nodeConns.Serve(ctx, listener, s.answer)
}

// ServePeers accepts connections from other servers on listener until ctx is
// done, and answers them under this server's name.
func (s *Server) ServePeers(ctx context.Context, listener net.Listener) error {
	return s.nodeConns.ServePeers(ctx, listener, s.owner)
}

// Join keeps a connection to every server in join until ctx is done, so this
// server can place work on their nodes. tlsConfig is nil only on loopback.
func (s *Server) Join(ctx context.Context, join []string, tlsConfig *tls.Config) error {
	return s.nodeConns.Join(ctx, s.owner, join, tlsConfig)
}

// answer tells a node which of the workloads it reports nothing will ask for
// again, to release, and which to cancel: those not ended once its drain
// deadline has passed, and instances of a service no longer deployed.
func (s *Server) answer(ctx context.Context, report *agentrpc.NodeRegisterRequest) *agentrpc.NodeRegisterResponse {
	out := &agentrpc.NodeRegisterResponse{}
	overdue := s.overdue(report.GetName())
	live := s.liveDeployments(ctx, report.GetHeld())

	for _, h := range report.GetHeld() {
		id := h.GetExecutionId()

		var release, cancel bool
		if h.GetDeploymentId() != "" {
			release, cancel = instanceFate(h, live, overdue)
		} else {
			release, cancel = s.fate(ctx, id, overdue)
		}

		switch {
		case release:
			out.Release = append(out.Release, id)
		case cancel:
			out.Cancel = append(out.Cancel, id)
		}
	}

	return out
}

// liveDeployments is the IDs of the deployments that may keep instances, read
// only when held has an instance; nil when the store cannot say.
func (s *Server) liveDeployments(ctx context.Context, held []*agentrpc.Held) map[string]bool {
	if !slices.ContainsFunc(held, func(h *agentrpc.Held) bool { return h.GetDeploymentId() != "" }) {
		return nil
	}

	records, err := s.deployments.Deployments(ctx)
	if err != nil {
		return nil
	}

	live := make(map[string]bool, len(records))
	for _, r := range records {
		live[r.ID.String()] = r.State != deployment.Removing
	}

	return live
}

// instanceFate says what becomes of a service instance: released once it has
// stopped, since no request starts it again; cancelled while it runs past its
// node's drain deadline or once its deployment is gone. One the store cannot
// answer for is left alone.
func instanceFate(h *agentrpc.Held, live map[string]bool, overdue bool) (release, cancel bool) {
	switch {
	case live == nil:
		return false, false
	case !h.GetRunning():
		return true, false
	default:
		return false, overdue || !live[h.GetDeploymentId()]
	}
}

// overdue reports whether the node named name is drained and its deadline has
// passed.
func (s *Server) overdue(name string) bool {
	d := s.registry.NodeDisabled(name)

	return d != nil && !d.Deadline.IsZero() && !s.now().Before(d.Deadline)
}

// fate says what becomes of the workload id on a node: released when it is no
// execution's, or its execution was released or never recorded; cancelled
// when the node is overdue and its execution has not ended. One the store
// cannot answer for is left alone.
func (s *Server) fate(ctx context.Context, id string, overdue bool) (release, cancel bool) {
	parsed, err := execution.ParseID(id)
	if err != nil {
		return true, false
	}

	rec, err := s.executions.Get(ctx, parsed)

	switch {
	case errors.Is(err, execution.ErrNotFound):
		return true, false
	case err != nil:
		return false, false
	case !rec.Released.IsZero():
		return true, false
	}

	return false, overdue && !rec.State.Terminal()
}

// -------------------------------------------------------------------------
// LISTING
// -------------------------------------------------------------------------

// listNodes answers with every node on every server, by name.
func (s *Server) listNodes(*http.Request) (any, error) {
	conns := s.nodeConns.All()
	out := make([]api.NodeListStub, 0, len(conns))

	for _, conn := range conns {
		out = append(out, s.nodeStub(conn))
	}

	return out, nil
}

// nodeStub describes a node for the wire: its agent's latest report, the
// server it is connected to, and whether an operator turned it off.
func (s *Server) nodeStub(conn *nodes.Conn) api.NodeListStub {
	node := conn.Node
	freeCPU, freeMemory := s.nodeConns.Free(node.GetName())

	// Workloads still running, not finished ones held until released.
	running := 0
	for _, h := range node.GetHeld() {
		if h.GetRunning() {
			running++
		}
	}

	// What the node runs workloads with, by name, and why the agent cannot reach any of them.
	executors := make([]string, 0, len(node.GetExecutors()))
	unavailable := map[string]string{}

	for _, e := range node.GetExecutors() {
		executors = append(executors, e.GetName())

		if reason := e.GetUnavailable(); reason != "" {
			unavailable[e.GetName()] = reason
		}
	}

	return api.NodeListStub{
		Name:         node.GetName(),
		Pool:         node.GetPool(),
		Server:       cmp.Or(conn.Server, s.owner),
		Address:      conn.Address,
		Labels:       node.GetLabels(),
		Architecture: node.GetArchitecture(),
		CPU:          node.GetCapacity().GetCpu(),
		Memory:       node.GetCapacity().GetMemory(),
		UsedCPU:      node.GetCapacity().GetCpu() - freeCPU,
		UsedMemory:   node.GetCapacity().GetMemory() - freeMemory,
		Executors:    executors,
		Unavailable:  unavailable,
		Version:      node.GetVersion(),
		Executions:   running,
		Connected:    conn.Established.UTC(),
		Disabled:     disabledStub(s.registry.NodeDisabled(node.GetName())),
	}
}

// -------------------------------------------------------------------------
// TURNING OFF AND ON
// -------------------------------------------------------------------------

// disableNode stops new work going to a node and answers with it as it now
// stands. Workloads already running on it are left to finish. A node already
// disabled keeps the time and name of its first disable, and any drain.
func (s *Server) disableNode(r *http.Request) (any, error) {
	return s.switchNode(r, func(ctx context.Context, ref state.Ref) error {
		d := s.disabling(r)
		if err := s.disabled.Disable(ctx, ref, d); err != nil {
			return err
		}

		s.tel.InfoContext(ctx, "node disabled", "node", ref.Name, "by", d.By)

		return nil
	})
}

// enableNode lets new work go to a node an operator disabled, ending any
// drain, and answers with it as it now stands.
func (s *Server) enableNode(r *http.Request) (any, error) {
	return s.switchNode(r, func(ctx context.Context, ref state.Ref) error {
		if err := s.disabled.Enable(ctx, ref); err != nil {
			return err
		}

		s.tel.InfoContext(ctx, "node enabled", "node", ref.Name, "by", caller(r))

		return nil
	})
}

// drainNode disables a node, and has the workloads still running on it after
// ?deadline=, an hour by default, cancelled so their jobs can run elsewhere. It
// answers with the node as it now stands. A later drain replaces the deadline.
func (s *Server) drainNode(r *http.Request) (any, error) {
	deadline, err := duration(r, "deadline", api.DefaultDrainDeadline)
	if err != nil {
		return nil, err
	}

	return s.switchNode(r, func(ctx context.Context, ref state.Ref) error {
		d := s.disabling(r)
		d.Deadline = d.At.Add(deadline)

		if err := s.disabled.Disable(ctx, ref, d); err != nil {
			return err
		}

		s.tel.InfoContext(ctx, "node drained", "node", ref.Name, "by", d.By, "deadline", d.Deadline)

		return nil
	})
}

// switchNode makes change to the node r names, applies it on this server, and
// answers with the node as it now stands. A node connected neither to this
// server nor to one it has joined is a 404, though what an operator turned
// off stays off when it leaves.
func (s *Server) switchNode(r *http.Request, change func(context.Context, state.Ref) error) (any, error) {
	name := r.PathValue("name")

	conn, ok := s.nodeConns.Get(name)
	if !ok {
		return nil, refuse(http.StatusNotFound, fmt.Errorf("no node named %q is connected to this server or one it has joined", name))
	}

	if err := change(r.Context(), state.Ref{Kind: state.KindNode, Name: name}); err != nil {
		return nil, err
	}

	if err := s.refreshDisabled(r.Context()); err != nil {
		return nil, err
	}

	return s.nodeStub(conn), nil
}
