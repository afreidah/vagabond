// -------------------------------------------------------------------------------
// Condition Checks
//
// Author: Alex Freidah
//
// The rejections that may not hold tomorrow: a provider filtered here could run
// this job once it is turned back on, in its configuration or through the API,
// answers a refresh, or has its quota reset, which Reason.Transient reports.
// Enabled and healthy run before every capability comparison, since an
// unrefreshed provider has an empty snapshot; quota runs last.
// -------------------------------------------------------------------------------

package scheduler

import (
	"cmp"
	"fmt"
	"time"
)

// -------------------------------------------------------------------------
// OPERATOR STATE
// -------------------------------------------------------------------------

// checkEnabled rejects a provider turned off in the configuration file, or by
// an operator through the API, saying which.
func checkEnabled(_ *Request, in *Input) string {
	switch {
	case !in.Enabled:
		return "An operator disabled this provider in configuration."
	case in.Disabled == nil:
		return ""
	}

	return fmt.Sprintf("%s disabled this provider at %s.",
		cmp.Or(in.Disabled.By, "An operator"), in.Disabled.At.UTC().Format(time.RFC3339))
}

// checkHealthy rejects a provider that failed its last refresh. Separate from
// enabled because an outage and an operator's decision have different fixes.
func checkHealthy(_ *Request, in *Input) string {
	if in.Healthy {
		return ""
	}

	return "This provider did not answer its last capability refresh."
}

// -------------------------------------------------------------------------
// FREE-TIER STANDING
// -------------------------------------------------------------------------

// checkQuota rejects a provider with no room for this task unless the job
// budgeted for paid capacity, since a spent budget means the work costs money
// from here on rather than that the provider cannot run it.
func checkQuota(req *Request, in *Input) string {
	if req.WillPay() {
		return ""
	}

	if short := in.Quota.Exceeded(req.Execution); short != nil {
		return fmt.Sprintf("The %s, and the job will not pay for capacity beyond it.", short)
	}

	return ""
}
