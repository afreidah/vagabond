// -------------------------------------------------------------------------------
// The Dispatcher
//
// Author: Alex Freidah
//
// Admission and ranking already decide where a task should go; this runs it
// there. The selection is not reimplemented here: the same Admit and Rank a
// plan calls are called again, so what `job plan` printed and what a run does
// cannot drift apart. Each attempt is driven by a runner that holds it under
// the dispatch's lease until it is released.
// -------------------------------------------------------------------------------

package dispatch

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"github.com/afreidah/vagabond/internal/backoff"
	"github.com/afreidah/vagabond/internal/events"
	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/identity"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/ledger"
	"github.com/afreidah/vagabond/internal/panics"
	"github.com/afreidah/vagabond/internal/plugin"
	"github.com/afreidah/vagabond/internal/quota"
	"github.com/afreidah/vagabond/internal/scheduler"
	"github.com/afreidah/vagabond/internal/telemetry"
)

// -------------------------------------------------------------------------
// TYPES
// -------------------------------------------------------------------------

// Registry is the part of the provider registry dispatch needs, declared here
// so a test supplies it without constructing providers.
type Registry interface {
	Inputs(namespace string, standing func(namespace, provider string) quota.Standing) []scheduler.Input
	Provider(name string) (plugin.Provider, bool)
	Recredential(ctx context.Context, name string) (bool, error)
}

// Ledger is the account every dispatch charges, declared here for the same
// reason as Registry. Reserve refuses with a *ledger.Refusal when the charge
// would pass a limit and pays is false; any other error means the charge was
// not made, and nothing is dispatched on it.
type Ledger interface {
	Reserve(ctx context.Context, id execution.ID, namespace, provider string, e quota.Usage, pays bool) error
	Settle(ctx context.Context, id execution.ID, namespace, provider string, actual quota.Usage) error
	Drop(ctx context.Context, id execution.ID) error
	Reserved(ctx context.Context, id execution.ID) (bool, error)
	Reap(ctx context.Context, orphaned ledger.Orphaned) (int, error)
	Refresh(ctx context.Context) error
	Standing(namespace, provider string) quota.Standing
}

// Executions is where every run and attempt is recorded, declared here for the
// same reason as Registry. Everything written for a dispatch and its
// executions names the dispatch's lease, and a lease no longer held is
// execution.ErrStale.
type Executions interface {
	CreateDispatch(ctx context.Context, d *execution.Dispatch) error
	FinishDispatch(ctx context.Context, d *execution.Dispatch) error
	CloseDispatch(ctx context.Context, id execution.ID, lease execution.Lease, at time.Time) error
	RenewDispatch(ctx context.Context, id execution.ID, lease execution.Lease, until time.Time) (time.Time, error)
	DispatchExecutions(ctx context.Context, dispatch execution.ID) ([]*execution.Record, error)
	Create(ctx context.Context, r *execution.Record, lease execution.Lease) error
	Save(ctx context.Context, r *execution.Record, lease execution.Lease) error
	Get(ctx context.Context, id execution.ID) (*execution.Record, error)
	AppendLog(ctx context.Context, id execution.ID, seq int64, data []byte, keepFrom int64, lease execution.Lease) error
	ReadLog(ctx context.Context, id execution.ID, fromSeq int64, each func(seq int64, data []byte) error) error
}

// Renderer renders a task's templates and signs its identities for the
// workload w, returning the copy of the task one submission runs: the
// variables its environment gains and the files it is given.
type Renderer interface {
	Render(ctx context.Context, w identity.Workload, task *job.Task) (*job.Task, error)
}

// Caches resolves how one submission in namespace restores and saves its
// task's cache c, for a task that runs at most timeout.
type Caches interface {
	Resolve(ctx context.Context, namespace string, c *job.Cache, timeout time.Duration) (*job.CacheTransfer, error)
}

// Waker signals the dispatcher when an event it cares about is written, on
// this server or another. A held lease uses it to hear that someone asked to
// stop its run, instead of waiting for its next renewal to find out.
type Waker interface {
	Wake(ctx context.Context, pick func(*events.Event) bool) <-chan struct{}
}

// Origin is what a task runs for: the job, the namespace it runs in, and the
// dispatch it belongs to. JobVersion is 0 for a job run from a file. Begin
// mints the dispatch ID when it is zero and holds the dispatch's lease.
type Origin struct {
	Namespace  string
	Job        string
	JobVersion int64
	Dispatch   execution.ID

	lease *lease
}

