// -------------------------------------------------------------------------------
// Agent Connection Tests
//
// Author: Alex Freidah
//
// A real agent dialling a real server over TCP, with a fake executor behind
// the agent: registration, the workloads a node is told to release or cancel,
// calling executions back down the session, node listing, turning a node off
// and on, and a node leaving when its agent stops.
// -------------------------------------------------------------------------------

package server

import (
	"context"
	"crypto/tls"
	"errors"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/afreidah/vagabond/internal/agent"
	"github.com/afreidah/vagabond/internal/agent/agenttest"
	"github.com/afreidah/vagabond/internal/agent/executor/executortest"
	"github.com/afreidah/vagabond/internal/agent/fingerprint"
	"github.com/afreidah/vagabond/internal/agentrpc"
	"github.com/afreidah/vagabond/internal/api"
	"github.com/afreidah/vagabond/internal/deployment"
	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/nodes"
	"github.com/afreidah/vagabond/internal/state"
	"github.com/afreidah/vagabond/internal/state/memory"
	"github.com/afreidah/vagabond/internal/testkit"
)

// -------------------------------------------------------------------------
// DOUBLES
// -------------------------------------------------------------------------

// flakyListener fails its first failures accepts as a process out of file
// descriptors does, and closes the next drops connections it accepts, as a
// session cut off before it got going is; then it accepts as the listener it
// wraps.
type flakyListener struct {
	net.Listener

	failures atomic.Int32
	drops    atomic.Int32
}

// Accept fails while failures remain, then hands back closed connections
// while drops remain, then accepts.
func (l *flakyListener) Accept() (net.Conn, error) {
	if l.failures.Add(-1) >= 0 {
		return nil, &net.OpError{Op: "accept", Net: "tcp", Err: syscall.EMFILE}
	}

	conn, err := l.Listener.Accept()
	if err == nil && l.drops.Add(-1) >= 0 {
		_ = conn.Close()
	}

	return conn, err
}

// finishing is an executor whose workloads end at once, printing hello.
func finishing() *executortest.Fake {
	return &executortest.Fake{Finish: true, Output: "hello\n"}
}

// -------------------------------------------------------------------------
// HELPERS
// -------------------------------------------------------------------------

// agentHarness is a server accepting agents on a real port.
type agentHarness struct {
	srv     *Server
	address string
	api     string
}

// newAgentHarness starts a server serving agents and its API, stopped when the
// test ends.
func newAgentHarness(t *testing.T) *agentHarness {
	t.Helper()

	return serveAgents(t, newAgentServer(t), nil)
}

// newAgentServer builds a server over the test fixtures and memory stores,
// for a test to serve agents from.
func newAgentServer(t *testing.T) *Server {
	t.Helper()

	reg, led := fixtures(t)

	return New(reg, led, memoryStores(), nil)
}

// serveAgents serves srv's agent listener on a free loopback port, over TLS
// when tlsConfig is set, and its API, until the test ends.
func serveAgents(t *testing.T, srv *Server, tlsConfig *tls.Config) *agentHarness {
	t.Helper()

	listener := testkit.Loopback(t)
	if tlsConfig != nil {
		listener = tls.NewListener(listener, tlsConfig)
	}

	return serveOn(t, srv, listener)
}

// serveOn serves srv's agents on listener, and its API, until the test ends.
func serveOn(t *testing.T, srv *Server, listener net.Listener) *agentHarness {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})

	go func() {
		defer close(done)
		_ = srv.ServeAgents(ctx, listener)
	}()

	httpServer := httptest.NewServer(srv.Handler())

	t.Cleanup(func() {
		httpServer.Close()
		cancel()
		<-done
	})

	return &agentHarness{srv: srv, address: listener.Addr().String(), api: httpServer.URL}
}

// flakyLoopback opens a loopback listener on a free port that fails failures
// accepts and drops drops sessions, then accepts as any listener.
func flakyLoopback(t *testing.T, failures, drops int32) *flakyListener {
	t.Helper()

	listener := &flakyListener{Listener: testkit.Loopback(t)}
	listener.failures.Store(failures)
	listener.drops.Store(drops)

	return listener
}

