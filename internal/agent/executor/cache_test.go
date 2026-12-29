//go:build containerd

// -------------------------------------------------------------------------------
// containerd Cache Tests
//
// Author: Alex Freidah
//
// Workloads on the test environment's containerd keeping a cache through a
// store and an HTTP server answering as a bucket would: the directories are
// mounted writable and owned by the workload's root, a run that succeeds
// saves them on release, the next run restores them, and one that fails
// saves nothing.
// -------------------------------------------------------------------------------

package executor

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/afreidah/vagabond/internal/agent/cache"
	"github.com/afreidah/vagabond/internal/agentrpc"
	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/telemetry"
)

// objects is a bucket answering PUT and GET by path.
type objects struct {
	mu   sync.Mutex
	held map[string][]byte
}

// ServeHTTP keeps a PUT's body under its path and serves it back to a GET.
func (o *objects) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	o.mu.Lock()
	defer o.mu.Unlock()

	if r.Method == http.MethodPut {
		o.held[r.URL.Path], _ = io.ReadAll(r.Body)

		return
	}

	body, ok := o.held[r.URL.Path]
	if !ok {
		http.NotFound(w, r)

		return
	}

	_, _ = w.Write(body)
}

// has reports whether the bucket holds an object at path.
func (o *objects) has(path string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()

	_, ok := o.held[path]

	return ok
}

// cacheRun submits script with cache wc, waits for it to end, and releases
// it, returning its state and output.
func cacheRun(t *testing.T, c *Containerd, id, script string, wc *agentrpc.WorkloadCache) (execution.State, string) {
	t.Helper()

	w := workload(0, "sh", "-c", script)
	w.Cache = wc

	if err := c.Submit(t.Context(), id, w); err != nil {
		t.Fatalf("Submit() = %v", err)
	}

	state := ended(t, c.Status, id)
	out := outputOf(t, c.Logs, id)

	if err := c.Release(context.Background(), id); err != nil {
		t.Fatalf("Release() = %v", err)
	}

	return state, out
}

// A run that succeeds saves what it wrote on release, the next restores it
// and may write to it, and a run that fails saves nothing.
func TestContainerd_KeepsACache(t *testing.T) {
	bucket := &objects{held: map[string][]byte{}}
	srv := httptest.NewServer(bucket)
	t.Cleanup(srv.Close)

	store, err := cache.New(t.TempDir(), cache.DefaultMaxBytes, telemetry.Discard())
	if err != nil {
		t.Fatalf("cache.New() = %v", err)
	}

	cfg := newTestExecutor(t).cfg
	cfg.Caches = store

	c, err := New(&cfg)
	if err != nil {
		t.Fatalf("New() = %v", err)
	}

	t.Cleanup(func() { _ = c.Close() })

	if info, err := c.Info(t.Context()); err != nil || !info.GetCaches() {
		t.Fatalf("Info() = %v, %v; want it to keep caches", info, err)
	}

	stamp := time.Now().Format("150405.000")
	paths := []string{"/root/.cache/build"}

	// The first run starts empty, owns the directory and writes to it
	state, out := cacheRun(t, c, "exec-cache-save-"+stamp, "ls -A /root/.cache/build; stat -c %u /root/.cache/build; "+
		"echo kept > /root/.cache/build/file",
		&agentrpc.WorkloadCache{Paths: paths, Key: "k", SaveUrl: srv.URL + "/caches/ci/k"})
	if state != execution.StateSucceeded || out != "0\n" {
		t.Fatalf("first run = %s %q, want an empty directory its root owns", state, out)
	}

	store.Wait()

	if !bucket.has("/caches/ci/k") {
		t.Fatal("the release saved nothing")
	}

	// The next run restores it and can still write
	state, out = cacheRun(t, c, "exec-cache-restore-"+stamp, "cat /root/.cache/build/file; "+
		"touch /root/.cache/build/new && echo writable",
		&agentrpc.WorkloadCache{Paths: paths, Key: "k", Restored: "k", RestoreUrl: srv.URL + "/caches/ci/k"})
	if state != execution.StateSucceeded || out != "kept\nwritable\n" {
		t.Errorf("restoring run = %s %q, want the file restored and the directory writable", state, out)
	}

	// A failed run saves nothing
	state, _ = cacheRun(t, c, "exec-cache-fail-"+stamp, "echo x > /root/.cache/build/file; exit 1",
		&agentrpc.WorkloadCache{Paths: paths, Key: "failed", SaveUrl: srv.URL + "/caches/ci/failed"})
	store.Wait()

	if state != execution.StateFailed || bucket.has("/caches/ci/failed") {
		t.Errorf("failed run = %s, saved %t; want failed and nothing saved", state, bucket.has("/caches/ci/failed"))
	}
}