// Dispatcher runs jobs against the providers a registry holds. sleep is
// injected so tests do not wait out real backoff.
type Dispatcher struct {
	registry   Registry
	ledger     Ledger
	executions Executions
	tel        *telemetry.Telemetry
	owner      string        // who this process's dispatches are leased to
	leaseTTL   time.Duration // how long a lease runs unrenewed
	leaseRenew time.Duration // how often a held lease is renewed
	now        func() time.Time
	poll       Poll
	sleep      func(ctx context.Context, d time.Duration) error
	tiers      job.TierMode // the deployment's tier mode; empty is the default
	renderer   Renderer     // renders tasks' templates at submit; nil refuses them
	caches     Caches       // resolves tasks' caches at submit; nil runs every task without its cache
	waker      Waker        // tells a lease its run was asked to stop; nil leaves that to renewal

	maxLogBytes int64 // how much of an execution's output is kept, the end of it
}

// recordTimeout bounds one store write, made on a context of its own so an
// interrupted run is still recorded.
const recordTimeout = 10 * time.Second

// -------------------------------------------------------------------------
// CONSTRUCTOR
// -------------------------------------------------------------------------

// Option configures a Dispatcher.
type Option func(*Dispatcher)

// WithPoll replaces the polling schedule.
func WithPoll(p Poll) Option {
	return func(d *Dispatcher) { d.poll = p }
}

// WithSleeper replaces waiting, for tests.
func WithSleeper(sleep func(ctx context.Context, d time.Duration) error) Option {
	return func(d *Dispatcher) { d.sleep = sleep }
}

// WithOwner names who this dispatcher's dispatches are leased to, in place of
// ProcessOwner("vagabond").
func WithOwner(owner string) Option {
	return func(d *Dispatcher) { d.owner = owner }
}

// WithLease replaces how long a lease runs and how often it is renewed, in
// place of LeaseTTL and LeaseRenew. For tests that cannot wait a minute for one
// to lapse.
func WithLease(ttl, renew time.Duration) Option {
	return func(d *Dispatcher) { d.leaseTTL, d.leaseRenew = ttl, renew }
}

// WithTierMode sets how provider tiers order candidates for a job that does
// not say, in place of job.DefaultTierMode.
func WithTierMode(mode job.TierMode) Option {
	return func(d *Dispatcher) { d.tiers = mode }
}

// WithMaxLogBytes sets how much of an execution's output is kept, in place of
// execution.DefaultMaxLogBytes. Past it the front is dropped.
func WithMaxLogBytes(n int64) Option {
	return func(d *Dispatcher) { d.maxLogBytes = n }
}

// WithTelemetry sets what the dispatcher logs, traces and counts through,
// under its own name, in place of keeping nothing.
func WithTelemetry(tel *telemetry.Telemetry) Option {
	return func(d *Dispatcher) { d.tel = tel }
}

// WithRenderer renders tasks' templates at submit. Without one, a task with
// templates fails as internal.
func WithRenderer(r Renderer) Option {
	return func(d *Dispatcher) { d.renderer = r }
}

// WithCaches resolves the caches of tasks submitted to a provider that keeps
// them. Without it, every task runs without its cache.
func WithCaches(c Caches) Option {
	return func(d *Dispatcher) { d.caches = c }
}

// WithWaker lets a held lease hear at once that someone asked to stop its
// run. Without one, the lease finds out when it next renews.
func WithWaker(w Waker) Option {
	return func(d *Dispatcher) { d.waker = w }
}

// New builds a dispatcher over a registry, charging ledger for what it runs and
// recording every attempt in executions. Both are arguments rather than
// options, since a dispatcher that charges or records nothing is the failure
// each exists to prevent.
func New(registry Registry, ledger Ledger, executions Executions, opts ...Option) *Dispatcher {
	d := &Dispatcher{
		registry:   registry,
		ledger:     ledger,
		executions: executions,
		owner:      ProcessOwner("vagabond"),
		leaseTTL:   LeaseTTL,
		leaseRenew: LeaseRenew,
		now:        time.Now,
		poll:       DefaultPoll,
		sleep:      backoff.Sleep,

		maxLogBytes: execution.DefaultMaxLogBytes,
	}

	for _, opt := range opts {
		opt(d)
	}

	d.tel = d.tel.Named("dispatch")

	return d
}