// connect runs an agent named name against the harness until the returned
// function stops it.
func (h *agentHarness) connect(t *testing.T, name string, exec *executortest.Fake) func() {
	t.Helper()

	return agenttest.Run(t,
		&agent.Config{Servers: []string{h.address}, Pool: "homelab", Name: name, Labels: map[string]string{"gpu": "no"}},
		fingerprint.Node{Architecture: "amd64", CPU: 4000, Memory: 8192},
		exec,
	)
}

// node waits for the named node to connect and returns its connection.
func (h *agentHarness) node(t *testing.T, name string) *nodes.Conn {
	t.Helper()

	var found *nodes.Conn

	testkit.Eventually(t, 5*time.Second, "node "+name, func() bool {
		found, _ = h.srv.nodeConns.Get(name)

		return found != nil
	})

	return found
}

// recordExecution stores an execution in state st under a running dispatch,
// released or not, and returns its ID.
func (h *agentHarness) recordExecution(t *testing.T, st execution.State, released bool) string {
	t.Helper()

	ids := [2]execution.ID{}
	for i := range ids {
		id, err := execution.NewID()
		if err != nil {
			t.Fatalf("NewID() = %v", err)
		}

		ids[i] = id
	}

	d := &execution.Dispatch{
		ID: ids[0], State: execution.DispatchRunning, Owner: "test", Epoch: 1, LeaseUntil: time.Now().Add(time.Hour),
	}
	if err := h.srv.executions.CreateDispatch(t.Context(), d); err != nil {
		t.Fatalf("CreateDispatch() = %v", err)
	}

	rec := &execution.Record{ID: ids[1], State: st, Dispatch: d.ID}
	if released {
		rec.Released = time.Now()
	}

	if err := h.srv.executions.Create(t.Context(), rec, d.Lease()); err != nil {
		t.Fatalf("Create() = %v", err)
	}

	return rec.ID.String()
}

// -------------------------------------------------------------------------
// SERVING
// -------------------------------------------------------------------------

// Accepts that fail, as when the process runs out of file descriptors, are
// retried, so an agent still registers once they pass.
func TestServeAgents_RetriesFailedAccepts(t *testing.T) {
	h := serveOn(t, newAgentServer(t), flakyLoopback(t, 3, 0))
	h.connect(t, "box1", finishing())
	h.node(t, "box1")
}

// A server shutting down while accepts keep failing stops cleanly, from the
// wait between them.
func TestServeAgents_StopsDuringTheRetryWait(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()

	if err := newAgentServer(t).ServeAgents(ctx, flakyLoopback(t, math.MaxInt32, 0)); err != nil {
		t.Errorf("ServeAgents() = %v, want nil once ctx ended", err)
	}
}

// An agent whose session is cut off before it got going dials again after
// its backoff, and registers.
func TestAgent_DialsAgainAfterAFailedSession(t *testing.T) {
	h := serveOn(t, newAgentServer(t), flakyLoopback(t, 0, 1))
	h.connect(t, "box1", finishing())
	h.node(t, "box1")
}

// An agent whose registered session the server drops reconnects and
// registers again.
func TestAgent_ReconnectsAfterTheServerDropsIt(t *testing.T) {
	h := newAgentHarness(t)
	h.connect(t, "box1", finishing())
	h.node(t, "box1")

	conn, _ := h.srv.nodeConns.Get("box1")
	_ = conn.Session.Close()

	testkit.Eventually(t, 5*time.Second, "box1 to leave", func() bool {
		conn, _ := h.srv.nodeConns.Get("box1")

		return conn == nil
	})

	h.node(t, "box1")
}

