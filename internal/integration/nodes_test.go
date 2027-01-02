//go:build integration

// -------------------------------------------------------------------------------
// Agent Nodes
//
// Author: Alex Freidah
//
// A server on the shared store with a containerd provider, and real agents
// with fake executors joining it. An execution a dead server left on a node
// is lost while the node is away, still charged and unreleased, and resolves
// once it returns; a node returning with workloads nothing needs any more is
// told to release them; a drained node's workload is stopped and its job
// runs on another node.
// -------------------------------------------------------------------------------

package integration

import (
	"context"
	"testing"
	"time"

	"github.com/afreidah/vagabond/internal/agent"
	"github.com/afreidah/vagabond/internal/agent/agenttest"
	"github.com/afreidah/vagabond/internal/agent/executor/executortest"
	"github.com/afreidah/vagabond/internal/agent/fingerprint"
	"github.com/afreidah/vagabond/internal/agentrpc"
	"github.com/afreidah/vagabond/internal/api"
	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/nodes"
	"github.com/afreidah/vagabond/internal/registry"
	"github.com/afreidah/vagabond/internal/server"
	"github.com/afreidah/vagabond/internal/state/postgres/pgtest"
	"github.com/afreidah/vagabond/internal/testkit"
)

// -------------------------------------------------------------------------
// FIXTURES
// -------------------------------------------------------------------------

// nodeProvider is made of the agents that join pool homelab, with a runtime
// pool large enough never to refuse.
const nodeProvider = `
provider "homelab" {
  type = "containerd"

  pool "runtime" {
    meter  = "seconds"
    limit  = 100000
    period = "monthly"
  }
}
`

// drainJob runs one task on any homelab node, allowed a second attempt on
// another a second after the first ends without an answer.
const drainJob = `
job "drained" {
  type = "batch"

  task "build" {
    driver = "container"

    config {
      image = "alpine:3.20"
    }

    retry {
      attempts = 2
      reroute  = true

      backoff {
        initial = "1s"
      }
    }
  }
}
`

// newNodeHarness is a harness on the pools cfg declares, whose servers serve
// agents on a port of their own, into the one node set the pools are made of,
// and the server option sharing that set.
func newNodeHarness(t *testing.T, cfg string) (*harness, server.Option) {
	t.Helper()

	conns := nodes.New(nil)
	h := &harness{
		t:        t,
		registry: providers(t, cfg, registry.WithNodes(conns)),
		store:    pgtest.Open(t, pgtest.Postgres()),
		agents:   testkit.Loopback(t),
	}

	return h, server.WithNodes(conns)
}

// join runs an agent named name in pool against the harness's agent port,
// over exec, until the test ends.
func (h *harness) join(pool, name string, exec *executortest.Fake) {
	h.t.Helper()

	agenttest.Run(h.t, &agent.Config{Servers: []string{h.agents.Addr().String()}, Pool: pool, Name: name},
		fingerprint.Node{Architecture: "amd64", CPU: 4000, Memory: 8192}, exec)
}

// -------------------------------------------------------------------------
// TESTS
// -------------------------------------------------------------------------

// An execution left on a node that is away when its dispatch is resumed is
// lost, keeping its charge and its record unreleased however long the node
// stays away; once the node returns it finishes, is settled at what it ran,
// and is released from the node.
func TestNodes_LostWhileAwayResolvesOnReturn(t *testing.T) {
	h, withNodes := newNodeHarness(t, nodeProvider)

	id := testkit.NewID(t)
	exec := &executortest.Fake{Finish: true, Output: "done\n"}
	_ = exec.Submit(t.Context(), id.String(), &agentrpc.Workload{Resources: &agentrpc.Resources{Cpu: 1000, Memory: 512}})

	h.seed(id, "homelab", "box1", time.Now().Add(-time.Hour))
	h.serve(server.WithOwner("server-a"), withNodes)

	testkit.Eventually(t, runTimeout, "the execution to be lost", func() bool {
		rec, err := h.store.Get(t.Context(), id)

		return err == nil && rec.State == execution.StateLost
	})

	if rec, _ := h.store.Get(t.Context(), id); !rec.Released.IsZero() || h.used("homelab", "runtime") != reserved {
		t.Fatalf("lost execution = %+v with %d used; want unreleased and still charged %d",
			rec, h.used("homelab", "runtime"), reserved)
	}

	h.join("homelab", "box1", exec)

	// The dispatch answered lost; the execution resolves in the background
	testkit.Eventually(t, runTimeout, "the execution to finish and be released", func() bool {
		rec, err := h.store.Get(t.Context(), id)

		return err == nil && rec.State == execution.StateSucceeded && !rec.Released.IsZero()
	})

	testkit.Eventually(t, runTimeout, "the workload to be released", func() bool { return exec.Workload(id.String()) == nil })

	// The fake reports one second.
	if got := h.used("homelab", "runtime"); got != second {
		t.Errorf("runtime used = %d, want the settled %d", got, second)
	}
}