// -------------------------------------------------------------------------
// RUNNING A JOB
// -------------------------------------------------------------------------

// Begin records a run of j as running, with its metadata, leased to this
// dispatcher's owner under its first epoch, and returns origin with its
// dispatch ID, minting one when it has none. A run that cannot be recorded
// must not start.
func (d *Dispatcher) Begin(ctx context.Context, origin Origin, j *job.Job) (Origin, error) {
	origin.Job = j.Name

	if origin.Dispatch.IsZero() {
		id, err := execution.NewID()
		if err != nil {
			return origin, plugin.Internal(fmt.Errorf("generating a dispatch id: %w", err))
		}

		origin.Dispatch = id
	}

	now := d.now()

	record := &execution.Dispatch{
		ID:         origin.Dispatch,
		Namespace:  origin.Namespace,
		Job:        j.Name,
		JobVersion: origin.JobVersion,
		Tasks:      len(j.Tasks),
		Meta:       j.Metadata(),
		State:      execution.DispatchRunning,
		Owner:      d.owner,
		Epoch:      1,
		LeaseUntil: now.Add(d.leaseTTL),
		Created:    now,
	}

	if err := d.executions.CreateDispatch(ctx, record); err != nil {
		return origin, fmt.Errorf("recording dispatch %s: %w", origin.Dispatch, err)
	}

	origin.lease = d.hold(ctx, origin.Dispatch, record.Lease(), now)

	return origin, nil
}

// Finish records how a begun run ended, succeeded or failed on the tasks'
// verdicts or unanswered with runErr, then waits for every execution to finish
// through release before closing the dispatch and its lease.
func (d *Dispatcher) Finish(ctx context.Context, origin Origin, outcome *JobOutcome, runErr error) {
	state, reason := execution.DispatchFailed, ""

	switch {
	case runErr != nil:
		state, reason = execution.DispatchUnanswered, runErr.Error()
	case outcome.Succeeded():
		state = execution.DispatchSucceeded
	}

	d.end(ctx, origin, state, reason)
}

// end records state as the dispatch's verdict, counting it with how long the
// dispatch ran, waits for its executions, and closes it. A lease another
// process claimed is left to it.
func (d *Dispatcher) end(ctx context.Context, origin Origin, state execution.DispatchState, reason string) {
	defer origin.lease.release()

	work := context.WithoutCancel(ctx)
	ended := d.now()

	err := d.persist(work, func(ctx context.Context) error {
		return d.executions.FinishDispatch(ctx, &execution.Dispatch{
			ID:         origin.Dispatch,
			Namespace:  origin.Namespace,
			Job:        origin.Job,
			JobVersion: origin.JobVersion,
			State:      state,
			Error:      reason,
			Owner:      origin.lease.key.Owner,
			Epoch:      origin.lease.key.Epoch,
			Ended:      ended,
		})
	})
	if err != nil {
		return
	}

	d.tel.Metrics.Dispatch.Finished.WithLabelValues(string(state)).Inc()
	d.tel.Metrics.Dispatch.Duration.WithLabelValues(string(state)).Observe(ended.Sub(origin.lease.created).Seconds())

	d.close(work, origin.lease)
}

// close waits for every execution under l to finish its steps, then records
// the dispatch done, which ends its lease.
func (d *Dispatcher) close(ctx context.Context, l *lease) {
	l.runners.Wait()

	if l.taken() {
		return
	}

	_ = d.persist(ctx, func(ctx context.Context) error {
		return d.executions.CloseDispatch(ctx, l.id, l.key, d.now())
	})
}

// Run executes every task in a job, in declaration order, under the dispatch
// Begin recorded. Tasks read as steps, so the first that fails or cannot be
// dispatched stops the job; the outcome holds what ran even alongside an error.
// A panic ends the run with it as an internal error.
func (d *Dispatcher) Run(ctx context.Context, origin Origin, j *job.Job) (outcome *JobOutcome, err error) {
	if origin.Dispatch.IsZero() {
		return nil, plugin.Internal(errors.New("run of a dispatch that was never begun"))
	}

	defer panics.Catch(ctx, d.tel, "dispatch", func(p error) { err = plugin.Internal(p) })

	origin.Job = j.Name
	outcome = &JobOutcome{Job: j.Name, Dispatch: origin.Dispatch}

	for i := range j.Tasks {
		task := &j.Tasks[i]

		if err := origin.lease.stopReason(); err != nil {
			return outcome, err
		}

		result, err := d.RunTask(ctx, origin, task, j.Routing)
		if result != nil {
			outcome.Tasks = append(outcome.Tasks, *result)
		}

		if err != nil {
			return outcome, fmt.Errorf("task %q: %w", task.Name, err)
		}

		if !result.Succeeded() {
			return outcome, nil
		}
	}

	return outcome, nil
}

