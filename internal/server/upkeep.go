// -------------------------------------------------------------------------------
// Upkeep
//
// Author: Alex Freidah
//
// What the CLI does once per call, the server does on timers: refreshing
// provider capabilities and quota usage, reading which providers are disabled,
// reaping reservations nothing was recorded for, claiming dispatches whose
// owner died, collecting output and done dispatches past their retention,
// reading and rotating the identity signing keys, launching periodic jobs, and
// deploying services; on SIGHUP, reloading the TLS certificates; and, on POST /v1/system/gc,
// collecting at once. A task that fails is logged and runs again at its next
// call, so one failing never stops another. Every run is counted, with when
// each task last succeeded.
// -------------------------------------------------------------------------------

package server

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/afreidah/vagabond/internal/api"
	"github.com/afreidah/vagabond/internal/events"
	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/identity"
	"github.com/afreidah/vagabond/internal/panics"
	"github.com/afreidah/vagabond/internal/tlsconfig"
)

// -------------------------------------------------------------------------
// CONSTANTS
// -------------------------------------------------------------------------

const (
	capabilitiesInterval = time.Minute
	usageInterval        = 15 * time.Second
	disabledInterval     = 5 * time.Second
	reapInterval         = 5 * time.Minute
	claimInterval        = 30 * time.Second
	collectInterval      = time.Hour
)

// -------------------------------------------------------------------------
// TASKS
// -------------------------------------------------------------------------

// upkeepTask is one upkeep task: the short name its metrics carry, and what
// it does, which its failures and panics are logged under.
type upkeepTask struct {
	name string
	what string
}

// Every upkeep task. The startup passes run the same ones.
var (
	capabilitiesTask = upkeepTask{"capabilities", "refreshing provider capabilities"}
	usageTask        = upkeepTask{"usage", "refreshing quota usage"}
	disabledTask     = upkeepTask{"disabled", "reading disabled providers and nodes"}
	reapTask         = upkeepTask{"reap", "resolving abandoned quota reservations"}
	claimTask        = upkeepTask{"claim", "claiming abandoned dispatches"}
	collectTask      = upkeepTask{"gc", "collecting old executions"}
	keysTask         = upkeepTask{"keys", "reading and rotating the signing keys"}
	launchTask       = upkeepTask{"launch", "launching periodic jobs"}
	deployTask       = upkeepTask{"deploy", "deploying services"}
	certificatesTask = upkeepTask{"certificates", "reloading the TLS certificates"}
)

// -------------------------------------------------------------------------
// UPKEEP
// -------------------------------------------------------------------------

// startUpkeep runs every upkeep task on its interval, periodic launches
// whenever one comes, and deploy passes, until ctx is done. The returned group is waited on to
// know they have all stopped.
func (s *Server) startUpkeep(ctx context.Context) *sync.WaitGroup {
	var wg sync.WaitGroup

	wg.Go(func() { s.every(ctx, capabilitiesTask, capabilitiesInterval, s.registry.Refresh) })
	wg.Go(func() { s.every(ctx, usageTask, usageInterval, s.ledger.Refresh) })
	wg.Go(func() { s.every(ctx, disabledTask, disabledInterval, s.refreshDisabled) })
	wg.Go(func() { s.every(ctx, reapTask, reapInterval, s.reap) })
	wg.Go(func() { s.every(ctx, claimTask, s.claimEvery, s.claim) })
	wg.Go(func() {
		s.every(ctx, collectTask, collectInterval, func(ctx context.Context) error {
			_, err := s.collect(ctx)

			return err
		})
	})

	wg.Go(func() { s.every(ctx, keysTask, identity.RefreshEvery, s.keys.Refresh) })

	// Periodic jobs and services get their first pass at once, without holding up serving
	wg.Go(func() { s.repeat(ctx, s.events.Wake(ctx, jobChanged), time.Now(), s.launchPass) })
	wg.Go(func() { s.repeat(ctx, s.events.Wake(ctx, jobChanged), time.Now(), s.deployPass) })

	return &wg
}