// A node returning with the workload of an execution already released, and
// one no execution was ever recorded for, is told to release both, and keeps
// the workload of a live one.
func TestNodes_ReturningNodeReleasesWhatNothingNeeds(t *testing.T) {
	h, withNodes := newNodeHarness(t, nodeProvider)

	live, released, unrecorded := testkit.NewID(t), testkit.NewID(t), testkit.NewID(t)

	// Leased to a live owner far ahead, so the server leaves the dispatch be.
	h.seed(live, "homelab", "box1", time.Now().Add(time.Hour))
	d := h.seed(released, "homelab", "box1", time.Now().Add(time.Hour))

	rec, err := h.store.Get(t.Context(), released)
	if err != nil {
		t.Fatalf("Get() = %v", err)
	}

	rec.Released = time.Now()
	if err := h.store.Save(t.Context(), rec, execution.Lease{Owner: "cli:dead:1", Epoch: 1}); err != nil {
		t.Fatalf("Save() = %v", err)
	}

	exec := &executortest.Fake{}
	for _, id := range []execution.ID{live, released, unrecorded} {
		_ = exec.Submit(t.Context(), id.String(), &agentrpc.Workload{})
	}

	h.serve(withNodes)
	h.join("homelab", "box1", exec)

	testkit.Eventually(t, runTimeout, "the unneeded workloads to be released", func() bool {
		return exec.Workload(released.String()) == nil && exec.Workload(unrecorded.String()) == nil
	})

	if exec.Workload(live.String()) == nil {
		t.Errorf("the workload of %s, still live under dispatch %s, was released", live, d)
	}
}

// A node drained with no time to finish has its running workload cancelled on
// its next report, and the job's next attempt runs on another node in the
// pool, where it finishes.
func TestNodes_DrainMovesWorkElsewhere(t *testing.T) {
	ctx := context.Background()
	h, withNodes := newNodeHarness(t, nodeProvider)
	client := h.serve(withNodes)

	// Tied on room, the nodes rank by name, so box1, whose workloads run until stopped, goes first
	h.join("homelab", "box1", &executortest.Fake{})
	h.join("homelab", "box2", &executortest.Fake{Finish: true})

	testkit.Eventually(t, runTimeout, "both nodes to join", func() bool {
		listed, err := client.Nodes(ctx)

		return err == nil && len(listed) == 2
	})

	started, err := client.Run(ctx, "", api.RunRequest{Source: drainJob})
	if err != nil {
		t.Fatalf("Run() = %v", err)
	}

	testkit.Eventually(t, runTimeout, "the first attempt to run on box1", func() bool {
		d := dispatchStatus(t, client, started.DispatchID)

		return len(d.Executions) == 1 && d.Executions[0].Node == "box1" &&
			d.Executions[0].State == string(execution.StateRunning)
	})

	if _, err := client.DrainNode(ctx, "box1", 0); err != nil {
		t.Fatalf("DrainNode() = %v", err)
	}

	d := await(t, client, started.DispatchID)
	if d.State != string(execution.DispatchSucceeded) || len(d.Executions) != 2 {
		t.Fatalf("dispatch = %+v, want it succeeded on a second attempt", d)
	}

	first, second := d.Executions[0], d.Executions[1]
	if first.Node != "box1" || first.State != string(execution.StateCancelled) ||
		second.Node != "box2" || second.State != string(execution.StateSucceeded) {
		t.Errorf("attempts = %+v then %+v, want box1 cancelled then box2 succeeded", first, second)
	}
}
