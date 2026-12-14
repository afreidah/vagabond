// -------------------------------------------------------------------------------
// Service Instance Tests
//
// Author: Alex Freidah
//
// The agent's record of service instances through its executions endpoint:
// a submission with a service block is marked with its deployment until
// released, a tunnel dials the instance's address and port, and an instance
// is idle only once its last tunnel has been closed for its idle time.
// -------------------------------------------------------------------------------

package agent

import (
	"net"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/afreidah/vagabond/internal/agent/executor/executortest"
	"github.com/afreidah/vagabond/internal/agentrpc"
	"github.com/afreidah/vagabond/internal/testkit"
)

// instanceRequest is a submission of an instance of deployment dep listening
// on port, idle after a minute.
func instanceRequest(id, dep string, port int) *agentrpc.SubmitRequest {
	req := submitRequest(id, "web:1", 100, 64)
	req.Workload.Service = &agentrpc.WorkloadService{
		DeploymentId: dep, Idle: durationpb.New(time.Minute),
		Port: int32(port), //nolint:gosec // a listener's port
	}

	return req
}

// deploymentsHeld is the deployment each workload the endpoint holds is
// marked with, by execution ID.
func deploymentsHeld(t *testing.T, ep *executions) map[string]string {
	t.Helper()

	held, err := ep.exec.Held(t.Context())
	if err != nil {
		t.Fatalf("Held() = %v", err)
	}

	ep.instances.mark(held)

	out := make(map[string]string, len(held))
	for _, h := range held {
		out[h.GetExecutionId()] = h.GetDeploymentId()
	}

	return out
}

// TestInstances_MarkedUntilReleased checks an instance's report carries its
// deployment and a plain workload's none, and a released instance is
// forgotten.
func TestInstances_MarkedUntilReleased(t *testing.T) {
	ep := newTestEndpoint(t, 4000, 4096, &executortest.Fake{Host: "127.0.0.1"})

	for _, req := range []*agentrpc.SubmitRequest{instanceRequest("web", "dep-1", 8080), submitRequest("batch", "job:1", 100, 64)} {
		if _, err := ep.Submit(t.Context(), req); err != nil {
			t.Fatalf("Submit(%s) = %v", req.GetExecutionId(), err)
		}
	}

	if got := deploymentsHeld(t, ep); got["web"] != "dep-1" || got["batch"] != "" {
		t.Errorf("deployments held = %v, want web on dep-1 and batch on none", got)
	}

	if _, err := ep.Release(t.Context(), &agentrpc.ExecutionRequest{ExecutionId: "web"}); err != nil {
		t.Fatalf("Release() = %v", err)
	}

	if _, err := ep.instances.connect(t.Context(), "web"); err == nil {
		t.Error("connect() to a released instance succeeded")
	}
}

// TestInstances_TunnelHoldsOffIdle connects a tunnel to an instance listening
// on loopback: it reaches the instance's port, the instance is not idle while
// the tunnel is open, and is idle once a minute has passed since it closed,
// reported once.
func TestInstances_TunnelHoldsOffIdle(t *testing.T) {
	listener := testkit.Loopback(t)

	ep := newTestEndpoint(t, 4000, 4096, &executortest.Fake{Host: "127.0.0.1"})

	now := time.Now()
	ep.instances.now = func() time.Time { return now }

	if _, err := ep.Submit(t.Context(), instanceRequest("web", "dep-1", listener.Addr().(*net.TCPAddr).Port)); err != nil {
		t.Fatalf("Submit() = %v", err)
	}

	conn, err := ep.instances.connect(t.Context(), "web")
	if err != nil {
		t.Fatalf("connect() = %v", err)
	}

	accepted, err := listener.Accept()
	if err != nil {
		t.Fatalf("Accept() = %v", err)
	}

	_ = accepted.Close()

	// Open for longer than the idle time, so only the open tunnel keeps it
	now = now.Add(2 * time.Minute)
	if got := ep.instances.idle(); len(got) != 0 {
		t.Errorf("idle() with a tunnel open = %v, want none", got)
	}

	_ = conn.Close()
	_ = conn.Close()

	now = now.Add(59 * time.Second)
	if got := ep.instances.idle(); len(got) != 0 {
		t.Errorf("idle() 59s after the tunnel closed = %v, want none", got)
	}

	now = now.Add(time.Second)
	if got := ep.instances.idle(); !slices.Equal(got, []string{"web"}) {
		t.Errorf("idle() a minute after = %v, want [web]", got)
	}

	if got := ep.instances.idle(); len(got) != 0 {
		t.Errorf("idle() again = %v, want none once reported", got)
	}

	// A stop that failed is returned again
	ep.instances.retry("web")
	if got := ep.instances.idle(); !slices.Equal(got, []string{"web"}) {
		t.Errorf("idle() after retry = %v, want [web]", got)
	}
}

// TestInstances_ConnectRefusals checks a tunnel to a workload that is no
// instance, or to an instance whose port takes no connection, fails.
func TestInstances_ConnectRefusals(t *testing.T) {
	listener := testkit.Loopback(t)

	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()

	ep := newTestEndpoint(t, 4000, 4096, &executortest.Fake{Host: "127.0.0.1"})

	for _, req := range []*agentrpc.SubmitRequest{instanceRequest("closed", "dep-1", port), submitRequest("batch", "job:1", 100, 64)} {
		if _, err := ep.Submit(t.Context(), req); err != nil {
			t.Fatalf("Submit(%s) = %v", req.GetExecutionId(), err)
		}
	}

	for _, id := range []string{"batch", "closed", "missing"} {
		if _, err := ep.instances.connect(t.Context(), id); err == nil {
			t.Errorf("connect(%s) succeeded, want refused", id)
		}
	}
}
