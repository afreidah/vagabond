// -------------------------------------------------------------------------------
// Unreachable containerd Tests
//
// Author: Alex Freidah
//
// The executor and its namespace against a containerd that does not answer. A
// client to a socket nothing listens on connects lazily, and once closed fails
// every call at once, as against a containerd that went away, so the tests
// need no environment.
// -------------------------------------------------------------------------------

package executor

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/afreidah/vagabond/internal/agentrpc"
	"github.com/afreidah/vagabond/internal/telemetry"
	"github.com/afreidah/vagabond/internal/testkit"
)

// -------------------------------------------------------------------------
// HELPERS
// -------------------------------------------------------------------------

// unreachable is the path of a socket nothing listens on, in a directory the
// test removes when it ends.
func unreachable(t *testing.T) string {
	return filepath.Join(t.TempDir(), "containerd.sock")
}

// gone is a namespace keeping images for an hour whose client is closed
// already, so every call it makes fails at once.
func gone(t *testing.T) *namespace {
	t.Helper()

	ns, err := connect(unreachable(t), "vagabond-test", time.Hour, nil)
	if err != nil {
		t.Fatalf("connect() = %v", err)
	}

	_ = ns.Close()

	return ns
}

// sweeping runs ns's sweep every millisecond until the test ends, and returns
// what it logs.
func sweeping(t *testing.T, ns *namespace) *testkit.Buffer {
	t.Helper()

	logs := new(testkit.Buffer)
	tel := telemetry.Of(slog.New(slog.NewTextHandler(logs, nil)), nil)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})

	go func() {
		defer close(done)
		ns.sweep(ctx, time.Millisecond, tel)
	}()

	t.Cleanup(func() {
		cancel()
		<-done
	})

	return logs
}

// -------------------------------------------------------------------------
// TESTS
// -------------------------------------------------------------------------

// An executor with no containerd to connect to is not made.
func TestNew_NoContainerd(t *testing.T) {
	if _, err := New(&Config{DataDir: t.TempDir()}); err == nil || !strings.Contains(err.Error(), "connecting to containerd") {
		t.Errorf("New() without a socket = %v, want the connection refused", err)
	}
}

// An executor whose data directory cannot hold its logs is not made.
func TestNew_DataDirIsAFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "data")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := New(&Config{Socket: unreachable(t), DataDir: file, Network: NetworkConfig{Host: true}})
	if err == nil || !strings.Contains(err.Error(), "creating the logs directory") {
		t.Errorf("New() over a file = %v, want the logs directory refused", err)
	}
}

// Each step that reaches containerd fails without it, and not as the
// workload's fault, so the work is tried again rather than refused.
func TestNamespace_ContainerdGone(t *testing.T) {
	ns := gone(t)

	if _, err := ns.create(t.Context(), "exec-gone", &agentrpc.Workload{Image: "alpine:3.20"}, rootfs{}, nil); err == nil || errors.Is(err, ErrInvalid) {
		t.Errorf("create() = %v, want a failure that is not the workload's", err)
	}

	if err := ns.delete(t.Context(), "exec-gone"); err == nil || !strings.Contains(err.Error(), "loading exec-gone") {
		t.Errorf("delete() = %v, want the load failed", err)
	}

	if _, err := ns.prune(t.Context(), time.Now()); err == nil || !strings.Contains(err.Error(), "listing containers") {
		t.Errorf("prune() = %v, want the listing failed", err)
	}
}

// A release fails while containerd does not answer, rather than counting the
// workload released, so it is released again later.
func TestContainerd_ReleaseWithoutContainerd(t *testing.T) {
	c, err := New(&Config{Socket: unreachable(t), DataDir: t.TempDir(), Network: NetworkConfig{Host: true}})
	if err != nil {
		t.Fatalf("New() = %v", err)
	}

	_ = c.Close()

	if err := c.Release(t.Context(), "exec-gone"); err == nil || errors.Is(err, ErrUnknown) {
		t.Errorf("Release() = %v, want a failure, not an unknown workload", err)
	}
}

// A sweep pass that fails is logged, and the sweep carries on to the next.
func TestNamespace_SweepLogsAFailedPass(t *testing.T) {
	logs := sweeping(t, gone(t))

	testkit.Eventually(t, 10*time.Second, "a failed pass logged", func() bool {
		return strings.Count(logs.String(), "removing unused images failed") >= 2
	})
}