// -------------------------------------------------------------------------
// RUNNING A TASK
// -------------------------------------------------------------------------

// RunTask admits, ranks, and executes one task under a span of its own,
// trying candidates in ranked order until one gives an answer of any kind.
// Usage is re-read first so admission sees earlier tasks' charges; a failed
// read keeps the last snapshot, since reserving is what enforces the limit.
// Every provider admission turned down is counted by reason.
func (d *Dispatcher) RunTask(
	ctx context.Context, origin Origin, task *job.Task, routing *job.Routing,
) (*TaskOutcome, error) {
	op := telemetry.Op{Name: "task", Attrs: []attribute.KeyValue{telemetry.AttrTask.String(task.Name)}}

	return telemetry.Run(ctx, d.tel, op, func(ctx context.Context) (*TaskOutcome, error) {
		req, diags := scheduler.NewRequest(task, routing, d.tiers)
		if diags.HasErrors() {
			return nil, fmt.Errorf("building the request: %s", diags.Error())
		}

		_ = d.ledger.Refresh(ctx)

		admitted := scheduler.Admit(req, d.registry.Inputs(origin.Namespace, d.ledger.Standing))

		for _, r := range admitted.Rejections {
			d.tel.Metrics.Dispatch.Rejections.WithLabelValues(r.Provider, string(r.Reason)).Inc()
		}

		outcome := &TaskOutcome{Task: task.Name}

		if len(admitted.Candidates) == 0 {
			return outcome, noCandidates(admitted.Rejections)
		}

		return d.attempt(ctx, origin, req, scheduler.Rank(req, admitted.Candidates), outcome)
	})
}

// attempt works down the ranking until something answers or the budget runs
// out, counting how each attempt went. The budget counts submissions, so a
// refused reservation spends none, and each candidate is tried at most once:
// retrying one mid-outage only delays the same failure.
func (d *Dispatcher) attempt(
	ctx context.Context, origin Origin, req *scheduler.Request, ranking scheduler.Ranking, outcome *TaskOutcome,
) (*TaskOutcome, error) {
	policy := retryPolicy(req.Task)
	budget := policy.budget()

	var (
		lastErr       error
		tried, waited int
		previous      execution.ID
	)

	for i := 0; i < len(ranking) && tried < budget; i++ {
		cand := &ranking[i]
		name := cand.Provider

		provider, ok := d.registry.Provider(name)
		if !ok {
			return outcome, fmt.Errorf("%w: %s", ErrNoProvider, name)
		}

		// Before the reservation, so giving up during the wait leaves nothing held
		if err := d.pause(ctx, policy, tried, waited); err != nil {
			return outcome, err
		}

		waited = tried
		target := plugin.Target(provider, cand.Node)

		rec, err := d.prepare(ctx, origin, req, cand, target, tried+1, previous)
		if refused(err) {
			outcome.Attempts = append(outcome.Attempts, Attempt{
				Provider: name, ID: rec.ID, Err: err, Refused: true,
			})
			lastErr = err

			d.tel.Metrics.Dispatch.Attempts.WithLabelValues(name, "refused").Inc()

			continue
		}

		if err != nil {
			return outcome, err
		}

		previous = rec.ID
		tried++

		run := d.newRunner(target, origin.lease, rec)
		run.task = req.Task
		run.caches = cand.Capabilities.Features.Has(plugin.FeatureCaches)

		ended := run.start(ctx).wait()

		outcome.Attempts = append(outcome.Attempts, Attempt{Provider: name, ID: rec.ID, Err: ended.err})

		if ended.err == nil {
			outcome.Provider = name
			outcome.ID = rec.ID
			outcome.State = ended.state
			outcome.Result = ended.result

			d.tel.Metrics.Dispatch.Attempts.WithLabelValues(name, "answered").Inc()

			return outcome, nil
		}

		// An internal fault fails identically on every provider
		if !plugin.Reroutable(ended.err) {
			d.tel.Metrics.Dispatch.Attempts.WithLabelValues(name, "failed").Inc()

			return outcome, ended.err
		}

		d.tel.Metrics.Dispatch.Attempts.WithLabelValues(name, "rerouted").Inc()

		lastErr = ended.err
	}

	// Every candidate refused its reservation, so nothing was attempted
	if tried == 0 {
		return outcome, fmt.Errorf("%w: %w", ErrNoCandidates, lastErr)
	}

	return outcome, fmt.Errorf("%w: %w", ErrExhausted, lastErr)
}

