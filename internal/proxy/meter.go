// -------------------------------------------------------------------------------
// Service Metering
//
// Author: Alex Freidah
//
// What one deployment's requests cost its provider's pools, as this server
// saw them. Instance time is estimated from the requests in flight: enough
// instances for them at the service's concurrency, kept until the platform's
// linger has passed after the last request, each busy stretch rounded up as
// the platform bills it. The estimate is charged in blocks: a reservation of
// a minute of every instance and a full load of requests, settled with what
// was used and replaced once mostly spent or five minutes old, so a server
// that dies leaves only a recent reservation, which the reaper drops.
// -------------------------------------------------------------------------------

package proxy

import (
	"context"
	"sync"
	"time"

	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/plugin"
	"github.com/afreidah/vagabond/internal/quota"
)

// -------------------------------------------------------------------------
// CONSTANTS
// -------------------------------------------------------------------------

// When a block is replaced: its age and the share of it used at which it is
// settled and replaced, and how long a provider whose pools refused one is
// left out.
const (
	blockAge   = 5 * time.Minute
	blockSpent = 0.8
	refusedFor = 15 * time.Second
)

// -------------------------------------------------------------------------
// TYPES
// -------------------------------------------------------------------------

// Ledger charges what deployments use against their provider's pools, and
// says how full those pools stand, which ranking reads.
type Ledger interface {
	Reserve(ctx context.Context, id execution.ID, namespace, provider string, e quota.Usage, pays bool) error
	Settle(ctx context.Context, id execution.ID, namespace, provider string, actual quota.Usage) error
	Standing(namespace, provider string) quota.Standing
}

// meter estimates and charges one deployment's use. block is the size each
// block reserves, per the requests one instance takes at once, and most the
// instances the provider runs at most.
//
// inflight is the requests under way and level the instances counted for
// them, which stays at its peak until the deployment goes cold: no request in
// flight and the linger since idle has passed. since is when instance time
// was last added, and period the instance time of the busy stretch so far.
// used is what the current block, held under id since reserved, has covered.
type meter struct {
	ledger              Ledger
	namespace, provider string
	billing             plugin.Billing
	block               quota.Usage
	per, most           int
	now                 func() time.Time

	mu       sync.Mutex
	inflight int
	level    int
	since    time.Time
	idle     time.Time
	period   time.Duration
	used     quota.Usage
	id       execution.ID
	reserved time.Time
	refused  time.Time
}

// newMeter meters a deployment of service on provider, billed as billing
// says, charging namespace's share of the provider's pools.
func newMeter(ledger Ledger, namespace, provider string, service *job.Job, billing plugin.Billing) *meter {
	task := &service.Tasks[0]
	size := plugin.Declared(task)

	return &meter{
		ledger: ledger, namespace: namespace, provider: provider, billing: billing,
		per: task.Service.PerInstance(), most: task.Service.InstanceLimit(), now: time.Now,
		block: plugin.ServiceBlock(task),
		used:  quota.Usage{CPU: size.CPU, Memory: size.Memory, Service: true},
	}
}

// -------------------------------------------------------------------------
// REQUESTS
// -------------------------------------------------------------------------

// admit reports whether the provider can take a request: a block with room
// is held, reserving a new one first when there is none or the one held is
// mostly spent. A provider whose pools refused a block is left out for a
// while, then tried again.
func (m *meter) admit(ctx context.Context) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.now()
	if now.Sub(m.refused) < refusedFor {
		return false
	}

	m.accrue(now)

	if m.id != (execution.ID{}) && m.spent() < blockSpent {
		return true
	}

	if err := m.roll(ctx, now); err != nil {
		m.refused = now

		return false
	}

	return true
}

// start counts a request begun: one more request, and enough instances for
// all those in flight. It reports whether the request found the deployment
// cold.
func (m *meter) start() bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.accrue(m.now())

	cold := m.level == 0

	m.inflight++
	m.level = max(m.level, min((m.inflight+m.per-1)/m.per, m.most))
	m.used.Requests++

	return cold
}

// end counts a request done; the last one in flight starts the linger.
func (m *meter) end() {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.now()
	m.accrue(now)

	if m.inflight--; m.inflight == 0 {
		m.idle = now
	}
}

// -------------------------------------------------------------------------
// BLOCKS
// -------------------------------------------------------------------------

// sweep settles the block of a deployment gone cold, and replaces one held
// past its age while the deployment is busy. Called on a timer, so a block is
// settled even when no request comes to do it.
func (m *meter) sweep(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.now()
	m.accrue(now)

	switch {
	case m.id == (execution.ID{}):
		return nil
	case m.level == 0:
		return m.settle(ctx)
	case now.Sub(m.reserved) >= blockAge:
		return m.roll(ctx, now)
	default:
		return nil
	}
}

// close settles the block held, once the deployment is routed no more.
func (m *meter) close(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.accrue(m.now())

	if m.id == (execution.ID{}) {
		return nil
	}

	return m.settle(ctx)
}

// roll reserves a new block, then settles the one it replaces with what it
// covered. A refused reservation keeps the block held. Called with mu held.
func (m *meter) roll(ctx context.Context, now time.Time) error {
	id, err := execution.NewID()
	if err != nil {
		return err
	}

	if err := m.ledger.Reserve(context.WithoutCancel(ctx), id, m.namespace, m.provider, m.block, false); err != nil {
		return err
	}

	var settled error
	if m.id != (execution.ID{}) {
		settled = m.settle(ctx)
	}

	m.id, m.reserved = id, now

	return settled
}

// settle charges the block held with what it covered and lets it go. Called
// with mu held.
func (m *meter) settle(ctx context.Context) error {
	err := m.ledger.Settle(context.WithoutCancel(ctx), m.id, m.namespace, m.provider, m.used)

	m.id = execution.ID{}
	m.used.Duration, m.used.Requests = 0, 0

	return err
}

// spent is the larger share of the block's instance time or requests used.
// Called with mu held.
func (m *meter) spent() float64 {
	return max(float64(m.used.Duration)/float64(m.block.Duration), float64(m.used.Requests)/float64(m.block.Requests))
}

// -------------------------------------------------------------------------
// ESTIMATE
// -------------------------------------------------------------------------

// accrue adds the instance time since it last ran: level instances while
// requests are in flight, and through the linger after the last one. Once the
// linger has passed, the busy stretch is over: it is billed rounded up to the
// platform's increment and at least its minimum per instance, and the next
// request is a cold start. Called with mu held.
func (m *meter) accrue(now time.Time) {
	if m.level == 0 {
		m.since = now

		return
	}

	until, cold := now, false
	if m.inflight == 0 {
		if end := m.idle.Add(m.billing.Linger); !now.Before(end) {
			until, cold = end, true
		}
	}

	if until.After(m.since) {
		span := time.Duration(m.level) * until.Sub(m.since)
		m.period += span
		m.used.Duration += span
	}

	m.since = now

	if cold {
		billed := max(roundUp(m.period, m.billing.Increment), time.Duration(m.level)*m.billing.Minimum)
		m.used.Duration += billed - m.period
		m.level, m.period = 0, 0
	}
}

// roundUp is d rounded up to a whole number of increments; no increment
// leaves it as it is.
func roundUp(d, increment time.Duration) time.Duration {
	if increment <= 0 {
		return d
	}

	return (d + increment - 1) / increment * increment
}
