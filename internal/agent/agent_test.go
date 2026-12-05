// -------------------------------------------------------------------------------
// Agent Tests
//
// Author: Alex Freidah
//
// The agent counts each session with its server that could not be opened,
// and reads connected while it holds one.
// -------------------------------------------------------------------------------

package agent_test

import (
	"context"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/afreidah/vagabond/internal/agent"
	"github.com/afreidah/vagabond/internal/agent/executor/executortest"
	"github.com/afreidah/vagabond/internal/agent/fingerprint"
	"github.com/afreidah/vagabond/internal/nodes"
	"github.com/afreidah/vagabond/internal/telemetry"
	"github.com/afreidah/vagabond/internal/testkit"
)

// An agent dialing a server that is not there counts the failure, then reads
// connected once the server comes up and it registers.
func TestRun_ConnectionMetrics(t *testing.T) {
	tel := telemetry.Of(slog.New(slog.DiscardHandler), nil)
	addr := testkit.FreeAddress(t)

	a, err := agent.New(t.Context(), &agent.Config{Server: addr, Pool: "lab", Name: "box1"},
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
