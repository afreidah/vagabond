//go:build containerd

// -------------------------------------------------------------------------------
// Agent in a Container
//
// Author: Alex Freidah
//
// The agent deployed in a container as docs/agent.md runs it: Vagabond's
// static binary in Alpine under Docker, driving the executor tests' containerd
// and joining the pool served here. Its workloads need containerd's root
// mounted to start, and -cgroup-parent to outlive the container stopping.
// -------------------------------------------------------------------------------

package pool

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/plugin"
	"github.com/afreidah/vagabond/internal/testkit"
)

// agentContainer names the agent's container, which executor-env.sh down
// also removes after an interrupted run.
const agentContainer = "vagabond-test-agent"

// runAgent starts the agent in a container as box1 in h's pool, or skips
// without the executor tests' environment. It runs on the node's network, so
// it needs no CNI plugins, and is removed when the test ends, its log shown
// first if the test failed.
func runAgent(t *testing.T, h *harness) {
	t.Helper()

	socket, root, binary := os.Getenv("VAGABOND_CONTAINERD"), os.Getenv("VAGABOND_CONTAINERD_ROOT"), os.Getenv("VAGABOND_BINARY")
	if socket == "" || root == "" || binary == "" {
		t.Skip("VAGABOND_CONTAINERD, VAGABOND_CONTAINERD_ROOT and VAGABOND_BINARY are unset; make executor-test sets them")
	}

	data := t.TempDir()

	// The test's context has ended by the time cleanups run
	t.Cleanup(func() {
		if t.Failed() {
			out, _ := dockerOutput(context.Background(), "logs", agentContainer)
			t.Logf("agent log:\n%s", out)
		}

		_, _ = dockerOutput(context.Background(), "rm", "-f", agentContainer)
	})

	docker(t, "run", "-d", "--name", agentContainer,
		"--privileged", "--cgroupns=host", "--network", "host", "--pid", "host",
		"-v", socket+":"+socket,
		"-v", root+":"+root+":ro",
		"-v", data+":"+data,
		"-v", binary+":/usr/local/bin/vagabond:ro",
		"alpine:3.21", "vagabond", "agent",
		"-server", h.address, "-pool", "homelab", "-name", "box1",
		"-containerd", socket, "-data-dir", data, "-cgroup-parent", "/vagabond-test",
		"-host-network", "-cpu", "1000", "-memory", "1024")
}

// docker runs a docker command, failing the test with its output if it fails.
func docker(t *testing.T, args ...string) {
	t.Helper()

	if out, err := dockerOutput(t.Context(), args...); err != nil {
		t.Fatalf("docker %s: %v\n%s", args[0], err, out)
	}
}

// dockerOutput runs a docker command and returns what it printed, stdout and
// stderr together.
func dockerOutput(ctx context.Context, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, "docker", args...).CombinedOutput() //nolint:gosec // the test's own arguments
}

// awaitBox1 waits for box1 to have joined the node set, or to have left it.
func awaitBox1(t *testing.T, h *harness, joined bool) {
	t.Helper()

	testkit.Eventually(t, time.Minute, "box1 to join or leave", func() bool {
		_, ok := h.conns.Get("box1")

		return ok == joined
	})
}

// A workload on the agent in a container runs on the host, outlives the
// container being stopped, and is taken back by the agent started again: it
// finishes with exit code 0 and all of its output.
func TestAgentContainer_WorkloadOutlivesTheAgent(t *testing.T) {
	h := newHarness(t, nil)
	runAgent(t, h)
	awaitBox1(t, h, true)

	id := h.submit(t, "box1", &job.Task{
		Name:   "work",
		Driver: job.DriverContainer,
		Config: &job.RawBlock{Body: testkit.Body(t, `
image   = "alpine:3.20"
command = "sh"
args    = ["-c", "echo started; sleep 10; echo done"]
`)},
		Resources: &job.Resources{CPU: new(250), Memory: new(128)},
	})
	on := h.pool.Target("box1")

	// Released while the agent still runs, as dispatch would, so its task and mount go with it
	t.Cleanup(func() { _ = on.(plugin.Releaser).Release(context.Background(), id) })

	testkit.Eventually(t, time.Minute, "the workload to run", func() bool {
		st, err := on.Status(t.Context(), id)

		return err == nil && st.State == execution.StateRunning
	})

	// Stopped while the workload sleeps, and started again
	docker(t, "stop", agentContainer)
	awaitBox1(t, h, false)
	docker(t, "start", agentContainer)
	awaitBox1(t, h, true)

	testkit.Eventually(t, time.Minute, "the workload to finish", func() bool {
		st, err := on.Status(t.Context(), id)

		return err == nil && st.State.Terminal()
	})

	if res, err := on.Result(t.Context(), id); err != nil || res.ExitCode == nil || *res.ExitCode != 0 {
		t.Errorf("Result() = %+v, %v; want exit code 0", res, err)
	}

	logs := &plugin.MemoryLog{}
	if err := on.(plugin.LogCapturer).CaptureLogs(t.Context(), id, logs, plugin.Finished()); err != nil || logs.String() != "started\ndone\n" {
		t.Errorf("CaptureLogs() = %q, %v; want all of the workload's output", logs.String(), err)
	}
}