// every calls fn each interval until ctx is done, counting each interval from
// the start of the call before. The first call is one interval in; a task that
// needs a pass at startup gets it before serving. An error or a panic in one
// call is logged under the task, and the next call runs as any other.
func (s *Server) every(ctx context.Context, task upkeepTask, interval time.Duration, fn func(context.Context) error) {
	s.repeat(ctx, nil, time.Now().Add(interval), func(ctx context.Context) time.Time {
		next := time.Now().Add(interval)
		s.tick(ctx, task, fn)

		return next
	})
}

// jobChanged picks the events of a job registered, stopped or purged on any
// server. The periodic and deploy passes run again as soon as one is written.
func jobChanged(e *events.Event) bool {
	return e.Topic == events.TopicJob
}

// repeat calls fn when at comes, then again at whatever time each call
// returns, until ctx is done. A receive on wake makes the next call at once;
// a nil wake never does.
func (s *Server) repeat(ctx context.Context, wake <-chan struct{}, at time.Time, fn func(context.Context) time.Time) {
	for {
		timer := time.NewTimer(time.Until(at))

		select {
		case <-ctx.Done():
			timer.Stop()

			return
		case <-wake:
		case <-timer.C:
		}

		timer.Stop()

		at = fn(ctx)
	}
}

// tick calls fn once, logging the error it returns, or a panic in it, under
// the task rather than ending the loop, and counts how the run ended.
func (s *Server) tick(ctx context.Context, task upkeepTask, fn func(context.Context) error) {
	result := "panicked"

	defer func() { s.tel.Metrics.Upkeep.Ran(task.name, result) }()
	defer panics.Catch(ctx, s.tel, task.what, nil)

	err := fn(ctx)

	result = "ok"
	if err != nil {
		result = "failed"
		s.tel.WarnContext(ctx, "upkeep task failed", "task", task.what, "error", err)
	}
}

// reap drops reservations whose execution was never recorded, which a process
// that died between reserving and recording leaves holding quota. Any it
// dropped are logged even when a later one failed.
func (s *Server) reap(ctx context.Context) error {
	reaped, err := s.dispatcher.Reap(ctx)
	if reaped > 0 {
		s.tel.InfoContext(ctx, "resolved abandoned quota reservations", "count", reaped)
	}

	return err
}

// collect deletes output, done dispatches and events past the retention, and
// caches past their max age, logging what it deleted. The hourly task and
// POST /v1/system/gc both run it.
func (s *Server) collect(ctx context.Context) (*api.Collected, error) {
	c, err := s.executions.Collect(ctx, s.now(), s.retain)
	if c != (execution.Collected{}) {
		s.tel.InfoContext(ctx, "collected old executions",
			"logs", c.Logs, "dispatches", c.Dispatches, "executions", c.Executions, "events", c.Events)
	}

	out := &api.Collected{Logs: c.Logs, Dispatches: c.Dispatches, Executions: c.Executions, Events: c.Events}

	if s.caches != nil {
		deleted, pruneErr := s.caches.Prune(ctx, s.now())
		if deleted > 0 {
			s.tel.InfoContext(ctx, "deleted old caches", "count", deleted)
		}

		out.Caches = deleted
		err = errors.Join(err, pruneErr)
	}

	return out, err
}

// collectGarbage runs a collection at once, under the configured retention,
// and answers with what it deleted.
func (s *Server) collectGarbage(r *http.Request) (any, error) {
	c, err := s.collect(r.Context())
	if err != nil {
		return nil, err
	}

	return c, nil
}

// ReloadCertificates reads each pair's certificate and key again as an upkeep
// task, skipping nil pairs. One that fails is logged and counted and keeps the
// pair before, while the others still reload.
func (s *Server) ReloadCertificates(ctx context.Context, pairs ...*tlsconfig.Pair) {
	s.tick(ctx, certificatesTask, func(ctx context.Context) error {
		var errs []error

		for _, pair := range pairs {
			if pair != nil {
				errs = append(errs, pair.Reload())
			}
		}

		err := errors.Join(errs...)
		if err == nil {
			s.tel.InfoContext(ctx, "reloaded the TLS certificates")
		}

		return err
	})
}