// prepare mints an execution ID, reserves the candidate's quota for it, and
// room on its node when it is one, then records it as pending under the
// dispatch's lease. A refusal of either returns alongside the record. The ID
// is per attempt because it is the submission idempotency key.
func (d *Dispatcher) prepare(
	ctx context.Context, origin Origin, req *scheduler.Request, cand *scheduler.ScoredCandidate,
	target plugin.Provider, attempt int, previous execution.ID,
) (*execution.Record, error) {
	name := cand.Provider

	id, err := execution.NewID()
	if err != nil {
		return nil, plugin.Internal(fmt.Errorf("generating an execution id: %w", err))
	}

	rec := &execution.Record{
		ID:         id,
		State:      execution.StatePending,
		UpdatedAt:  d.now(),
		Namespace:  origin.Namespace,
		Job:        origin.Job,
		JobVersion: origin.JobVersion,
		Dispatch:   origin.Dispatch,
		Task:       req.Task.Name,
		Provider:   name,
		Node:       cand.Node,
		Attempt:    attempt,
		Previous:   previous,
		CPU:        req.Execution.CPU,
		Memory:     req.Execution.Memory,
		Timeout:    req.Execution.Duration,
	}

	// A paying job passed admission's quota check, so its reservation is uncapped
	if err := d.ledger.Reserve(ctx, id, origin.Namespace, name, req.Execution, req.WillPay()); err != nil {
		if refused(err) {
			return rec, err
		}

		return nil, fmt.Errorf("reserving quota on %s: %w", name, err)
	}

	// A full node spends no attempt; its charge is dropped, or reaped unrecorded
	if reserver, ok := target.(plugin.Reserver); ok {
		if err := reserver.Reserve(ctx, id, req.Task); err != nil {
			_ = d.ledger.Drop(ctx, id)

			return rec, err
		}
	}

	// Unrecorded, nothing would settle the charge; the node's room lapses on its own
	if err := d.executions.Create(ctx, rec, origin.lease.key); err != nil {
		_ = d.ledger.Drop(ctx, id)

		if errors.Is(err, execution.ErrStale) {
			origin.lease.lose()
		}

		return nil, fmt.Errorf("recording execution %s: %w", id, err)
	}

	return rec, nil
}

// pause waits out the backoff before every submission but the first, once per
// submission: waited is the submission count it last waited after, so a
// reservation refused after the wait does not make the next one wait again.
func (d *Dispatcher) pause(ctx context.Context, p policy, tried, waited int) error {
	if tried == waited {
		return nil
	}

	return d.sleep(ctx, p.backoff(tried))
}

// refused reports whether err is the ledger or a node turning a reservation
// down.
func refused(err error) bool {
	_, refusal := errors.AsType[*ledger.Refusal](err)

	return refusal || errors.Is(err, plugin.ErrNoRoom)
}

// -------------------------------------------------------------------------
// STORE WRITES
// -------------------------------------------------------------------------

// persist makes write until the store takes it, waiting longer after each
// failure while the store is unreachable, and counting each retry. A write
// refused because the lease moved ends it with ErrLeaseLost; ctx ending ends
// it with its error.
func (d *Dispatcher) persist(ctx context.Context, write func(ctx context.Context) error) error {
	for n := 0; ; n++ {
		wctx, cancel := context.WithTimeout(ctx, recordTimeout)
		err := write(wctx)

		cancel()

		switch {
		case err == nil:
			return nil
		case errors.Is(err, execution.ErrStale):
			return fmt.Errorf("%w: %w", ErrLeaseLost, err)
		}

		d.tel.Metrics.Store.WriteRetries.Inc()
		d.tel.WarnContext(ctx, "store write failed, retrying", "error", err)

		if err := d.sleep(ctx, backoff.Exponential(persistRetry, persistRetryMax, n)); err != nil {
			return err
		}
	}
}
