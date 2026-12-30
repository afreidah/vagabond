// -------------------------------------------------------------------------------
// Cache Resolution Tests
//
// Author: Alex Freidah
//
// What dispatch does with a task's cache at submit: resolve it for a provider
// that keeps caches, into that submission's copy of the task only, and run the
// task without it when the provider keeps none, the bucket fails or there is
// no bucket at all.
// -------------------------------------------------------------------------------

package dispatch

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/plugin"
)

// -------------------------------------------------------------------------
// FIXTURES
// -------------------------------------------------------------------------

// stubCaches resolves every cache to transfer, or fails with err, keeping the
// namespace and timeout it was last asked for.
type stubCaches struct {
	transfer  *job.CacheTransfer
	err       error
	calls     int
	namespace string
	timeout   time.Duration
}

// Resolve returns the stub's transfer or its error.
func (c *stubCaches) Resolve(
	_ context.Context, namespace string, _ *job.Cache, timeout time.Duration,
) (*job.CacheTransfer, error) {
	c.calls++
	c.namespace, c.timeout = namespace, timeout

	return c.transfer, c.err
}

// cached is a container task with a cache block.
func cached(t *testing.T) *job.Task {
	t.Helper()

	task := containerTask(t, nil)
	task.Cache = &job.Cache{Key: "go", Paths: []string{"/go/pkg/mod"}}

	return task
}

// runCached runs task to success on a provider that keeps caches when keeps
// is set, through a dispatcher resolving them with caches, or with no bucket
// when caches is nil, and returns the provider it was submitted to.
func runCached(t *testing.T, keeps bool, task *job.Task, caches *stubCaches) *scriptedProvider {
	t.Helper()

	p := &scriptedProvider{name: "a", pollsToFinish: 1, finalState: execution.StateSucceeded}
	reg := newRegistry(p)

	if keeps {
		reg.inputs[0].Capabilities.Features |= plugin.FeatureCaches
	}

	// A nil *stubCaches would reach the dispatcher as a bucket that is not nil
	opts := []Option{WithSleeper(noWait)}
	if caches != nil {
		opts = append(opts, WithCaches(caches))
	}

	outcome, err := over(reg, opts...).runTaskIn(t, task, nil)
	if err != nil || outcome.State != execution.StateSucceeded {
		t.Fatalf("RunTask() = %+v, %v; want it to succeed", outcome, err)
	}

	return p
}

// -------------------------------------------------------------------------
// TESTS
// -------------------------------------------------------------------------

// A provider keeping caches is handed the transfer resolved for the task's
// namespace and timeout, and the task every attempt shares never holds it.
func TestSubmit_ResolvesCache(t *testing.T) {
	t.Parallel()

	caches := &stubCaches{transfer: &job.CacheTransfer{Key: "go", SaveURL: "http://s3/save"}}
	task := cached(t)
	p := runCached(t, true, task, caches)

	if caches.namespace != ns || caches.timeout != 5*time.Minute {
		t.Errorf("resolved for %q with timeout %s, want %q and 5m", caches.namespace, caches.timeout, ns)
	}

	if got := p.submitted.CacheTransfer(); got != caches.transfer {
		t.Errorf("the provider saw %+v, want the resolved transfer", got)
	}

	if task.CacheTransfer() != nil {
		t.Error("the shared task kept the transfer")
	}
}

// The task runs without a transfer when the provider keeps no caches, the
// task has none, the bucket fails, or the dispatcher has no bucket.
func TestSubmit_RunsWithoutCache(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		keeps  bool
		task   func(*testing.T) *job.Task
		caches *stubCaches
		calls  int
	}{
		"provider keeps none": {task: cached, caches: &stubCaches{}},
		"no cache block": {
			keeps: true, task: func(t *testing.T) *job.Task { return containerTask(t, nil) }, caches: &stubCaches{},
		},
		"bucket fails": {keeps: true, task: cached, caches: &stubCaches{err: errors.New("s3 is down")}, calls: 1},
		"no bucket":    {keeps: true, task: cached},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := runCached(t, tt.keeps, tt.task(t), tt.caches)

			if p.submitted.CacheTransfer() != nil {
				t.Errorf("the provider saw %+v, want no transfer", p.submitted.CacheTransfer())
			}

			if tt.caches != nil && tt.caches.calls != tt.calls {
				t.Errorf("resolved %d times, want %d", tt.caches.calls, tt.calls)
			}
		})
	}
}
