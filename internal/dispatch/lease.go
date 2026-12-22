// -------------------------------------------------------------------------------
// Dispatch Leases
//
// Author: Alex Freidah
//
// A dispatch is leased to the process running it, which renews the lease until
// every execution has finished through release. A process that dies stops
// renewing, and a server claims the dispatch once the lease lapses. Renewal
// also carries a cancel requested by a server that does not hold it.
// -------------------------------------------------------------------------------

package dispatch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/afreidah/vagabond/internal/events"
	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/panics"
	"github.com/afreidah/vagabond/internal/telemetry"
)

// -------------------------------------------------------------------------
// CONSTANTS
// -------------------------------------------------------------------------

// Leases run for LeaseTTL and are renewed every LeaseRenew by default, so two
// renewals can fail before another server may take the dispatch over.
const (
	LeaseTTL   = 60 * time.Second
	LeaseRenew = 20 * time.Second
)

// ErrLeaseLost reports work stopped because another process claimed its
// dispatch.
var ErrLeaseLost = errors.New("dispatch was taken over by another process")

// ErrCancelRequested reports work stopped because a cancel was requested for
// its dispatch.
var ErrCancelRequested = errors.New("the dispatch was cancelled")

// -------------------------------------------------------------------------
// OWNERS
// -------------------------------------------------------------------------

// ProcessOwner names this process as a dispatch owner: its role, host and
// process ID. Read by people, not compared for anything but equality.
func ProcessOwner(role string) string {
	host, err := os.Hostname()
	if err != nil {
		host = "unknown"
	}

	return fmt.Sprintf("%s:%s:%d", role, host, os.Getpid())
}

// -------------------------------------------------------------------------
// LEASE
// -------------------------------------------------------------------------

// lease is this process's hold on one dispatch: the store lease it writes
// under, the renewal running beside it, the executions working under it, and
// when the dispatch was created, which says how long it ran.
type lease struct {
	id      execution.ID
	key     execution.Lease
	created time.Time
	stop    context.CancelFunc
	done    chan struct{}

	lost      atomic.Bool
	cancelled chan struct{}
	cancel    sync.Once
	runners   sync.WaitGroup
}

// hold starts renewing key on dispatch id, created at created. Renewal runs
// on its own context, untraced since it repeats for the whole run, so a
// cancelled run keeps its lease until its executions are done. A panic in
// renewal loses the lease, which stops the run's writes.
func (d *Dispatcher) hold(ctx context.Context, id execution.ID, key execution.Lease, created time.Time) *lease {
	ctx, cancel := context.WithCancel(telemetry.Untraced(context.WithoutCancel(ctx)))
	l := &lease{
		id: id, key: key, created: created, stop: cancel, done: make(chan struct{}), cancelled: make(chan struct{}),
	}

	// A stop asked for through any server renews the lease at once, and the
	// renewal reports it. Listening starts before hold returns, so a stop asked
	// for after that is never missed.
	stop := d.stopAsked(ctx, id)

	go func() {
		defer close(l.done)
		defer panics.Catch(ctx, d.tel, "renewing the lease", func(error) { l.lose() })

		ticker := time.NewTicker(d.leaseRenew)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			case <-stop:
			}

			requested, err := d.renew(ctx, l)

			// Any failure but a lost lease is left for the next tick: a lease has room for two misses
			if errors.Is(err, execution.ErrStale) {
				l.lose()

				return
			}

			if !requested.IsZero() {
				l.requestCancel()
			}
		}
	}()

	return l
}

// stopAsked returns a channel signalled when someone asks, through any server,
// to stop the dispatch id. Without a waker it returns nil, and a nil channel
// is never signalled, so the lease learns of a stop when it next renews.
func (d *Dispatcher) stopAsked(ctx context.Context, id execution.ID) <-chan struct{} {
	if d.waker == nil {
		return nil
	}

	key := id.String()

	return d.waker.Wake(ctx, func(e *events.Event) bool {
		return e.Topic == events.TopicDispatch && e.Key == key && e.State == events.Stopping
	})
}

// renew extends the lease once and returns any cancel requested since it was
// taken.
func (d *Dispatcher) renew(ctx context.Context, l *lease) (time.Time, error) {
	ctx, cancel := context.WithTimeout(ctx, recordTimeout)
	defer cancel()

	return d.executions.RenewDispatch(ctx, l.id, l.key, d.now().Add(d.leaseTTL))
}

// lose records that the store refused a write under the lease, which means
// another process claimed the dispatch, and stops everything working under it.
func (l *lease) lose() {
	l.lost.Store(true)
	l.requestCancel()
}

// requestCancel tells everything working under the lease to stop. Safe to
// call more than once.
func (l *lease) requestCancel() {
	l.cancel.Do(func() { close(l.cancelled) })
}

// stopped is closed once the dispatch is cancelled or its lease is lost.
func (l *lease) stopped() <-chan struct{} {
	return l.cancelled
}

// stopReason is why work under the lease stopped, nil while it has not.
func (l *lease) stopReason() error {
	select {
	case <-l.stopped():
	default:
		return nil
	}

	if l.taken() {
		return ErrLeaseLost
	}

	return ErrCancelRequested
}

// release stops renewing and waits for the renewal goroutine to exit.
func (l *lease) release() {
	l.stop()
	<-l.done
}

// taken reports whether another process has claimed the dispatch, as a
// refused write or renewal showed.
func (l *lease) taken() bool {
	return l.lost.Load()
}
