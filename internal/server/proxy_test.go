// -------------------------------------------------------------------------------
// Service Proxy End-to-End Test
//
// Author: Alex Freidah
//
// A server with a pool provider, an agent that joins it, and the proxy: a
// service registered over the API is deployed to the pool, and a request at
// one of its hostnames starts an instance and is answered through a tunnel,
// the caller's token checked and kept from the instance.
// -------------------------------------------------------------------------------

package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"

	"github.com/afreidah/vagabond/internal/agent"
	"github.com/afreidah/vagabond/internal/agent/agenttest"
	"github.com/afreidah/vagabond/internal/agent/executor/executortest"
	"github.com/afreidah/vagabond/internal/agent/fingerprint"
	"github.com/afreidah/vagabond/internal/api"
	"github.com/afreidah/vagabond/internal/deployment"
	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/identity"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/nodes"
	"github.com/afreidah/vagabond/internal/registry"
	"github.com/afreidah/vagabond/internal/testkit"
)

// namedService is a service on the homelab pool listening on a port to fill
// in, answering at one hostname of its own too.
const namedService = `
job "web" {
  type = "service"

  routing {
    providers = ["homelab"]
  }

  task "web" {
    driver = "container"

    config {
      image = "busybox:1.36"
    }

    service {
      port      = %d
      hostnames = ["www.example.test"]
    }
  }
}
`

// serveProxy serves srv's proxy on a free loopback port, naming services
// under svc.test, until the test ends, and returns its URL.
func serveProxy(t *testing.T, srv *Server) string {
	t.Helper()

	listener := testkit.Loopback(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})

	go func() {
		defer close(done)
		_ = srv.ServeProxy(ctx, listener, "svc.test", nil)
	}()

	t.Cleanup(func() {
		cancel()
		<-done
	})

	return "http://" + listener.Addr().String()
}

// A registered service is deployed to the pool and answers at its own name
// and the hostname it declares, to a caller with read on its namespace only,
// and the instance never sees the token; a host no service has is not found.
// The job's status shows the deployment and its instance, and the service
// can be neither run nor dispatched.
func TestProxy_ServesThroughAPool(t *testing.T) {
	conns := nodes.New(nil)

	reg, led := configured(t, `provider "homelab" { type = "containerd" }`, registry.WithNodes(conns))
	srv := New(reg, led, memoryStores(), nil,
		WithNodes(conns), WithTokens(
			Token{Name: "admin", Secret: "admin-secret", Management: true},
			Token{Name: "reader", Secret: "reader-secret", Namespaces: map[string]Access{job.DefaultNamespace: Read}},
			Token{Name: "elsewhere", Secret: "other-secret", Namespaces: map[string]Access{"other": Read}},
		))

	agents := serveOn(t, srv, testkit.Loopback(t))
	agents.connect(t, "box1", &executortest.Fake{Host: "127.0.0.1"})
	agents.node(t, "box1")

	var leaked atomic.Bool

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked.Store(leaked.Load() || r.Header.Get(api.TokenHeader) != "")
		_, _ = io.WriteString(w, "hello from "+r.Host) //nolint:gosec // the test reads its own echo
	}))
	t.Cleanup(backend.Close)

	source := fmt.Sprintf(namedService, backend.Listener.Addr().(*net.TCPAddr).Port)

	h := (&harness{url: agents.api}).as("admin-secret")
	if status := h.call(t, http.MethodPost, "/v1/jobs", api.RegisterRequest{Source: source}, nil); status != http.StatusOK {
		t.Fatalf("register status = %d", status)
	}

	if err := srv.deploy(t.Context()); err != nil {
		t.Fatalf("deploy() = %v", err)
	}

	proxyURL := serveProxy(t, srv)

	tests := []struct {
		name, host, token string
		status            int
		body              string
	}{
		{"unknown host", "nothing.default.svc.test", "reader-secret", http.StatusNotFound, ""},
		{"no token", "web.default.svc.test", "", http.StatusUnauthorized, ""},
		{"no read on the namespace", "web.default.svc.test", "other-secret", http.StatusForbidden, ""},
		{"its own name", "web.default.svc.test", "reader-secret", http.StatusOK, "hello from web.default.svc.test"},
		{"its declared hostname", "WWW.Example.Test", "reader-secret", http.StatusOK, "hello from WWW.Example.Test"},
	}

	for _, tt := range tests {
		status, body := testkit.Through(t, proxyURL, tt.host, http.Header{api.TokenHeader: {tt.token}}, "")
		if status != tt.status || (tt.body != "" && body != tt.body) {
			t.Errorf("%s: POST = %d %q, want %d %q", tt.name, status, body, tt.status, tt.body)
		}
	}

	if leaked.Load() {
		t.Error("the instance saw the caller's token")
	}

	// The job's status shows the deployment, and the instance once its node reports it
	testkit.Eventually(t, 5*time.Second, "the instance in the job's status", func() bool {
		var status api.JobStatus

		h.call(t, http.MethodGet, "/v1/job/web", nil, &status)

		return status.Service && len(status.Deployments) == 1 && status.Deployments[0].Provider == "homelab" &&
			status.Deployments[0].State == "ready" && status.Deployments[0].Instances == 1
	})

	// A service is deployed, so neither running its file nor dispatching it starts anything
	for path, body := range map[string]any{
		"/v1/jobs/run": api.RunRequest{Source: source}, "/v1/job/web/dispatch": api.DispatchRequest{},
	} {
		var resp api.Error

		if status := h.call(t, http.MethodPost, path, body, &resp); status != http.StatusBadRequest ||
			!strings.Contains(resp.Error, "is a service") {
			t.Errorf("POST %s = %d %q, want 400 saying it is a service", path, status, resp.Error)
		}
	}
}

