// -------------------------------------------------------------------------------
// Rejection Reason Tests
//
// Author: Alex Freidah
//
// These codes are permanent API surface, so the tests pin the vocabulary itself
// rather than only the behaviour around it. A reason quietly removed or
// respelled is a breaking change for anything branching on plan output.
// -------------------------------------------------------------------------------

package scheduler

import (
	"slices"
	"testing"
)

// -------------------------------------------------------------------------
// VOCABULARY
// -------------------------------------------------------------------------

// The checks in run order, each spelled out under the reason it gives. This
// test failing means the published vocabulary or the order a plan reports in
// changed, which should be a deliberate decision rather than a side effect.
func TestChecks_OrderAndVocabulary(t *testing.T) {
	want := []Reason{
		"not-allowlisted", "cost-policy",
		"provider-disabled", "provider-unhealthy",
		"driver-unsupported", "arch-unsupported", "image-unsupported", "network-unsupported", "vault-unsupported",
		"resources-exceeded", "duration-exceeded", "attribute-unknown", "constraint-unmet",
		"quota-exhausted",
	}

	got := make([]Reason, 0, len(checks))
	for _, c := range checks {
		got = append(got, c.reason)
	}

	if !slices.Equal(got, want) {
		t.Errorf("checks give %q, want %q", got, want)
	}
}

// -------------------------------------------------------------------------
// TRANSIENCE
// -------------------------------------------------------------------------

// Exactly the provider conditions are transient, and the table covers every
// reason.
func TestReason_Transient(t *testing.T) {
	transient := map[Reason]bool{
		ReasonQuotaExhausted:   true,
		ReasonProviderDisabled: true,
		ReasonUnhealthy:        true,

		ReasonDriverUnsupported:  false,
		ReasonArchUnsupported:    false,
		ReasonResourcesExceeded:  false,
		ReasonDurationExceeded:   false,
		ReasonNetworkUnsupported: false,
		ReasonImageUnsupported:   false,
		ReasonVaultUnsupported:   false,
		ReasonAttributeUnknown:   false,
		ReasonConstraintUnmet:    false,
		ReasonNotAllowlisted:     false,
		ReasonCostPolicy:         false,
	}

	if len(transient) != len(checks) {
		t.Fatalf("the transience table covers %d reasons, but %d exist", len(transient), len(checks))
	}

	for reason, want := range transient {
		t.Run(string(reason), func(t *testing.T) {
			if got := reason.Transient(); got != want {
				t.Errorf("%q.Transient() = %v, want %v", reason, got, want)
			}
		})
	}
}

// A task mismatch is never transient. Retrying one burns free-tier capacity to
// reach the same refusal.
func TestReason_TaskMismatchesAreNeverTransient(t *testing.T) {
	mismatches := []Reason{
		ReasonDriverUnsupported,
		ReasonArchUnsupported,
		ReasonResourcesExceeded,
		ReasonDurationExceeded,
		ReasonImageUnsupported,
		ReasonVaultUnsupported,
	}

	for _, r := range mismatches {
		if r.Transient() {
			t.Errorf("%q is transient, but no amount of waiting changes it", r)
		}
	}
}
