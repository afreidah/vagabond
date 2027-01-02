//go:build integration

// -------------------------------------------------------------------------------
// Clustered Servers
//
// Author: Alex Freidah
//
// Two servers on the shared store, joined to each other, each with its own
// agent listener, and a real agent with a fake executor on the first. A run
// sent to the second server is placed on the first server's node and its
// output read back. A service registered through the second server answers
// through its proxy. An event written through one server reaches a stream on
// the other at once. When the first server stops, the agent moves to the
// second, which takes the run over and records how it ended.
// -------------------------------------------------------------------------------

package integration

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/afreidah/vagabond/internal/agent"
	"github.com/afreidah/vagabond/internal/agent/agenttest"
	"github.com/afreidah/vagabond/internal/agent/executor/executortest"
	"github.com/afreidah/vagabond/internal/agent/fingerprint"
	"github.com/afreidah/vagabond/internal/api"
	"github.com/afreidah/vagabond/internal/cli"
	"github.com/afreidah/vagabond/internal/events"
	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/nodes"
	"github.com/afreidah/vagabond/internal/registry"
	"github.com/afreidah/vagabond/internal/server"
	"github.com/afreidah/vagabond/internal/state/postgres"
	"github.com/afreidah/vagabond/internal/state/postgres/pgtest"
	"github.com/afreidah/vagabond/internal/testkit"
)

// -------------------------------------------------------------------------
// FIXTURES
// -------------------------------------------------------------------------

// poolJob runs one task on any homelab node, with no second attempt.
const poolJob = `
job "built" {
  type = "batch"

  task "build" {
    driver = "container"

    config {
      image = "alpine:3.20"
    }
  }
}
`

// newCluster builds servers a and b on one database, with the pools cfg
// declares. Each has its own nodes, agent listener and peer listener, and
// both join the same list, so each server also dials itself once. b serves
// the proxy. Leases are short, so a stopped server's runs are taken over in
// seconds. The CLI points at b.
//
// A stopped server's runs keep going in this process, where a real server's
// would die with it. So stopping a cuts its database connections first, and
// its runs can neither renew their leases nor write.
func newCluster(t *testing.T, cfg string) (a, b *harness, clientA, clientB *api.Client) {
	t.Helper()

	member := func(store *postgres.Store) (*harness, server.Option) {
		conns := nodes.New(nil)

		return &harness{
			t: t, registry: providers(t, cfg, registry.WithNodes(conns)), store: store,
			agents: testkit.Loopback(t), peers: testkit.Loopback(t),
		}, server.WithNodes(conns)
	}

	cut := pgtest.NewProxy(t, pgtest.Postgres())

	a, withA := member(cut.Open(t, pgtest.Postgres()))
	b, withB := member(pgtest.Open(t, pgtest.Postgres()))
	b.proxy = testkit.Loopback(t)

	a.cluster = []string{a.peers.Addr().String(), b.peers.Addr().String()}
	b.cluster = a.cluster

	leases := server.WithLeases(outageLease, outageRenew, outageClaim)
	clientA, clientB = a.serve(server.WithOwner("server-a"), withA, leases), b.serve(server.WithOwner("server-b"), withB, leases)

	stop := a.stop
	a.stop = func() { cut.Cut(); stop() }

	return a, b, clientA, clientB
}

// listedOn reports whether client lists node as connected to server.
func listedOn(t *testing.T, client *api.Client, node, server string) bool {
	t.Helper()

	listed, err := client.Nodes(context.Background())
	if err != nil {
		return false
	}

	for _, n := range listed {
		if n.Name == node {
			return n.Server == server
		}
	}

	return false
}

// -------------------------------------------------------------------------
// TESTS
// -------------------------------------------------------------------------

// Both servers list box1 as server-a's. A run sent to server-b is placed on
// it through server-a, finishes, and its output reads back through server-b.
func TestCluster_RunsOnAnotherServersNode(t *testing.T) {
	ctx := context.Background()
	a, _, clientA, clientB := newCluster(t, nodeProvider)

	a.join("homelab", "box1", &executortest.Fake{Finish: true, Output: "done\n"})

	testkit.Eventually(t, runTimeout, "both servers to list box1 as server-a's", func() bool {
		return listedOn(t, clientA, "box1", "server-a") && listedOn(t, clientB, "box1", "server-a")
	})

	started, err := clientB.Run(ctx, "", api.RunRequest{Source: poolJob})
	if err != nil {
		t.Fatalf("Run() = %v", err)
	}

	d := await(t, clientB, started.DispatchID)
	if d.State != string(execution.DispatchSucceeded) || len(d.Executions) != 1 || d.Executions[0].Node != "box1" {
		t.Fatalf("dispatch = %+v, want it succeeded on box1", d)
	}

	var output strings.Builder
	if err := clientB.Logs(ctx, d.Executions[0].ID, 0, &execution.PlacedWriter{Writer: &output}); err != nil ||
		output.String() != "done\n" {
		t.Errorf("Logs() = %q, %v; want the node's output", output.String(), err)
	}
}