// A ready deployment the proxy cannot route, here on a provider that hosts no
// services, leaves the service answering through its other providers.
func TestProxy_AnswersBesideAnUnroutableDeployment(t *testing.T) {
	conns := nodes.New(nil)

	reg, led := configured(t, `
provider "homelab" {
  type = "containerd"
}

provider "box" {
  type = "fake-container"
}
`, registry.WithNodes(conns))
	stores := memoryStores()
	deployments := stores.Deployments
	srv := New(reg, led, stores, nil, WithNodes(conns))

	agents := serveOn(t, srv, testkit.Loopback(t))
	agents.connect(t, "box1", &executortest.Fake{Host: "127.0.0.1"})
	agents.node(t, "box1")

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "answered")
	}))
	t.Cleanup(backend.Close)

	source := fmt.Sprintf(publicService, "web", `"homelab", "box"`, backend.Listener.Addr().(*net.TCPAddr).Port)
	h := &harness{url: agents.api}

	if status := h.call(t, http.MethodPost, "/v1/jobs", api.RegisterRequest{Source: source}, nil); status != http.StatusOK {
		t.Fatalf("register status = %d", status)
	}

	if err := srv.deploy(t.Context()); err != nil {
		t.Fatalf("deploy() = %v", err)
	}

	// A record as a provider that once hosted services would have left
	id, _ := execution.NewID()

	r, err := deployments.CreateDeployment(t.Context(), &deployment.Record{
		ID: id, Namespace: job.DefaultNamespace, Job: "web", Version: 1, Provider: "box", Created: time.Now(),
	})
	if err != nil {
		t.Fatalf("CreateDeployment() = %v", err)
	}

	if err := deployments.ChangeDeployment(t.Context(), r.ID, &deployment.Change{
		From: deployment.Deploying, To: deployment.Ready, At: time.Now(),
	}); err != nil {
		t.Fatalf("ChangeDeployment() = %v", err)
	}

	if status, body := testkit.Through(t, serveProxy(t, srv), "web.default.svc.test", nil, ""); status != http.StatusOK ||
		body != "answered" {
		t.Errorf("POST = %d %q, want 200 \"answered\"", status, body)
	}
}

// publicService is a public service, routed to the providers named, listening
// on a port to fill in.
const publicService = `
job "%s" {
  type = "service"

  routing {
    providers = [%s]
  }

  task "web" {
    driver = "container"

    config {
      image = "busybox:1.36"
    }

    service {
      port   = %d
      access = "public"
    }
  }
}
`

// renderedService is a public service on the homelab pool listening on a port
// to fill in, whose templates render a variable and a file from its env block.
const renderedService = `
job "web" {
  type = "service"

  routing {
    providers = ["homelab"]
  }

  task "web" {
    driver = "container"

    config {
      image = "busybox:1.36"
    }

    env {
      NAME = "web"
    }

    template {
      data = "GREETING=hello {{ env \"NAME\" }}"
      env  = true
    }

    template {
      data        = "token for {{ env \"NAME\" }}"
      destination = "secrets/token"
    }

    identity {
      name = "web"
      aud  = ["sts.amazonaws.com"]
      env  = true
      file = true
    }

    service {
      port   = %d
      access = "public"
    }
  }
}
`