// A listener closed while serving is an error, since no agent could connect
// again; ctx ending is not.
func TestServeAgents_ClosedListenerIsAnError(t *testing.T) {
	srv := newAgentServer(t)

	closed := flakyLoopback(t, 0, 0)
	_ = closed.Close()

	if err := srv.ServeAgents(t.Context(), closed); !errors.Is(err, net.ErrClosed) {
		t.Errorf("ServeAgents() on a closed listener = %v, want net.ErrClosed", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if err := srv.ServeAgents(ctx, flakyLoopback(t, 0, 0)); err != nil {
		t.Errorf("ServeAgents() after ctx ended = %v, want nil", err)
	}
}

// -------------------------------------------------------------------------
// REGISTRATION
// -------------------------------------------------------------------------

// An agent registers its node with what it reported.
func TestAgent_Registers(t *testing.T) {
	h := newAgentHarness(t)

	h.connect(t, "box1", finishing())
	node := h.node(t, "box1").Node

	if node.GetPool() != "homelab" || node.GetCapacity().GetCpu() != 4000 || node.GetLabels()["gpu"] != "no" {
		t.Errorf("registered = %+v", node)
	}
}

// A node registering is told to release what no execution needs: a workload
// whose execution was released, one never recorded, and one that is no
// execution's. One whose execution is still live it keeps.
func TestAgent_ReleasesWhatNoExecutionNeeds(t *testing.T) {
	h := newAgentHarness(t)

	live := h.recordExecution(t, execution.StateRunning, false)
	released := h.recordExecution(t, execution.StateRunning, true)

	unrecorded, err := execution.NewID()
	if err != nil {
		t.Fatalf("NewID() = %v", err)
	}

	exec := finishing()
	for _, id := range []string{live, released, unrecorded.String(), "not-an-id"} {
		_ = exec.Submit(t.Context(), id, &agentrpc.Workload{})
	}

	h.connect(t, "box1", exec)

	for _, id := range []string{released, unrecorded.String(), "not-an-id"} {
		testkit.Eventually(t, 5*time.Second, id+" to be released", func() bool { return exec.Workload(id) == nil })
	}

	if exec.Workload(live) == nil {
		t.Error("the workload of a live execution was released")
	}
}

// Once a node's drain deadline has passed, the answer to its report cancels
// each workload whose execution has not ended. A plain disable, or a deadline
// still ahead, cancels nothing; what no execution needs is released either
// way, never cancelled.
func TestAnswer_CancelsWhatADrainOverran(t *testing.T) {
	h := &agentHarness{srv: newAgentServer(t)}

	live := h.recordExecution(t, execution.StateRunning, false)
	ended := h.recordExecution(t, execution.StateSucceeded, false)
	released := h.recordExecution(t, execution.StateRunning, true)

	report := &agentrpc.NodeRegisterRequest{Name: "box1"}
	for _, id := range []string{live, ended, released} {
		report.Held = append(report.Held, &agentrpc.Held{ExecutionId: id, Running: true})
	}

	deadline := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	box1 := state.Ref{Kind: state.KindNode, Name: "box1"}

	for _, tc := range []struct {
		name     string
		disabled state.Disabled
		now      time.Time
		cancel   []string
	}{
		{"disabled", state.Disabled{At: deadline}, deadline.Add(time.Hour), nil},
		{"draining", state.Disabled{At: deadline, Deadline: deadline}, deadline.Add(-time.Second), nil},
		{"overdue", state.Disabled{At: deadline, Deadline: deadline}, deadline, []string{live}},
	} {
		h.srv.registry.SetDisabled(map[state.Ref]state.Disabled{box1: tc.disabled})
		h.srv.now = func() time.Time { return tc.now }

		got := h.srv.answer(t.Context(), report)
		if !slices.Equal(got.GetCancel(), tc.cancel) || !slices.Equal(got.GetRelease(), []string{released}) {
			t.Errorf("%s: answer = %v, want cancel %v and release only %s", tc.name, got, tc.cancel, released)
		}
	}
}

// A service's instance is kept while it runs for a deployment in the store
// that is not being removed, and cancelled while it runs for any other or
// past its node's drain deadline. One that has stopped is released, since no
// request starts it again.
func TestAnswer_InstancesFollowTheirDeployment(t *testing.T) {
	h := &agentHarness{srv: newAgentServer(t)}

	deployments := make(map[deployment.State]string)

	for i, st := range []deployment.State{deployment.Deploying, deployment.Removing} {
		id, err := execution.NewID()
		if err != nil {
			t.Fatalf("NewID() = %v", err)
		}

		r := &deployment.Record{ID: id, Namespace: "default", Job: "web", Version: int64(i), Provider: "box"}
		if _, err := h.srv.deployments.CreateDeployment(t.Context(), r); err != nil {
			t.Fatalf("CreateDeployment() = %v", err)
		}

		change := &deployment.Change{From: deployment.Deploying, To: st}
		if err := h.srv.deployments.ChangeDeployment(t.Context(), id, change); err != nil {
			t.Fatalf("ChangeDeployment() = %v", err)
		}

		deployments[st] = id.String()
	}

	report := &agentrpc.NodeRegisterRequest{Name: "box1", Held: []*agentrpc.Held{
		{ExecutionId: "serving", DeploymentId: deployments[deployment.Deploying], Running: true},
		{ExecutionId: "stopped", DeploymentId: deployments[deployment.Deploying]},
		{ExecutionId: "removing", DeploymentId: deployments[deployment.Removing], Running: true},
		{ExecutionId: "forgotten", DeploymentId: "gone", Running: true},
	}}

	got := h.srv.answer(t.Context(), report)
	if !slices.Equal(got.GetCancel(), []string{"removing", "forgotten"}) || !slices.Equal(got.GetRelease(), []string{"stopped"}) {
		t.Errorf("answer = %v, want removing and forgotten cancelled, stopped released", got)
	}

	// Past a drain deadline, even a live deployment's instance is cancelled
	h.srv.registry.SetDisabled(map[state.Ref]state.Disabled{
		{Kind: state.KindNode, Name: "box1"}: {Deadline: time.Unix(1, 0)},
	})

	if got := h.srv.answer(t.Context(), report); !slices.Contains(got.GetCancel(), "serving") {
		t.Errorf("answer past the deadline = %v, want serving cancelled", got)
	}
}

// An instance whose deployments the store cannot list is neither released nor
// cancelled.
func TestAnswer_LeavesInstancesTheStoreCannotList(t *testing.T) {
	reg, led := fixtures(t)
	stores := memoryStores()
	stores.Deployments = downDeployments{}

	srv := New(reg, led, stores, nil)

	report := &agentrpc.NodeRegisterRequest{Name: "box1", Held: []*agentrpc.Held{
		{ExecutionId: "serving", DeploymentId: "dep", Running: true},
		{ExecutionId: "stopped", DeploymentId: "dep"},
	}}

	if got := srv.answer(t.Context(), report); len(got.GetRelease())+len(got.GetCancel()) != 0 {
		t.Errorf("answer = %v, want nothing released or cancelled", got)
	}
}

// downDeployments is a deployment store that cannot be read.
type downDeployments struct {
	serverDeployments
}

// Deployments fails, as a store that is down does.
func (downDeployments) Deployments(context.Context) ([]*deployment.Record, error) {
	return nil, errors.New("store down")
}

// A workload whose execution the store cannot read is neither released nor
// cancelled, even past a drain deadline, since the store may yet say it runs.
func TestAnswer_LeavesWhatTheStoreCannotRead(t *testing.T) {
	reg, led := fixtures(t)
	stores := memoryStores()
	stores.Executions = downStore{memory.NewExecutions()}

	srv := New(reg, led, stores, nil)

	id, err := execution.NewID()
	if err != nil {
		t.Fatalf("NewID() = %v", err)
	}

	reg.SetDisabled(map[state.Ref]state.Disabled{{Kind: state.KindNode, Name: "box1"}: {Deadline: time.Unix(1, 0)}})

	report := &agentrpc.NodeRegisterRequest{Name: "box1", Held: []*agentrpc.Held{{ExecutionId: id.String()}}}
	if got := srv.answer(t.Context(), report); len(got.GetRelease())+len(got.GetCancel()) != 0 {
		t.Errorf("answer = %v, want nothing released or cancelled", got)
	}
}

// -------------------------------------------------------------------------
// TURNING OFF AND ON
// -------------------------------------------------------------------------

// A connected node drained answers with a deadline that long after, which a
// later disable keeps, lists as it stands, and answers with neither once it is
// enabled again.
func TestNodes_DrainDisableEnable(t *testing.T) {
	h := newAgentHarness(t)
	h.connect(t, "box1", finishing())
	h.node(t, "box1")

	client, err := api.NewClient(h.api, nil, "")
	if err != nil {
		t.Fatalf("NewClient() = %v", err)
	}

	ctx := t.Context()

	drained, err := client.DrainNode(ctx, "box1", 30*time.Minute)
	if err != nil || drained.Disabled == nil || drained.Disabled.Deadline == nil ||
		drained.Disabled.Deadline.Sub(drained.Disabled.At) != 30*time.Minute {
		t.Fatalf("DrainNode() = %+v, %v; want a deadline 30m after it was disabled", drained, err)
	}

	disabled, err := client.DisableNode(ctx, "box1")
	if err != nil || disabled.Disabled == nil || disabled.Disabled.Deadline == nil ||
		!disabled.Disabled.Deadline.Equal(*drained.Disabled.Deadline) {
		t.Errorf("DisableNode() = %+v, %v; want the drain's deadline kept", disabled, err)
	}

	listed, err := client.Nodes(ctx)
	if err != nil || len(listed) != 1 || listed[0].Disabled == nil {
		t.Errorf("Nodes() = %+v, %v; want box1 listed disabled", listed, err)
	}

	enabled, err := client.EnableNode(ctx, "box1")
	if err != nil || enabled.Disabled != nil {
		t.Errorf("EnableNode() = %+v, %v; want box1 enabled", enabled, err)
	}
}

// A node not connected answers 404 on every route, naming it, and a drain
// deadline that does not parse or is negative answers 400.
func TestNodes_SwitchingRefusals(t *testing.T) {
	h := newHarness(t)

	for _, path := range []string{"/v1/node/nope/disable", "/v1/node/nope/enable", "/v1/node/nope/drain"} {
		var body api.Error
		if status := h.call(t, http.MethodPost, path, nil, &body); status != http.StatusNotFound ||
			!strings.Contains(body.Error, `"nope"`) {
			t.Errorf("POST %s = %d %q, want 404 naming nope", path, status, body.Error)
		}
	}

	for _, deadline := range []string{"soon", "-1m"} {
		var body api.Error
		if status := h.call(t, http.MethodPost, "/v1/node/nope/drain?deadline="+deadline, nil, &body); status !=
			http.StatusBadRequest || !strings.Contains(body.Error, "deadline") {
			t.Errorf("drain -deadline %s = %d %q, want 400 naming the deadline", deadline, status, body.Error)
		}
	}
}

// With the store unreachable, turning a connected node off or on answers 503.
func TestNodes_StoreUnreachable(t *testing.T) {
	reg, led := fixtures(t)
	stores := memoryStores()
	stores.Disabled = downDisabled{}

	h := serveAgents(t, New(reg, led, stores, nil), nil)
	h.connect(t, "box1", finishing())
	h.node(t, "box1")

	for _, path := range []string{"/v1/node/box1/disable", "/v1/node/box1/enable", "/v1/node/box1/drain"} {
		if status := (&harness{url: h.api}).call(t, http.MethodPost, path, nil, nil); status != http.StatusServiceUnavailable {
			t.Errorf("POST %s = %d, want 503", path, status)
		}
	}
}

// -------------------------------------------------------------------------
// EXECUTIONS
// -------------------------------------------------------------------------

// The server calls a node's executions back down its session: submit, read,
// stream output, cancel, release, and NotFound for what it does not hold.
func TestAgent_ExecutionsAreCalledBack(t *testing.T) {
	h := newAgentHarness(t)
	exec := finishing()
	exec.ExitCode = 3

	h.connect(t, "box1", exec)
	calls := h.node(t, "box1").Executions
	ctx := t.Context()

	// Live in the store, so registering does not release it mid-test
	run := h.recordExecution(t, execution.StateRunning, false)

	sub, err := calls.Submit(ctx, &agentrpc.SubmitRequest{
		ExecutionId: run,
		Workload: &agentrpc.Workload{
			Image: "alpine:3.20", Args: []string{"echo", "hi"},
			Resources: &agentrpc.Resources{Cpu: 1000, Memory: 512},
			Executor:  agentrpc.ExecutorContainerd,
		},
	})
	if err != nil || sub.GetState() != string(execution.StateSucceeded) {
		t.Fatalf("Submit() = %+v, %v", sub, err)
	}

	if w := exec.Workload(run); w.GetImage() != "alpine:3.20" {
		t.Errorf("the executor got %+v", w)
	}

	res, err := calls.Result(ctx, &agentrpc.ExecutionRequest{ExecutionId: run})
	if err != nil || res.GetExitCode() != 3 {
		t.Errorf("Result() = %+v, %v; want exit 3", res, err)
	}

	stream, err := calls.StreamLogs(ctx, &agentrpc.LogsRequest{ExecutionId: run, Offset: 2})
	if err != nil {
		t.Fatalf("StreamLogs() = %v", err)
	}

	chunk, err := stream.Recv()
	if err != nil || string(chunk.GetData()) != "llo\n" {
		t.Errorf("first chunk from offset 2 = %q, %v", chunk.GetData(), err)
	}

	if _, err := calls.Cancel(ctx, &agentrpc.ExecutionRequest{ExecutionId: run}); err != nil {
		t.Errorf("Cancel() = %v", err)
	}

	st, err := calls.Status(ctx, &agentrpc.ExecutionRequest{ExecutionId: run})
	if err != nil || st.GetState() != string(execution.StateCancelled) {
		t.Errorf("Status() after cancel = %+v, %v", st, err)
	}

	if _, err := calls.Release(ctx, &agentrpc.ExecutionRequest{ExecutionId: run}); err != nil {
		t.Errorf("Release() = %v", err)
	}

	_, err = calls.Status(ctx, &agentrpc.ExecutionRequest{ExecutionId: run})
	if status.Code(err) != codes.NotFound {
		t.Errorf("Status() after release = %v, want NotFound", err)
	}
}

// A workload bigger than the node has room for is refused by the agent itself.
func TestAgent_RefusesWhatDoesNotFit(t *testing.T) {
	h := newAgentHarness(t)

	h.connect(t, "box1", finishing())
	calls := h.node(t, "box1").Executions

	_, err := calls.Submit(t.Context(), &agentrpc.SubmitRequest{
		ExecutionId: "too-big",
		Workload: &agentrpc.Workload{
			Image:     "alpine:3.20",
			Resources: &agentrpc.Resources{Cpu: 1000, Memory: 16384},
			Executor:  agentrpc.ExecutorContainerd,
		},
	})
	if status.Code(err) != codes.ResourceExhausted {
		t.Errorf("Submit() = %v, want ResourceExhausted", err)
	}
}

// -------------------------------------------------------------------------
// NODES
// -------------------------------------------------------------------------

// GET /v1/nodes lists connected nodes, each executor its agent cannot reach
// with why, and a node whose agent stops leaves the list.
func TestAgent_NodesListAndLeave(t *testing.T) {
	h := newAgentHarness(t)
	stop := h.connect(t, "box1", finishing())
	h.connect(t, "box2", finishing())

	h.node(t, "box1")
	h.node(t, "box2")

	// box2 reports its executor unavailable, on the session it registered on
	conn, _ := h.srv.nodeConns.Get("box2")
	node := proto.CloneOf(conn.Node)
	node.Executors[0].Unavailable = "containerd does not answer"
	h.srv.nodeConns.Report(node, conn.Session)

	apiClient, err := api.NewClient(h.api, nil, "")
	if err != nil {
		t.Fatalf("NewClient() = %v", err)
	}

	listed, err := apiClient.Nodes(t.Context())
	if err != nil || len(listed) != 2 || listed[0].Name != "box1" || listed[1].Pool != "homelab" {
		t.Fatalf("Nodes() = %+v, %v; want box1 and box2", listed, err)
	}

	// Each lists the executor its agent registered, and this server as the one it is connected to.
	if !slices.Equal(listed[0].Executors, []string{agentrpc.ExecutorContainerd}) {
		t.Errorf("Executors = %v, want containerd", listed[0].Executors)
	}

	if len(listed[0].Unavailable) != 0 || listed[1].Unavailable[agentrpc.ExecutorContainerd] != "containerd does not answer" {
		t.Errorf("Unavailable = %v and %v, want box2's containerd alone, with why", listed[0].Unavailable, listed[1].Unavailable)
	}

	if listed[0].Server != h.srv.owner {
		t.Errorf("Server = %q, want this server, %q", listed[0].Server, h.srv.owner)
	}

	stop()

	testkit.Eventually(t, 5*time.Second, "box1 to leave", func() bool { return len(h.srv.nodeConns.All()) == 1 })
}

// An agent reconnecting under its name replaces its old connection rather than
// adding a second node.
func TestAgent_ReconnectReplaces(t *testing.T) {
	h := newAgentHarness(t)

	stop := h.connect(t, "box1", finishing())
	first := h.node(t, "box1")

	stop()
	testkit.Eventually(t, 5*time.Second, "box1 to leave", func() bool { return len(h.srv.nodeConns.All()) == 0 })

	h.connect(t, "box1", finishing())

	testkit.Eventually(t, 5*time.Second, "box1 to return", func() bool {
		connected := h.srv.nodeConns.All()

		return len(connected) == 1 && connected[0] != first
	})
}
