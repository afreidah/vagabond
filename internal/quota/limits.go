// -------------------------------------------------------------------------------
// Compiled Quota Pools
//
// Author: Alex Freidah
//
// Turns the budgets an operator writes in config into the form the ledger
// reads. Pools are additive: an execution charges every pool whose meter it
// touches and is admitted only when all of them have headroom, which is what
// lets a daily cap sit inside a monthly one.
// -------------------------------------------------------------------------------

package quota

import (
	"errors"
	"fmt"
	"math"

	"github.com/afreidah/vagabond/internal/hclx"
)

// -------------------------------------------------------------------------
// TYPES
// -------------------------------------------------------------------------

// PoolSpec is one budget as written in config, before compilation. Limit is in
// the meter's natural unit.
type PoolSpec struct {
	Name   string
	Meter  Meter
	Limit  int64
	Period Period
}

// Pool is a compiled budget. Limit is in the meter's base unit so it compares
// directly against a counter.
type Pool struct {
	Name   string
	Meter  Meter
	Period Period
	Limit  int64
}

// Limits is one provider's compiled budgets. The zero value enforces nothing,
// which is what a provider an operator declared no quotas for means.
type Limits struct {
	pools []Pool
}

// PoolUsage is what has been charged to each of one provider's pools, each in
// its own current period. Pools are additive, so these do not sum to a
// provider's total and must not be reported as if they did.
type PoolUsage map[string]int64

// -------------------------------------------------------------------------
// CONSTRUCTOR
// -------------------------------------------------------------------------

// NewLimits compiles an operator's budgets, refusing a config it cannot
// enforce rather than resolving it silently in one direction.
func NewLimits(specs []PoolSpec) (Limits, error) {
	if len(specs) == 0 {
		return Limits{}, nil
	}

	pools := make([]Pool, 0, len(specs))
	seen := make(map[string]bool, len(specs))

	for _, spec := range specs {
		pool, err := compile(spec, seen)
		if err != nil {
			return Limits{}, err
		}

		seen[pool.Name] = true
		pools = append(pools, pool)
	}

	return Limits{pools: pools}, nil
}

// Check reports what is wrong with each spec, in order and nil for a good one,
// so a caller can point at each bad pool where it was written. NewLimits
// applies the same rules.
func Check(specs []PoolSpec) []error {
	errs := make([]error, len(specs))
	seen := make(map[string]bool, len(specs))

	for i, spec := range specs {
		_, errs[i] = compile(spec, seen)
		seen[spec.Name] = true
	}

	return errs
}

// compile validates one spec and converts its limit to base units. Every
// attribute is required, since no default is safe to assume.
func compile(spec PoolSpec, seen map[string]bool) (Pool, error) {
	switch {
	case spec.Name == "":
		return Pool{}, errors.New("pool has no name")
	case seen[spec.Name]:
		return Pool{}, fmt.Errorf("pool %q is declared twice; a pool name is what its usage is counted "+
			"under, so it must identify one budget", spec.Name)
	case !spec.Meter.Valid():
		return Pool{}, fmt.Errorf("pool %q meters %q, which is not something Vagabond counts; known "+
			"meters are %s", spec.Name, spec.Meter, hclx.Join(Meters()))
	case !spec.Period.Valid():
		return Pool{}, fmt.Errorf("pool %q resets %q; known periods are %s", spec.Name, spec.Period, hclx.Join(Periods()))
	case spec.Limit <= 0:
		return Pool{}, fmt.Errorf("pool %q has a limit of %d; a pool exists to refuse an execution, so "+
			"its limit must be positive", spec.Name, spec.Limit)
	}

	limit, err := baseLimit(spec)
	if err != nil {
		return Pool{}, err
	}

	return Pool{
		Name:   spec.Name,
		Meter:  spec.Meter,
		Period: spec.Period,
		Limit:  limit,
	}, nil
}

// baseLimit converts a limit to base units, refusing one large enough that the
// counter comparing against it would overflow.
func baseLimit(spec PoolSpec) (int64, error) {
	scale := spec.Meter.scale()
	if spec.Limit > math.MaxInt64/scale {
		return 0, fmt.Errorf("pool %q has a limit of %d %s, too large to count", spec.Name, spec.Limit, spec.Meter.Unit())
	}

	return spec.Limit * scale, nil
}

// -------------------------------------------------------------------------
// ACCESSORS
// -------------------------------------------------------------------------

// Pools returns every compiled pool in configured order. The ledger reports a
// pool whether or not anything charged it this period.
func (l Limits) Pools() []Pool {
	return l.pools
}

// Unlimited reports whether no pool can refuse an execution, which keeps an
// unconstrained provider off the counter read path entirely. Every compiled
// pool enforces a positive limit, so this is simply whether any were declared.
func (l Limits) Unlimited() bool {
	return len(l.pools) == 0
}

// -------------------------------------------------------------------------
// CHARGING
// -------------------------------------------------------------------------

// Deltas reports what e charges each pool, in base units, omitting the pools
// it does not touch.
func (l Limits) Deltas(e Execution) map[string]int64 {
	if len(l.pools) == 0 {
		return nil
	}

	deltas := make(map[string]int64, len(l.pools))

	for _, p := range l.pools {
		if charge := p.Meter.charge(e); charge > 0 {
			deltas[p.Name] = charge
		}
	}

	return deltas
}

// Exceeded returns the first pool e does not fit in, or nil when it fits
// everywhere. A caller explaining a refusal names the pool from this.
func (l Limits) Exceeded(usage PoolUsage, e Execution) *Pool {
	for i := range l.pools {
		p := &l.pools[i]

		charge := p.Meter.charge(e)
		if charge == 0 {
			continue
		}

		if usage[p.Name]+charge > p.Limit {
			return p
		}
	}

	return nil
}

// Within reports whether e fits every pool that could refuse it, given what
// those pools have already been charged this period.
func (l Limits) Within(usage PoolUsage, e Execution) bool {
	return l.Exceeded(usage, e) == nil
}

// FreePercent is the tightest remaining allowance among the pools e charges,
// which is what provider.free_quota_percent reports. A pool e does not charge
// cannot drag it down, and with no pool charged it is 100.
func (l Limits) FreePercent(usage PoolUsage, e Execution) int {
	percent := 100

	for i := range l.pools {
		p := &l.pools[i]

		if p.Meter.charge(e) == 0 {
			continue
		}

		percent = min(percent, p.FreePercent(usage[p.Name]))
	}

	return percent
}

// Remaining is the base units left in the pool.
func (p *Pool) Remaining(used int64) int64 {
	return max(p.Limit-used, 0)
}

// FreePercent is the pool's remaining allowance, floored so that a pool with a
// sliver left reports 0 rather than 1.
func (p *Pool) FreePercent(used int64) int {
	if used <= 0 {
		return 100
	}

	return int(p.Remaining(used) * 100 / p.Limit)
}
