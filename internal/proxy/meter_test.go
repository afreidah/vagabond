// -------------------------------------------------------------------------------
// Service Metering Tests
//
// Author: Alex Freidah
//
// The estimate of instance time from requests in flight, through the linger
// and rounded as the platform bills, and the blocks it is charged in:
// replaced once mostly spent or old, settled once the deployment goes cold or
// is routed no more, and a refused block leaving the provider out a while.
// -------------------------------------------------------------------------------

package proxy

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/plugin"
	"github.com/afreidah/vagabond/internal/quota"
)

// books is a ledger that records what it reserved and settled, refusing every
// reservation while refuse is set.
type books struct {
	refuse   bool
	reserved []quota.Usage
	settled  []quota.Usage
	open     map[execution.ID]bool
}

// Reserve records e under id, or refuses.
func (b *books) Reserve(_ context.Context, id execution.ID, _, _ string, e quota.Usage, _ bool) error {
	if b.refuse {
		return errors.New("the pool is full")
	}

	if b.open == nil {
		b.open = make(map[execution.ID]bool)
	}

	b.open[id] = true
	b.reserved = append(b.reserved, e)

	return nil
}

// Settle records actual against a reservation held, and fails for any other.
func (b *books) Settle(_ context.Context, id execution.ID, _, _ string, actual quota.Usage) error {
	if !b.open[id] {
		return errors.New("no such reservation")
	}

	delete(b.open, id)
	b.settled = append(b.settled, actual)

	return nil
}

// Standing is every pool empty.
func (b *books) Standing(string, string) quota.Standing {
	return quota.Standing{}
}

// clock is a meter's time, moved by hand.
type clock struct {
	at time.Time
}

// advance moves the clock on by d.
func (c *clock) advance(d time.Duration) {
	c.at = c.at.Add(d)
}

// meterFor is a meter over b for a service taking per requests an instance
// and up to instances of them, billed as billing says, on a clock of its own.
func meterFor(b *books, per, instances int, billing plugin.Billing) (*meter, *clock) {
	service := &job.Job{Tasks: []job.Task{{
		Resources: &job.Resources{CPU: new(500), Memory: new(256)},
		Service:   &job.Service{Port: 80, Concurrency: new(per), MaxInstances: new(instances)},
	}}}

	c := &clock{at: time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)}
	m := newMeter(b, "default", "box", service, billing)
	m.now = func() time.Time { return c.at }

	return m, c
}

// request admits and starts one request, failing the test when the meter
// refuses it.
func request(t *testing.T, m *meter) {
	t.Helper()

	if !m.admit(t.Context()) {
		t.Fatal("admit() refused a request")
	}

	m.start()
}

// A block reserves a minute of every instance and a full load of requests.
func TestMeter_BlockSize(t *testing.T) {
	b := &books{}
	m, _ := meterFor(b, 2, 3, plugin.Billing{})

	request(t, m)

	want := quota.Usage{CPU: 500, Memory: 256, Duration: 3 * time.Minute, Requests: 6, Service: true}
	if len(b.reserved) != 1 || b.reserved[0] != want {
		t.Errorf("reserved %+v, want %+v", b.reserved, want)
	}
}

// Instances follow the requests in flight at the service's concurrency, and
// stay at their peak through the linger after the last request; going cold
// settles the block with every request and all that instance time.
func TestMeter_InstanceTimeThroughTheLinger(t *testing.T) {
	b := &books{}
	m, c := meterFor(b, 2, 3, plugin.Billing{Linger: time.Minute, Increment: time.Second})

	request(t, m)
	c.advance(10 * time.Second)
	request(t, m)
	c.advance(10 * time.Second)
	request(t, m)
	c.advance(10 * time.Second)

	for range 3 {
		m.end()
	}

	// Inside the linger nothing is settled
	c.advance(59 * time.Second)

	if err := m.sweep(t.Context()); err != nil || len(b.settled) != 0 {
		t.Fatalf("sweep() inside the linger = %v, settled %+v", err, b.settled)
	}

	c.advance(time.Hour)

	if err := m.sweep(t.Context()); err != nil {
		t.Fatalf("sweep() = %v", err)
	}

	// One instance for 20s, two for 10s, and both through the minute's linger
	want := 20*time.Second + 2*10*time.Second + 2*time.Minute
	if len(b.settled) != 1 || b.settled[0].Duration != want || b.settled[0].Requests != 3 || !b.settled[0].Service {
		t.Errorf("settled %+v, want %s and 3 requests of a service", b.settled, want)
	}
}

