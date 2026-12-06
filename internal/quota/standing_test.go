// -------------------------------------------------------------------------------
// Quota Standing Tests
//
// Author: Alex Freidah
//
// Both layers bind: the tighter one sets the free share, and the provider's
// own pools are named before the namespace's when both are spent.
// -------------------------------------------------------------------------------

package quota

import "testing"

// requests is one pool of limit executions a month, which every execution
// charges one of.
func requests(limit int64) Limits {
	return MustLimits(PoolSpec{Name: "requests", Meter: MeterExecutions, Limit: limit, Period: PeriodMonthly})
}

// The zero standing enforces nothing, and either layer alone makes it limited.
func TestStanding_Unlimited(t *testing.T) {
	t.Parallel()

	if s := (Standing{}); !s.Unlimited() || s.Exceeded(Execution{}) != nil || s.FreePercent(Execution{}) != 100 {
		t.Errorf("zero Standing: Unlimited() = %t, want no pools", s.Unlimited())
	}

	if s := (Standing{Share: Layer{Limits: requests(10)}}); s.Unlimited() {
		t.Error("a share alone reads as no pools")
	}
}

// The tighter layer sets the free share: 1 of 10 left in the share beats 95
// of 100 in the total.
func TestStanding_FreePercentIsTheTighterLayer(t *testing.T) {
	t.Parallel()

	s := Standing{
		Total: Layer{Limits: requests(100), Usage: PoolUsage{"requests": 5}},
		Share: Layer{Limits: requests(10), Usage: PoolUsage{"requests": 9}},
	}

	if got := s.FreePercent(Execution{}); got != 10 {
		t.Errorf("FreePercent() = %d, want the share's 10", got)
	}
}

// The provider's own pool is named first, and a spent share names its
// namespace, with what is left and what the task needs.
func TestStanding_Exceeded(t *testing.T) {
	t.Parallel()

	spent := Layer{Limits: requests(10), Usage: PoolUsage{"requests": 10}}
	room := Layer{Limits: requests(10)}

	cases := []struct {
		name     string
		standing Standing
		want     string
	}{
		{"total first", Standing{Namespace: "ci", Total: spent, Share: spent}, `pool "requests" has 0 of 10 executions left and this task needs 1`},
		{"share", Standing{Namespace: "ci", Total: room, Share: spent}, `pool "requests" of namespace "ci" has 0 of 10 executions left and this task needs 1`},
	}

	for _, tc := range cases {
		short := tc.standing.Exceeded(Execution{})
		if short == nil || short.String() != tc.want {
			t.Errorf("%s: Exceeded() = %v, want %q", tc.name, short, tc.want)
		}
	}

	if short := (&Standing{Total: room, Share: room}).Exceeded(Execution{}); short != nil {
		t.Errorf("Exceeded() with room = %v, want nil", short)
	}
}