// A service registered through server-b is placed on server-a's node and
// answers through server-b's proxy, its requests passed on by server-a.
func TestCluster_ServiceAnswersThroughTheOtherServersProxy(t *testing.T) {
	a, b, _, clientB := newCluster(t, `provider "homelab" { type = "containerd" }`)

	a.join("homelab", "box1", &executortest.Fake{Host: "127.0.0.1"})

	testkit.Eventually(t, runTimeout, "server-b to list box1", func() bool {
		return listedOn(t, clientB, "box1", "server-a")
	})

	file := testkit.JobFile(t, fmt.Sprintf(webService, backend(t), ""))

	if code, stdout, stderr := run("job", "register", file); code != cli.ExitSuccess {
		t.Fatalf("job register: exit %d\n%s%s", code, stdout, stderr)
	}

	testkit.Eventually(t, runTimeout, "the service to answer through server-b", func() bool {
		return b.request(webHost) == http.StatusOK
	})
}

// A job registered through server-b reaches an event stream open on server-a
// within 5 seconds, well before the stream's own read every 10 seconds,
// because server-b pushes its events to server-a over the connection between
// them.
func TestCluster_EventsReachTheOtherServerAtOnce(t *testing.T) {
	ctx := context.Background()
	_, b, clientA, clientB := newCluster(t, nodeProvider)

	// server-a listing a node of server-b's shows server-a is watching server-b
	b.join("homelab", "box1", &executortest.Fake{})

	testkit.Eventually(t, runTimeout, "server-a to list box1 as server-b's", func() bool {
		return listedOn(t, clientA, "box1", "server-b")
	})

	stream, err := clientA.OpenEvents(ctx, "", api.EventFilter{Topics: []string{"job"}, Index: -1})
	if err != nil {
		t.Fatalf("OpenEvents() = %v", err)
	}

	defer func() { _ = stream.Close() }()

	got := make(chan *api.Event, 1)
	go func() {
		e, _ := stream.Next()
		got <- e
	}()

	if _, err := clientB.Register(ctx, "", poolJob); err != nil {
		t.Fatalf("Register() = %v", err)
	}

	select {
	case e := <-got:
		if e == nil || e.Key != "built" || e.State != events.Registered {
			t.Errorf("first event on server-a = %+v, want job built registered", e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server-a's stream heard nothing within 5 seconds of the register on server-b")
	}
}

// box1's agent knows both servers. When server-a stops mid-run, the agent
// moves to server-b, which takes the run over once its lease lapses. The
// execution ends with the result the node reports. If server-b takes the run
// before the agent arrives, the execution is lost until then, and the
// dispatch may have answered already.
func TestCluster_AgentMovesWhenItsServerStops(t *testing.T) {
	ctx := context.Background()
	a, b, clientA, clientB := newCluster(t, nodeProvider)

	exec := &executortest.Fake{Output: "done\n"}
	agenttest.Run(t,
		&agent.Config{Servers: []string{a.agents.Addr().String(), b.agents.Addr().String()}, Pool: "homelab", Name: "box1"},
		fingerprint.Node{Architecture: "amd64", CPU: 4000, Memory: 8192}, exec)

	testkit.Eventually(t, runTimeout, "box1 on server-a", func() bool { return listedOn(t, clientA, "box1", "server-a") })

	started, err := clientA.Run(ctx, "", api.RunRequest{Source: poolJob})
	if err != nil {
		t.Fatalf("Run() = %v", err)
	}

	var id execution.ID

	testkit.Eventually(t, runTimeout, "the run to start on box1", func() bool {
		d := dispatchStatus(t, clientA, started.DispatchID)
		if len(d.Executions) != 1 || d.Executions[0].State != string(execution.StateRunning) {
			return false
		}

		id, err = execution.ParseID(d.Executions[0].ID)

		return err == nil
	})

	a.stop()

	testkit.Eventually(t, runTimeout, "box1 to move to server-b", func() bool { return listedOn(t, clientB, "box1", "server-b") })

	exec.Succeed()

	testkit.Eventually(t, runTimeout, "the run to end succeeded and be released", func() bool {
		rec, err := b.store.Get(ctx, id)

		return err == nil && rec.State == execution.StateSucceeded && !rec.Released.IsZero()
	})

	if stored := b.done(started.DispatchID); stored.Owner != "server-b" {
		t.Errorf("dispatch owner = %q, want server-b", stored.Owner)
	}

	if err := clientB.Logs(ctx, id.String(), 0, &execution.PlacedWriter{Writer: io.Discard}); err != nil {
		t.Errorf("Logs() = %v", err)
	}
}
