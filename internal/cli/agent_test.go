// -------------------------------------------------------------------------------
// Agent Command Tests
//
// Author: Alex Freidah
//
// The agent's own vagabond-firecracker: started and stopped with it, its exit
// ending the agent, with the test binary standing in for the daemon.
// -------------------------------------------------------------------------------

package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/cli"

	"github.com/afreidah/vagabond/internal/agent/executor"
	"github.com/afreidah/vagabond/internal/agent/executor/executortest/fakedaemon"
	"github.com/afreidah/vagabond/internal/testkit"
)

// TestMain runs the fake daemon when asked to, and the tests otherwise.
func TestMain(m *testing.M) {
	fakedaemon.Run()
	os.Exit(m.Run())
}

// daemonConfig runs the test binary as the daemon, in mode.
func daemonConfig(t *testing.T, mode string) *executor.DaemonConfig {
	t.Setenv(fakedaemon.Env, mode)

	return &executor.DaemonConfig{Binary: os.Args[0], Dir: t.TempDir(), UID: 990, GID: 990, Uplink: "lo", LogLevel: "info"}
}

// The daemon starts with an executor on it, and stopping them ends the agent's
// context as a stop, not a failure.
func TestStartFirecracker_StartsAndStops(t *testing.T) {
	containerd := filepath.Join(t.TempDir(), "containerd.sock")

	cfg := &executor.FirecrackerConfig{Containerd: containerd, Cgroup: "/vagabond-test"}

	ctx, vm, done, err := startFirecracker(t.Context(), daemonConfig(t, "serve"), io.Discard, cfg)
	if err != nil {
		t.Fatalf("startFirecracker() = %v", err)
	}

	if vm == nil {
		t.Fatal("startFirecracker() gave no executor")
	}

	done()
	<-ctx.Done()

	if err := ended(ctx, nil); err != nil {
		t.Errorf("ended() after done = %v, want nil", err)
	}
}

// A daemon that exits on its own ends the agent's context with the reason.
func TestStartFirecracker_DaemonExitEndsTheAgent(t *testing.T) {
	containerd := filepath.Join(t.TempDir(), "containerd.sock")

	cfg := &executor.FirecrackerConfig{Containerd: containerd, Cgroup: "/vagabond-test"}

	ctx, _, done, err := startFirecracker(t.Context(), daemonConfig(t, "brief"), io.Discard, cfg)
	if err != nil {
		t.Fatalf("startFirecracker() = %v", err)
	}

	defer done()
	<-ctx.Done()

	if err := ended(ctx, nil); err == nil || !strings.Contains(err.Error(), "vagabond-firecracker exited: exit status 0") {
		t.Errorf("ended() = %v, want the daemon's exit", err)
	}
}

// onPath puts the test binary on PATH as vagabond-firecracker, acting in mode.
func onPath(t *testing.T, mode string) {
	dir := t.TempDir()
	if err := os.Symlink(os.Args[0], filepath.Join(dir, "vagabond-firecracker")); err != nil {
		t.Fatalf("linking the fake daemon: %v", err)
	}

	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv(fakedaemon.Env, mode)
}

// runAgent runs the agent with -firecracker against a containerd that is not
// there, so it gets as far as re-arming container timeouts, and returns its
// exit code and stderr. Containers use the host network, so the test needs no
// CNI plugins.
func runAgent(t *testing.T) (int, string) {
	// Written by the agent and its daemon's output copier at once
	var stderr testkit.Buffer

	args := []string{
		"agent", "-containerd", filepath.Join(t.TempDir(), "containerd.sock"),
		"-cgroup-parent", "/vagabond-test", "-data-dir", t.TempDir(),
		"-firecracker", "-firecracker-uplink", "lo", "-host-network",
	}
	code := Run(args, strings.NewReader(""), io.Discard, &stderr)

	return code, stderr.String()
}

// The agent's help names every flag it takes.
func TestAgent_HelpNamesEveryFlag(t *testing.T) {
	_, stdout, stderr := run("agent", "-help")

	for _, flag := range []string{
		"-server", "-pool", "-name", "-label", "-cpu", "-memory", "-containerd", "-firecracker",
		"-firecracker-uid", "-firecracker-gid", "-firecracker-uplink", "-data-dir", "-max-log-mib", "-cache-max-mib",
		"-image-retention",
		"-tls-ca", "-tls-cert", "-tls-key", "-tls-server-name", "-cgroup-parent", "-host-network",
		"-container-pool", "-dns", "-cni-path", "-cap-add", "-no-userns", "-read-only-root", "-log-level", "-log-json",
	} {
		// A whole flag, leading its line or after a comma, so -firecracker is not -firecracker-uid
		listed := regexp.MustCompile(`(?m)(^\s+|, )` + regexp.QuoteMeta(flag) + `( |,|$)`)
		if !listed.MatchString(stdout + stderr) {
			t.Errorf("agent help does not list %q", flag)
		}
	}
}

