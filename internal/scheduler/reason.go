// -------------------------------------------------------------------------------
// Rejection Reasons
//
// Author: Alex Freidah
//
// These strings are permanent surface: they appear in job plan output, in API
// responses, and in whatever a CI system branches on, so they are designed
// rather than grown. Each code names one distinct cause, so the plan table
// tells an author what to fix.
// -------------------------------------------------------------------------------

package scheduler

import "slices"

// -------------------------------------------------------------------------
// REASONS
// -------------------------------------------------------------------------

// Reason is why a provider cannot run a task.
type Reason string

// The reasons admission can give, in three groups: task mismatches are
// permanent for the pairing, policy rejections are the job declining the
// provider, and provider conditions may clear without the job changing.
const (
	ReasonDriverUnsupported  Reason = "driver-unsupported"
	ReasonArchUnsupported    Reason = "arch-unsupported"
	ReasonResourcesExceeded  Reason = "resources-exceeded"
	ReasonDurationExceeded   Reason = "duration-exceeded"
	ReasonNetworkUnsupported Reason = "network-unsupported"
	ReasonImageUnsupported   Reason = "image-unsupported"
	ReasonVaultUnsupported   Reason = "vault-unsupported"
	ReasonFilesUnsupported   Reason = "files-unsupported"
	ReasonServiceUnsupported Reason = "service-unsupported"
	ReasonAttributeUnknown   Reason = "attribute-unknown"
	ReasonConstraintUnmet    Reason = "constraint-unmet"

	ReasonNotAllowlisted Reason = "not-allowlisted"
	ReasonCostPolicy     Reason = "cost-policy"

	ReasonQuotaExhausted   Reason = "quota-exhausted"
	ReasonProviderDisabled Reason = "provider-disabled"
	ReasonNodeDisabled     Reason = "node-disabled"
	ReasonUnhealthy        Reason = "provider-unhealthy"
)

// transientReasons are the rejections a provider can recover from without the
// job changing, which tells a caller to retry later rather than fail.
var transientReasons = []Reason{
	ReasonQuotaExhausted,
	ReasonProviderDisabled,
	ReasonNodeDisabled,
	ReasonUnhealthy,
}

// -------------------------------------------------------------------------
// TRANSIENCE
// -------------------------------------------------------------------------

// Transient reports whether the provider may accept this same job later without
// anything about the job changing.
func (r Reason) Transient() bool {
	return slices.Contains(transientReasons, r)
}
