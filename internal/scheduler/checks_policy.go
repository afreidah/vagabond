// -------------------------------------------------------------------------------
// Policy Checks
//
// Author: Alex Freidah
//
// The rejections a job asked for. These run first, ahead of every capability
// comparison, because a provider the author excluded is excluded whether or not
// it could have run the work. They are also the cheapest checks in the set.
// -------------------------------------------------------------------------------

package scheduler

import (
	"fmt"
	"slices"
	"strings"
)

// -------------------------------------------------------------------------
// ALLOWLIST
// -------------------------------------------------------------------------

// checkAllowlist rejects a provider absent from a non-empty routing list. An
// empty list admits everything.
func checkAllowlist(req *Request, in *Input) string {
	allowed := req.Providers()
	if len(allowed) == 0 || slices.Contains(allowed, in.Provider) {
		return ""
	}

	return fmt.Sprintf("The job routes only to %s.", strings.Join(allowed, ", "))
}

// -------------------------------------------------------------------------
// COST
// -------------------------------------------------------------------------

// checkCost rejects a provider whose price exceeds the job's ceiling, which is
// zero unless the job raised it. Every provider publishes zero today, so this
// catches the first that does not before it bills.
func checkCost(req *Request, in *Input) string {
	cost, ceiling := in.Capabilities.EstimatedCost, req.MaxCost()
	if cost <= ceiling {
		return ""
	}

	return fmt.Sprintf("This provider charges %d per execution and the job allows %d.", cost, ceiling)
}
