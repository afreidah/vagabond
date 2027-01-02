// -------------------------------------------------------------------------------
// Pool End-to-End Test
//
// Author: Alex Freidah
//
// A server with a pool provider and an agent that joins it: a job run over the
// API is admitted to the pool, placed on the node, and finishes there, and a
// payload dispatched with a registered job reaches the node as the file its
// template writes.
// -------------------------------------------------------------------------------

package server

import (
	"bytes"
	"net/http"
	"testing"

	"github.com/afreidah/vagabond/internal/agent/executor/executortest"
	"github.com/afreidah/vagabond/internal/agentrpc"
	"github.com/afreidah/vagabond/internal/api"
	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/nodes"
	"github.com/afreidah/vagabond/internal/registry"
	"github.com/afreidah/vagabond/internal/testkit"
)

// -------------------------------------------------------------------------
// FIXTURES
// -------------------------------------------------------------------------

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

// patchJob requires a payload, which its template writes to a file.
const patchJob = `
job "patch" {
  parameterized {
    payload = "required"
  }

  task "apply" {
    driver = "container"

    config {
      image = "alpine:3.20"
    }

    template {
      destination = "local/change.patch"
      data        = "{{ payload }}"
    }
  }
}
`

// onPool is a server with the homelab pool, joined by an agent named box1
// running exec, and a harness calling its API.
func onPool(t *testing.T, exec *executortest.Fake) *harness {
	t.Helper()

	// The pool and the server share one set of nodes, as vagabond server wires it.
	conns := nodes.New(nil)

	reg, led := configured(t, `provider "homelab" { type = "containerd" }`, registry.WithNodes(conns))
	srv := New(reg, led, memoryStores(), nil, WithNodes(conns))

	agents := serveOn(t, srv, testkit.Loopback(t))
	agents.connect(t, "box1", exec)
	agents.node(t, "box1")

	return &harness{url: agents.api}
}

// -------------------------------------------------------------------------
// POOL
// -------------------------------------------------------------------------

// A job routed to a pool runs on the node that joined it, and records which
// node that was.
func TestPool_RunsAJobOnANode(t *testing.T) {
	h := onPool(t, finishing())

	var started api.DispatchResponse
	if status := h.call(t, http.MethodPost, "/v1/jobs/run", api.RunRequest{Source: poolJob}, &started); status != http.StatusOK {
		t.Fatalf("run status = %d", status)
	}

	e := h.awaitExecution(t, started.DispatchID, string(execution.StateSucceeded))
	if e.Provider != "homelab" || e.Node != "box1" {
		t.Errorf("execution ran on %s/%s, want homelab/box1", e.Provider, e.Node)
	}
}

// A payload dispatched with a registered job reaches the node whole, as the
// file the job's template writes.
func TestPool_PayloadReachesTheNode(t *testing.T) {
	exec := finishing()

	// Read while the node holds the workload, since releasing it forgets it
	submitted := make(chan []*agentrpc.File, 1)
	exec.Started = func(id string) { submitted <- exec.Workload(id).GetFiles() }

	h := onPool(t, exec)

	if status := h.call(t, http.MethodPost, "/v1/jobs", api.RegisterRequest{Source: patchJob}, nil); status != http.StatusOK {
		t.Fatalf("register status = %d", status)
	}

	sent := []byte("--- a/main.go\n+++ b/main.go\n")

	var started api.DispatchResponse
	if status := h.call(t, http.MethodPost, "/v1/job/patch/dispatch", api.DispatchRequest{Payload: sent}, &started); status != http.StatusOK {
		t.Fatalf("dispatch status = %d", status)
	}

	h.awaitExecution(t, started.DispatchID, string(execution.StateSucceeded))

	var files []*agentrpc.File
	select {
	case files = <-submitted:
	default:
		t.Fatal("the job succeeded without its workload reaching the node")
	}

	if len(files) != 1 || files[0].GetPath() != "local/change.patch" || !bytes.Equal(files[0].GetContent(), sent) {
		t.Errorf("the node was sent files %v, want the payload at local/change.patch", files)
	}
}
