//go:build integration

// -------------------------------------------------------------------------------
// Services
//
// Author: Alex Freidah
//
// A server on the shared store with the proxy and agent pools, and real agents
// with fake executors whose instances are an HTTP server the test runs. A
// service is planned, registered, replaced and stopped through the CLI, its
// deployments kept in Postgres; a pool whose requests allowance is spent
// takes no requests, and the next one answers them.
// -------------------------------------------------------------------------------

package integration

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/afreidah/vagabond/internal/agent/executor/executortest"
	"github.com/afreidah/vagabond/internal/api"
	"github.com/afreidah/vagabond/internal/cli"
	"github.com/afreidah/vagabond/internal/testkit"
)

// -------------------------------------------------------------------------
// FIXTURES
// -------------------------------------------------------------------------

// webService is a public service listening on a port to fill in, with one
// more line of its service block to fill in.
const webService = `
job "web" {
  type = "service"

  task "web" {
    driver = "container"

    config {
      image = "busybox:1.36"
    }

    service {
      port   = %d
      access = "public"
      %s
    }
  }
}
`

// webHost is the name the proxy answers webService at.
const webHost = "web.default." + proxyDomain

// newServiceHarness is a node harness on the pools cfg declares, serving the
// proxy, and what starts a server on it, so a test seeds usage first.
func newServiceHarness(t *testing.T, cfg string) (*harness, func() *api.Client) {
	t.Helper()

	h, withNodes := newNodeHarness(t, cfg)
	h.proxy = testkit.Loopback(t)

	return h, func() *api.Client { return h.serve(withNodes) }
}

// backend serves "answered" to every request until the test ends, and returns
// the port it listens on.
func backend(t *testing.T) int {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "answered")
	}))
	t.Cleanup(srv.Close)

	return srv.Listener.Addr().(*net.TCPAddr).Port
}

// request sends a request to host through the harness's proxy and returns the
// status of the answer.
func (h *harness) request(host string) int {
	h.t.Helper()

	status, _ := testkit.Through(h.t, "http://"+h.proxy.Addr().String(), host, nil, "")

	return status
}

// deployments reads the web service's deployments as its status lists them.
func deployments(t *testing.T, client *api.Client) []api.Deployment {
	t.Helper()

	status, err := client.JobStatus(context.Background(), "", "web")
	if err != nil {
		t.Fatalf("JobStatus() = %v", err)
	}

	return status.Deployments
}

// -------------------------------------------------------------------------
// TESTS
// -------------------------------------------------------------------------

// A service planned and registered through the CLI is deployed to the pool
// and answers through the proxy. Registering a changed file replaces the
// deployment with the new version's, which answers too. Stopping it removes
// its deployments, its hostname stops answering, and its instance is
// cancelled and released from the node.
func TestServices_RegisterReplaceStop(t *testing.T) {
	h, serve := newServiceHarness(t, `provider "homelab" { type = "containerd" }`)
	client := serve()

	exec := &executortest.Fake{Host: "127.0.0.1"}
	h.join("homelab", "box1", exec)

	port := backend(t)
	first := testkit.JobFile(t, fmt.Sprintf(webService, port, ""))

	if code, stdout, stderr := run("job", "plan", first); code != cli.ExitSuccess || !strings.Contains(stdout, "Deploys to: homelab") {
		t.Fatalf("job plan: exit %d\n%s%s", code, stdout, stderr)
	}

	if code, stdout, stderr := run("job", "register", first); code != cli.ExitSuccess {
		t.Fatalf("job register: exit %d\n%s%s", code, stdout, stderr)
	}

	testkit.Eventually(t, runTimeout, "the service to answer", func() bool { return h.request(webHost) == http.StatusOK })

	// A changed file is a new version, which takes the provider's deployment over
	second := testkit.JobFile(t, fmt.Sprintf(webService, port, "concurrency = 10"))

	if code, stdout, stderr := run("job", "register", second); code != cli.ExitSuccess {
		t.Fatalf("job register of the change: exit %d\n%s%s", code, stdout, stderr)
	}

	testkit.Eventually(t, runTimeout, "version 2 alone to be deployed", func() bool {
		d := deployments(t, client)

		return len(d) == 1 && d[0].Version == 2 && d[0].State == "ready"
	})

	if status := h.request(webHost); status != http.StatusOK {
		t.Fatalf("request to version 2 = %d, want 200", status)
	}

	if code, stdout, stderr := run("job", "stop", "web"); code != cli.ExitSuccess {
		t.Fatalf("job stop: exit %d\n%s%s", code, stdout, stderr)
	}

	testkit.Eventually(t, runTimeout, "the deployments to be removed", func() bool { return len(deployments(t, client)) == 0 })

	if _, stdout, _ := run("job", "status", "web"); !strings.Contains(stdout, "Deployments\nNo deployments.") {
		t.Errorf("job status after the stop:\n%s", stdout)
	}

	testkit.Eventually(t, runTimeout, "the hostname to stop answering", func() bool { return h.request(webHost) == http.StatusNotFound })

	testkit.Eventually(t, runTimeout, "the instance to be released", func() bool {
		held, _ := exec.Held(context.Background())

		return len(held) == 0
	})
}

// A pool whose requests allowance is spent takes no requests, though its tier
// ranks it first: the plan sends them first to the next pool, and that pool's
// instance answers.
func TestServices_FullRequestsPoolSendsRequestsOn(t *testing.T) {
	h, serve := newServiceHarness(t, `
provider "homelab" {
  type = "containerd"

  pool "requests" {
    meter  = "requests"
    limit  = 100
    period = "monthly"
  }
}

provider "spare" {
  type = "containerd"
  tier = 1
}
`)

	h.spend("homelab", "requests", 100, 100)

	client := serve()

	h.join("homelab", "box1", &executortest.Fake{Host: "127.0.0.1"})
	h.join("spare", "box2", &executortest.Fake{Host: "127.0.0.1"})

	path := testkit.JobFile(t, fmt.Sprintf(webService, backend(t), ""))

	if code, stdout, stderr := run("job", "plan", path); code != cli.ExitSuccess ||
		!strings.Contains(stdout, "Requests go first to: spare") {
		t.Fatalf("job plan: exit %d\n%s%s", code, stdout, stderr)
	}

	if code, stdout, stderr := run("job", "register", path); code != cli.ExitSuccess {
		t.Fatalf("job register: exit %d\n%s%s", code, stdout, stderr)
	}

	testkit.Eventually(t, runTimeout, "the service to answer", func() bool { return h.request(webHost) == http.StatusOK })

	// The instance that answered is spare's, once its node reports it
	testkit.Eventually(t, runTimeout, "the instance on spare alone", func() bool {
		instances := map[string]int{}
		for _, d := range deployments(t, client) {
			instances[d.Provider] = d.Instances
		}

		return instances["spare"] == 1 && instances["homelab"] == 0
	})
}
