// -------------------------------------------------------------------------------
// Quota Standing
//
// Author: Alex Freidah
//
// A provider's quota as one namespace sees it: the provider's own pools and the
// namespace's share of them, each with what it has been charged this period.
// An execution fits only where both layers have room.
// -------------------------------------------------------------------------------

package quota

import "fmt"

// -------------------------------------------------------------------------
// TYPES
// -------------------------------------------------------------------------

// Layer is one set of pools and what each has been charged in its current
// period.
type Layer struct {
	Limits Limits
	Usage  PoolUsage
}

// Standing is a provider's total and Namespace's share of it. The zero value
// enforces nothing.
type Standing struct {
	Namespace string
	Total     Layer
	Share     Layer
}

// Shortfall is the pool an execution does not fit. Namespace is set when the
// pool is the namespace's share rather than the provider's own. Used and
// Needed are in base units.
type Shortfall struct {
	Namespace string
	Pool      Pool
	Used      int64
	Needed    int64
}

// -------------------------------------------------------------------------
// QUERIES
// -------------------------------------------------------------------------

// Unlimited reports whether neither layer has a pool that could refuse an
// execution.
func (s *Standing) Unlimited() bool {
	return s.Total.Limits.Unlimited() && s.Share.Limits.Unlimited()
}

// FreePercent is the tightest remaining allowance among the pools e charges,
// across both layers.
func (s *Standing) FreePercent(e Execution) int {
	return min(s.Total.Limits.FreePercent(s.Total.Usage, e), s.Share.Limits.FreePercent(s.Share.Usage, e))
}

// Exceeded returns the first pool e does not fit, the provider's own before
// the namespace's share, or nil when e fits both.
func (s *Standing) Exceeded(e Execution) *Shortfall {
	if short := s.Total.exceeded(e); short != nil {
		return short
	}

	if short := s.Share.exceeded(e); short != nil {
		short.Namespace = s.Namespace

		return short
	}

	return nil
}

// exceeded returns the first pool of the layer e does not fit, or nil.
func (l *Layer) exceeded(e Execution) *Shortfall {
	pool := l.Limits.Exceeded(l.Usage, e)
	if pool == nil {
		return nil
	}

	return &Shortfall{Pool: *pool, Used: l.Usage[pool.Name], Needed: pool.Meter.charge(e)}
}

// String says whose pool it is, what it has left and what the execution
// needs, in the unit the operator wrote the limit in.
func (s *Shortfall) String() string {
	owner := fmt.Sprintf("pool %q", s.Pool.Name)
	if s.Namespace != "" {
		owner += fmt.Sprintf(" of namespace %q", s.Namespace)
	}

	m := s.Pool.Meter

	return fmt.Sprintf("%s has %s of %s %s left and this task needs %s",
		owner, m.Amount(s.Pool.Remaining(s.Used)), m.Amount(s.Pool.Limit), m.Unit(), m.Amount(s.Needed))
}
