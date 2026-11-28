// -------------------------------------------------------------------------------
// Pool End-to-End Test
//
// Author: Alex Freidah
//
// A server with a pool provider and an agent that joins it: a job run over the
// API is admitted to the pool, placed on the node, and finishes there.
// -------------------------------------------------------------------------------

package server

import (
	"net/http"
	"testing"

	"github.com/afreidah/vagabond/internal/api"
	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/nodes"
	"github.com/afreidah/vagabond/internal/registry"
	"github.com/afreidah/vagabond/internal/state/memory"
	"github.com/afreidah/vagabond/internal/testkit"
)

// poolJob runs a container on the homelab pool.
const poolJob = `
job "local" {
  type = "batch"

  routing {
    providers = ["homelab"]
  }

  task "build" {
    driver = "container"

    config {
      image = "alpine:3.20"
    }
  }
}
`

// A job routed to a pool runs on the node that joined it, and records which
// node that was.
func TestPool_RunsAJobOnANode(t *testing.T) {
	// The pool and the server share one set of nodes, as vagabond server wires it.
	conns := nodes.New(nil)

	reg, led := configured(t, `provider "homelab" { type = "containerd" }`, registry.WithNodes(conns))
	srv := New(reg, led, memory.NewExecutions(), memory.NewJobs(), memory.NewProviders(), nil, WithNodes(conns))

	agents := serveOn(t, srv, testkit.Loopback(t))
	agents.connect(t, "box1", finishing())
	agents.node(t, "box1")

	h := &harness{url: agents.api}

	var started api.DispatchResponse
	if status := h.call(t, http.MethodPost, "/v1/jobs/run", api.RunRequest{Source: poolJob}, &started); status != http.StatusOK {
		t.Fatalf("run status = %d", status)
	}

	e := h.awaitExecution(t, started.DispatchID, string(execution.StateSucceeded))
	if e.Provider != "homelab" || e.Node != "box1" {
		t.Errorf("execution ran on %s/%s, want homelab/box1", e.Provider, e.Node)
	}
}