// The agent refuses a -cap-add the kernel does not know, before it reaches
// containerd.
func TestAgent_RefusesAnUnknownCapability(t *testing.T) {
	var stderr testkit.Buffer

	code := Run([]string{
		"agent", "-containerd", filepath.Join(t.TempDir(), "containerd.sock"), "-cgroup-parent", "/vagabond-test",
		"-data-dir", t.TempDir(), "-host-network", "-cap-add", "fly",
	}, strings.NewReader(""), io.Discard, &stderr)

	if code != ExitFailure || !strings.Contains(stderr.String(), `unknown capability "CAP_FLY"`) {
		t.Errorf("agent = %d, %q; want the capability refused", code, stderr.String())
	}
}

// The agent starts its daemon before it needs containerd, and stops it when
// it then fails.
func TestAgent_StartsItsDaemon(t *testing.T) {
	onPath(t, "serve")

	code, stderr := runAgent(t)
	if code != ExitFailure || !strings.Contains(stderr, "Finding workloads from before") {
		t.Errorf("agent = %d, %q; want it past the daemon, failing on containerd", code, stderr)
	}
}

// A daemon that does not start stops the agent before anything else.
func TestAgent_DaemonFailureStopsIt(t *testing.T) {
	onPath(t, "exit")

	code, stderr := runAgent(t)
	if code != ExitFailure || !strings.Contains(stderr, "exited while starting") {
		t.Errorf("agent = %d, %q; want the daemon's failure", code, stderr)
	}
}

// A cap on kept output under a MiB is refused before the agent reads the
// node.
func TestAgent_RefusesAMaxLogUnderAMiB(t *testing.T) {
	var stderr bytes.Buffer

	code := Run([]string{"agent", "-max-log-mib", "0"}, strings.NewReader(""), io.Discard, &stderr)
	if code != ExitFailure || !strings.Contains(stderr.String(), "Invalid -max-log-mib 0") {
		t.Errorf("agent -max-log-mib 0 = %d, %q; want it refused", code, stderr.String())
	}
}

// A negative cap on kept cache copies is refused before the agent reads the
// node.
func TestAgent_RefusesANegativeCacheMax(t *testing.T) {
	var stderr bytes.Buffer

	code := Run([]string{"agent", "-cache-max-mib", "-1"}, strings.NewReader(""), io.Discard, &stderr)
	if code != ExitFailure || !strings.Contains(stderr.String(), "Invalid -cache-max-mib -1") {
		t.Errorf("agent -cache-max-mib -1 = %d, %q; want it refused", code, stderr.String())
	}
}

// A negative image retention is refused before the agent reads the node.
func TestAgent_RefusesANegativeImageRetention(t *testing.T) {
	var stderr bytes.Buffer

	code := Run([]string{"agent", "-image-retention", "-1h"}, strings.NewReader(""), io.Discard, &stderr)
	if code != ExitFailure || !strings.Contains(stderr.String(), "Invalid -image-retention -1h0m0s") {
		t.Errorf("agent -image-retention -1h = %d, %q; want it refused", code, stderr.String())
	}
}

// A -server list with an address that has no port is refused before the agent
// reads the node.
func TestAgent_RefusesAServerWithoutAPort(t *testing.T) {
	var stderr bytes.Buffer

	code := Run([]string{"agent", "-server", "10.0.0.5:4748,10.0.0.6"}, strings.NewReader(""), io.Discard, &stderr)
	if code != ExitFailure || !strings.Contains(stderr.String(), `Invalid -server address "10.0.0.6"`) {
		t.Errorf("agent -server with no port = %d, %q; want it refused", code, stderr.String())
	}
}

// An executor that cannot be made stops the daemon it was for.
func TestStartFirecracker_NoContainerd(t *testing.T) {
	if _, _, _, err := startFirecracker(t.Context(), daemonConfig(t, "serve"), io.Discard, &executor.FirecrackerConfig{}); err == nil {
		t.Fatal("startFirecracker() without containerd = nil, want an error")
	}
}

// A group word on its own asks the library for its help, subcommands listed.
func TestGroupCommand_AsksForHelp(t *testing.T) {
	if code := (&groupCommand{}).Run(nil); code != cli.RunResultHelp {
		t.Errorf("Run() = %d, want cli.RunResultHelp", code)
	}
}

// A daemon that cannot start is the agent's error.
func TestStartFirecracker_DaemonFails(t *testing.T) {
	cfg := daemonConfig(t, "exit")

	if _, _, _, err := startFirecracker(t.Context(), cfg, io.Discard, &executor.FirecrackerConfig{}); err == nil {
		t.Fatal("startFirecracker() = nil, want the daemon's failure")
	}
}

// ended passes Run's own error through, takes a cancel cause in its place, and
// reports nothing for a signal.
func TestEnded(t *testing.T) {
	own := errors.New("run failed")
	if err := ended(t.Context(), own); !errors.Is(err, own) {
		t.Errorf("ended() = %v, want Run's error", err)
	}

	ctx, cancel := context.WithCancelCause(t.Context())
	cause := errors.New("daemon gone")
	cancel(cause)

	if err := ended(ctx, nil); !errors.Is(err, cause) {
		t.Errorf("ended() = %v, want the cause", err)
	}

	signalled, stop := context.WithCancel(t.Context())
	stop()

	if err := ended(signalled, nil); err != nil {
		t.Errorf("ended() after a signal = %v, want nil", err)
	}

	if err := ended(t.Context(), nil); err != nil {
		t.Errorf("ended() of a live context = %v, want nil", err)
	}
}
