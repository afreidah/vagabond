// -------------------------------------------------------------------------------
// Agent Tests
//
// Author: Alex Freidah
//
// The agent counts each session with its server that could not be opened,
// reads connected while it holds one, and reports an executor it cannot
// reach as unavailable, to the server and on its health.
// -------------------------------------------------------------------------------

package agent_test

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/afreidah/vagabond/internal/agent"
	"github.com/afreidah/vagabond/internal/agent/executor/executortest"
	"github.com/afreidah/vagabond/internal/agent/fingerprint"
	"github.com/afreidah/vagabond/internal/agentrpc"
	"github.com/afreidah/vagabond/internal/nodes"
	"github.com/afreidah/vagabond/internal/telemetry"
	"github.com/afreidah/vagabond/internal/testkit"
)

// An agent dialing a server that is not there counts the failure, then reads
// connected once the server comes up and it registers.
func TestRun_ConnectionMetrics(t *testing.T) {
	tel := telemetry.Of(slog.New(slog.DiscardHandler), nil)
	addr := testkit.FreeAddress(t)

	a, err := agent.New(t.Context(), &agent.Config{Servers: []string{addr}, Pool: "lab", Name: "box1"},
		fingerprint.Node{Architecture: "amd64", CPU: 1000, Memory: 1024}, tel, &executortest.Fake{})
	if err != nil {
		t.Fatalf("agent.New() = %v", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	go func() { _ = a.Run(ctx) }()

	testkit.Eventually(t, 5*time.Second, "a failed connection counted", func() bool {
		return testutil.ToFloat64(tel.Metrics.Agent.ConnectFailures) >= 1
	})

	var lc net.ListenConfig

	listener, err := lc.Listen(ctx, "tcp", addr)
	if err != nil {
		t.Fatalf("Listen() = %v", err)
	}

	go func() { _ = nodes.New(nil).Serve(ctx, listener, nil) }()

	testkit.Eventually(t, 10*time.Second, "the agent connected", func() bool {
		return testutil.ToFloat64(tel.Metrics.Agent.Connected) == 1
	})
}

// An agent that loses its server connects to the next one in its list.
func TestRun_FailsOverToTheNextServer(t *testing.T) {
	first, firstAddr, stopFirst := serveAgents(t)
	second, secondAddr, _ := serveAgents(t)

	a, err := agent.New(t.Context(),
		&agent.Config{Servers: []string{firstAddr, secondAddr}, Pool: "lab", Name: "box1"},
		fingerprint.Node{Architecture: "amd64", CPU: 1000, Memory: 1024},
		telemetry.Of(slog.New(slog.DiscardHandler), nil), &executortest.Fake{})
	if err != nil {
		t.Fatalf("agent.New() = %v", err)
	}

	go func() { _ = a.Run(t.Context()) }()

	testkit.Eventually(t, 5*time.Second, "box1 on the first server", func() bool {
		_, ok := first.Get("box1")

		return ok
	})

	stopFirst()

	testkit.Eventually(t, 10*time.Second, "box1 on the second server", func() bool {
		_, ok := second.Get("box1")

		return ok
	})
}

// An executor the agent cannot reach is reported to the server unavailable,
// with its error, and fails the agent's health; once it answers, the next
// report, here brought on by a submission, makes it available and healthy.
func TestRun_ReportsAnUnavailableExecutor(t *testing.T) {
	conns, addr, _ := serveAgents(t)
	fake := &executortest.Fake{}

	a, err := agent.New(t.Context(), &agent.Config{Servers: []string{addr}, Pool: "lab", Name: "box1"},
		fingerprint.Node{Architecture: "amd64", CPU: 1000, Memory: 1024},
		telemetry.Of(slog.New(slog.DiscardHandler), nil), fake)
	if err != nil {
		t.Fatalf("agent.New() = %v", err)
	}

	fake.Down(errors.New("containerd does not answer"))

	go func() { _ = a.Run(t.Context()) }()

	reason := func() (string, bool) {
		conn, ok := conns.Get("box1")
		if !ok {
			return "", false
		}

		return conn.Node.Executor(agentrpc.ExecutorContainerd).GetUnavailable(), true
	}

	testkit.Eventually(t, 5*time.Second, "box1 reporting containerd unavailable", func() bool {
		got, ok := reason()

		return ok && got == "containerd does not answer"
	})

	if status, body := health(t, a); status != http.StatusServiceUnavailable || !strings.Contains(body, "containerd does not answer") {
		t.Errorf("health = %d %s, want 503 naming containerd's error", status, body)
	}

	// Answering again; a submission changes the node, so it reports at once
	fake.Down(nil)

	conn, _ := conns.Get("box1")
	req := &agentrpc.SubmitRequest{ExecutionId: "w1", Workload: &agentrpc.Workload{
		Image: "alpine:3.20", Resources: &agentrpc.Resources{Cpu: 100, Memory: 64}, Executor: agentrpc.ExecutorContainerd,
	}}

	if _, err := conn.Executions.Submit(t.Context(), req); err != nil {
		t.Fatalf("Submit() = %v", err)
	}

	testkit.Eventually(t, 5*time.Second, "box1 reporting containerd available", func() bool {
		got, ok := reason()

		return ok && got == ""
	})

	if status, body := health(t, a); status != http.StatusOK || strings.TrimSpace(body) != `{"Unavailable":{}}` {
		t.Errorf("health = %d %s, want 200 naming nothing", status, body)
	}
}

// health is a's answer to GET /v1/health: its status and body.
func health(t *testing.T, a *agent.Agent) (int, string) {
	t.Helper()

	rec := httptest.NewRecorder()
	a.Health(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/health", nil))

	return rec.Code, rec.Body.String()
}

// serveAgents serves agents on a free loopback port until stop is called or
// the test ends. It returns the nodes connected there, the address, and stop.
func serveAgents(t *testing.T) (*nodes.Conns, string, context.CancelFunc) {
	t.Helper()

	ctx, stop := context.WithCancel(t.Context())

	var lc net.ListenConfig

	listener, err := lc.Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() = %v", err)
	}

	conns := nodes.New(nil)

	go func() { _ = conns.Serve(ctx, listener, nil) }()

	return conns, listener.Addr().String(), stop
}