// A service with templates and an identity is registered and deployed, and the
// instance a request starts runs with the variable and the file rendered for
// it, and a token naming that instance in its environment and a file.
func TestProxy_RendersEachInstance(t *testing.T) {
	conns := nodes.New(nil)

	reg, led := configured(t, `provider "homelab" { type = "containerd" }`, registry.WithNodes(conns))
	srv := New(reg, led, memoryStores(), nil, WithNodes(conns))

	// Serving would read the keys first; the harness serves only agents and the API
	if err := srv.keys.Refresh(t.Context()); err != nil {
		t.Fatalf("Refresh() = %v", err)
	}

	agents := serveOn(t, srv, testkit.Loopback(t))
	exec := &executortest.Fake{Host: "127.0.0.1"}
	agents.connect(t, "box1", exec)
	agents.node(t, "box1")

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "answered")
	}))
	t.Cleanup(backend.Close)

	source := fmt.Sprintf(renderedService, backend.Listener.Addr().(*net.TCPAddr).Port)
	h := &harness{url: agents.api}

	if status := h.call(t, http.MethodPost, "/v1/jobs", api.RegisterRequest{Source: source}, nil); status != http.StatusOK {
		t.Fatalf("register status = %d", status)
	}

	if err := srv.deploy(t.Context()); err != nil {
		t.Fatalf("deploy() = %v", err)
	}

	if status, body := testkit.Through(t, serveProxy(t, srv), "web.default.svc.test", nil, ""); status != http.StatusOK {
		t.Fatalf("POST = %d %q, want 200", status, body)
	}

	held, err := exec.Held(t.Context())
	if err != nil || len(held) != 1 {
		t.Fatalf("Held() = %v, %v; want the one instance", held, err)
	}

	w := exec.Workload(held[0].GetExecutionId())
	files := w.GetFiles()

	if w.GetEnv()["GREETING"] != "hello web" || len(files) != 2 || string(files[0].GetContent()) != "token for web" {
		t.Fatalf("the instance was sent env %v and files %v, want what its templates rendered and its token", w.GetEnv(), files)
	}

	token := w.GetEnv()["VAGABOND_TOKEN_web"]
	if files[1].GetPath() != "secrets/vagabond_web.jwt" || string(files[1].GetContent()) != token {
		t.Errorf("token file %s = %q, want the token in the environment", files[1].GetPath(), files[1].GetContent())
	}

	parsed, err := jwt.ParseSigned(token, []jose.SignatureAlgorithm{identity.Algorithm})
	if err != nil {
		t.Fatalf("ParseSigned() = %v", err)
	}

	var named identity.Workload
	if err := parsed.UnsafeClaimsWithoutVerification(&named); err != nil || named.Execution != held[0].GetExecutionId() || named.Job != "web" {
		t.Errorf("token names %+v (%v), want the instance %s of web", named, err, held[0].GetExecutionId())
	}
}

// A service on two pools is planned and deployed to both, and a request the
// first fails to start an instance for goes to the next. With no next
// provider, a request without a body is answered 503, and one whose body went
// to the failed attempt 502.
func TestProxy_PassesAFailureToTheNextProvider(t *testing.T) {
	conns := nodes.New(nil)

	reg, led := configured(t, `
provider "homelab" {
  type = "containerd"
}

provider "spare" {
  type = "containerd"
  tier = 1
}
`, registry.WithNodes(conns))
	srv := New(reg, led, memoryStores(), nil, WithNodes(conns), WithTierMode(job.TiersStrict))

	agents := serveOn(t, srv, testkit.Loopback(t))

	broken := &executortest.Fake{Host: "127.0.0.1", Pull: func(context.Context, string) error {
		return errors.New("the image did not pull")
	}}

	agents.connect(t, "box1", broken)
	agenttest.Run(t, &agent.Config{Servers: []string{agents.address}, Pool: "spare", Name: "box2"},
		fingerprint.Node{Architecture: "amd64", CPU: 4000, Memory: 8192}, &executortest.Fake{Host: "127.0.0.1"})
	agents.node(t, "box1")
	agents.node(t, "box2")

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "answered")
	}))
	t.Cleanup(backend.Close)

	port := backend.Listener.Addr().(*net.TCPAddr).Port
	h := &harness{url: agents.api}

	for name, providers := range map[string]string{"both": `"homelab", "spare"`, "alone": `"homelab"`} {
		source := fmt.Sprintf(publicService, name, providers, port)
		if status := h.call(t, http.MethodPost, "/v1/jobs", api.RegisterRequest{Source: source}, nil); status != http.StatusOK {
			t.Fatalf("register %s status = %d", name, status)
		}
	}

	var plan api.Plan

	h.call(t, http.MethodPost, "/v1/jobs/plan", api.PlanRequest{Name: "both"}, &plan)

	if got := plan.Tasks[0].Deploys; !slices.Equal(got, []string{"homelab", "spare"}) {
		t.Errorf("plan deploys to %v, want [homelab spare]", got)
	}

	if err := srv.deploy(t.Context()); err != nil {
		t.Fatalf("deploy() = %v", err)
	}

	proxyURL := serveProxy(t, srv)

	tests := []struct {
		name, host, body string
		status           int
	}{
		{"failed over", "both.default.svc.test", "", http.StatusOK},
		{"nothing left", "alone.default.svc.test", "", http.StatusServiceUnavailable},
		{"body already sent", "alone.default.svc.test", "payload", http.StatusBadGateway},
	}

	for _, tt := range tests {
		if status, _ := testkit.Through(t, proxyURL, tt.host, nil, tt.body); status != tt.status {
			t.Errorf("%s: POST = %d, want %d", tt.name, status, tt.status)
		}
	}
}
