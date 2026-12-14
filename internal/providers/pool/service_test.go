// -------------------------------------------------------------------------------
// Pool Service Tests
//
// Author: Alex Freidah
//
// A service's requests through real agents and tunnels, to a loopback HTTP
// server standing in for every instance: the first request starts an
// instance and later ones reuse it, a busy instance makes room for another up
// to max_instances and takes the overflow beyond it, and a start that cannot
// place or never answers fails the request.
// -------------------------------------------------------------------------------

package pool

import (
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/afreidah/vagabond/internal/agent/executor/executortest"
	"github.com/afreidah/vagabond/internal/deployment"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/plugin"
	"github.com/afreidah/vagabond/internal/testkit"
)

// serviceJob is a service listening on port with the given limits, checked
// at /healthz.
func serviceJob(t *testing.T, port, concurrency, maxInstances int) *job.Job {
	t.Helper()

	work := task(t, 64)
	work.Service = &job.Service{
		Port: port, Concurrency: new(concurrency), MaxInstances: new(maxInstances),
		Check: &job.Check{Path: "/healthz"},
	}

	return &job.Job{Name: "web", Type: new(job.TypeService), Tasks: []job.Task{*work}}
}

// backend is the loopback server every instance answers from: /healthz is
// up, and any other path answers its path once release lets it.
func backend(t *testing.T, release <-chan struct{}) int {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" && release != nil {
			<-release
		}

		_, _ = io.WriteString(w, r.URL.Path) //nolint:gosec // the test reads its own echo
	}))
	t.Cleanup(srv.Close)

	return srv.Listener.Addr().(*net.TCPAddr).Port
}

// serving joins box1 serving on loopback and places every instance on it.
func (h *harness) serving(t *testing.T, exec *executortest.Fake) *executortest.Fake {
	t.Helper()

	exec.Host = "127.0.0.1"
	h.join(t, "box1", 4096, exec)
	h.pool.place = func(*job.Job) []string { return []string{"box1"} }

	return exec
}

// instances is how many workloads the fake holds.
func instances(t *testing.T, exec *executortest.Fake) int {
	t.Helper()

	held, err := exec.Held(t.Context())
	if err != nil {
		t.Fatalf("Held() = %v", err)
	}

	return len(held)
}

// get sends a GET for path through rt and returns the body.
func get(t *testing.T, rt http.RoundTripper, path string) (string, error) {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://web"+path, http.NoBody)
	if err != nil {
		return "", err
	}

	resp, err := rt.RoundTrip(req)
	if err != nil {
		return "", err
	}

	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(resp.Body)

	return string(body), err
}

// The deployment is ready at once for a task that translates, refused for
// one that does not, and the pool never claims to hold one.
func TestDeploy_ChecksTheTask(t *testing.T) {
	p := provider(t, TypeContainerd, "", nil)
	id := testkit.NewID(t)

	if d, err := p.Deploy(t.Context(), id, serviceJob(t, 80, 1, 1)); err != nil || d.State != deployment.Ready {
		t.Errorf("Deploy() = %+v, %v; want ready", d, err)
	}

	bad := serviceJob(t, 80, 1, 1)
	bad.Tasks[0].Config = &job.RawBlock{Body: testkit.Body(t, "")}

	if _, err := p.Deploy(t.Context(), id, bad); err == nil {
		t.Error("Deploy() of a task with no image succeeded")
	}

	if _, err := p.Deployment(t.Context(), id); !errors.Is(err, deployment.ErrNotFound) {
		t.Errorf("Deployment() = %v, want ErrNotFound", err)
	}

	if err := p.Undeploy(t.Context(), id); err != nil {
		t.Errorf("Undeploy() = %v", err)
	}
}

// Only a node whose executor gives workloads their own address hosts services.
func TestLiveCapabilities_ServicesFollowTheExecutor(t *testing.T) {
	h := newHarness(t, nil)
	h.join(t, "plain", 4096, &executortest.Fake{})
	h.join(t, "serving", 4096, &executortest.Fake{Host: "127.0.0.1"})

	caps, err := h.pool.LiveCapabilities()
	if err != nil {
		t.Fatalf("LiveCapabilities() = %v", err)
	}

	for i := range caps.Members {
		m := &caps.Members[i]
		if got := m.Capabilities.Features.Has(plugin.FeatureServices); got != (m.Name == "serving") {
			t.Errorf("%s hosts services = %t", m.Name, got)
		}
	}
}