// Requests beyond every instance's concurrency share the instances there are,
// so the instance time counts no more than max_instances.
func TestMeter_InstancesStopAtTheLimit(t *testing.T) {
	b := &books{}
	m, c := meterFor(b, 1, 2, plugin.Billing{Increment: time.Second})

	for range 5 {
		request(t, m)
	}

	c.advance(10 * time.Second)

	for range 5 {
		m.end()
	}

	if err := m.sweep(t.Context()); err != nil {
		t.Fatalf("sweep() = %v", err)
	}

	// The blocks roll as the requests spend them, so their sum is the charge
	var total time.Duration
	for _, s := range b.settled {
		total += s.Duration
	}

	if want := 2 * 10 * time.Second; total != want {
		t.Errorf("settled %+v, %s in all, want %s of instance time", b.settled, total, want)
	}
}

// A busy stretch is billed rounded up to the platform's increment, and at
// least its minimum.
func TestMeter_Rounding(t *testing.T) {
	tests := []struct {
		name    string
		billing plugin.Billing
		want    time.Duration
	}{
		{"increment", plugin.Billing{Increment: 100 * time.Millisecond}, 300 * time.Millisecond},
		{"minimum", plugin.Billing{Increment: 100 * time.Millisecond, Minimum: time.Second}, time.Second},
		{"neither", plugin.Billing{}, 250 * time.Millisecond},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &books{}
			m, c := meterFor(b, 1, 1, tt.billing)

			request(t, m)
			c.advance(250 * time.Millisecond)
			m.end()
			c.advance(time.Millisecond)

			if err := m.sweep(t.Context()); err != nil || len(b.settled) != 1 || b.settled[0].Duration != tt.want {
				t.Errorf("sweep() = %v, settled %+v; want %s", err, b.settled, tt.want)
			}
		})
	}
}

// A block mostly spent is replaced before the next request: the new one is
// reserved, then the old one settled with what it covered.
func TestMeter_RollsASpentBlock(t *testing.T) {
	b := &books{}
	m, _ := meterFor(b, 10, 1, plugin.Billing{})

	for range 9 {
		request(t, m)
	}

	if len(b.reserved) != 2 || len(b.settled) != 1 || b.settled[0].Requests != 8 {
		t.Errorf("reserved %d, settled %+v; want a second block after 8 of 10 requests", len(b.reserved), b.settled)
	}
}

// A block held past its age while requests are in flight is replaced by the
// sweep, and one routed no more is settled on close.
func TestMeter_OldAndClosedBlocks(t *testing.T) {
	b := &books{}
	m, c := meterFor(b, 10, 1, plugin.Billing{})

	request(t, m)
	c.advance(blockAge)

	if err := m.sweep(t.Context()); err != nil || len(b.reserved) != 2 || len(b.settled) != 1 {
		t.Fatalf("sweep() = %v, reserved %d, settled %d; want the old block replaced", err, len(b.reserved), len(b.settled))
	}

	if err := m.close(t.Context()); err != nil || len(b.settled) != 2 || len(b.open) != 0 {
		t.Errorf("close() = %v, settled %d, open %d; want the last block settled", err, len(b.settled), len(b.open))
	}

	if err := m.close(t.Context()); err != nil || len(b.settled) != 2 {
		t.Errorf("close() again = %v, settled %d; want nothing more", err, len(b.settled))
	}
}

// A provider whose pools refuse a block takes no request, and is not asked
// again until the wait is over.
func TestMeter_RefusedBlock(t *testing.T) {
	b := &books{refuse: true}
	m, c := meterFor(b, 10, 1, plugin.Billing{})

	if m.admit(t.Context()) {
		t.Fatal("admit() with the pool full took the request")
	}

	b.refuse = false
	c.advance(refusedFor - time.Second)

	if m.admit(t.Context()) || len(b.reserved) != 0 {
		t.Fatal("admit() asked the ledger again within the wait")
	}

	c.advance(time.Second)

	if !m.admit(t.Context()) {
		t.Error("admit() after the wait refused")
	}
}
