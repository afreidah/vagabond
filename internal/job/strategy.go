// -------------------------------------------------------------------------------
// Routing Strategy - how the scheduler orders admitted candidates
//
// Author: Alex Freidah
//
// A closed vocabulary, so a job naming a strategy that does not exist fails
// while it is being read rather than silently falling back to a different
// ordering than its author asked for.
// -------------------------------------------------------------------------------

package job

import "slices"

// Strategy is how the scheduler orders admitted candidates.
type Strategy string

// The routing strategies Vagabond implements. StrategyFreeFirst prefers
// candidates with free-tier capacity remaining.
const (
	StrategyFreeFirst Strategy = "free-first"
)

var strategyNames = []Strategy{StrategyFreeFirst}

// Strategies returns the valid strategies in declaration order, as a copy.
func Strategies() []Strategy {
	return slices.Clone(strategyNames)
}

// Valid reports whether s is a strategy Vagabond implements.
func (s Strategy) Valid() bool {
	return slices.Contains(strategyNames, s)
}

// String returns the strategy as written in a job file.
func (s Strategy) String() string {
	return string(s)
}