// The first request starts an instance through the tunnel and later ones
// reuse it, which the agent then reports under the deployment.
func TestTransport_StartsOnceAndReuses(t *testing.T) {
	h := newHarness(t, nil)
	exec := h.serving(t, &executortest.Fake{})

	dep := testkit.NewID(t)
	rt := h.pool.Transport(plugin.Deployment{ID: dep}, serviceJob(t, backend(t, nil), 10, 2))

	for _, path := range []string{"/one", "/two"} {
		if got, err := get(t, rt, path); err != nil || got != path {
			t.Fatalf("GET %s = %q, %v", path, got, err)
		}
	}

	if got := instances(t, exec); got != 1 {
		t.Errorf("instances = %d, want 1", got)
	}

	testkit.Eventually(t, 5*time.Second, "the instance reported under its deployment", func() bool {
		conn, ok := h.conns.Get("box1")

		return ok && len(conn.Node.GetHeld()) == 1 && conn.Node.GetHeld()[0].GetDeploymentId() == dep.String()
	})
}

// With no check path, an instance is up once its port takes a connection.
func TestTransport_ChecksThePortWithoutAPath(t *testing.T) {
	h := newHarness(t, nil)
	h.serving(t, &executortest.Fake{})

	svc := serviceJob(t, backend(t, nil), 1, 1)
	svc.Tasks[0].Service.Check = nil

	if got, err := get(t, h.pool.Transport(plugin.Deployment{ID: testkit.NewID(t)}, svc), "/"); err != nil || got != "/" {
		t.Errorf("GET / = %q, %v", got, err)
	}
}

// With its one place taken, an instance makes room for a second below
// max_instances; at the limit the busy instances take the overflow.
func TestTransport_ScalesToTheLimit(t *testing.T) {
	h := newHarness(t, nil)
	exec := h.serving(t, &executortest.Fake{})

	release := make(chan struct{})
	rt := h.pool.Transport(plugin.Deployment{ID: testkit.NewID(t)}, serviceJob(t, backend(t, release), 1, 2))

	done := make(chan error, 3)

	for range 3 {
		go func() {
			_, err := get(t, rt, "/slow")
			done <- err
		}()
	}

	testkit.Eventually(t, 5*time.Second, "a second instance", func() bool { return instances(t, exec) == 2 })
	close(release)

	for range 3 {
		if err := <-done; err != nil {
			t.Errorf("GET = %v", err)
		}
	}

	if got := instances(t, exec); got != 2 {
		t.Errorf("instances = %d, want 2 at the limit", got)
	}
}

// A start fails the request when no node can take the instance, and when the
// instance ends before it answers its check.
func TestTransport_FailedStarts(t *testing.T) {
	t.Run("no node", func(t *testing.T) {
		h := newHarness(t, nil)
		h.serving(t, &executortest.Fake{})
		h.pool.place = func(*job.Job) []string { return nil }

		rt := h.pool.Transport(plugin.Deployment{ID: testkit.NewID(t)}, serviceJob(t, backend(t, nil), 1, 1))
		if _, err := get(t, rt, "/"); !errors.Is(err, plugin.ErrNoRoom) {
			t.Errorf("GET = %v, want ErrNoRoom", err)
		}
	})

	t.Run("ended", func(t *testing.T) {
		h := newHarness(t, nil)
		h.serving(t, &executortest.Fake{Finish: true})

		closed := testkit.Loopback(t)
		port := closed.Addr().(*net.TCPAddr).Port
		_ = closed.Close()

		rt := h.pool.Transport(plugin.Deployment{ID: testkit.NewID(t)}, serviceJob(t, port, 1, 1))
		if _, err := get(t, rt, "/"); err == nil || !strings.Contains(err.Error(), "before it answered") {
			t.Errorf("GET = %v, want the instance ended before it answered", err)
		}
	})
}
