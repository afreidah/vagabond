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
	"testing"
)

// -------------------------------------------------------------------------
// VOCABULARY
// -------------------------------------------------------------------------

// The checks in run order, each spelled out under the reason it gives, and
// whether that reason is transient: exactly the provider conditions, since
// waiting changes no mismatch or policy. This test failing means the published
// vocabulary, the order a plan reports in, or what a caller retries changed,
// which should be a deliberate decision rather than a side effect.
func TestChecks_OrderVocabularyAndTransience(t *testing.T) {
	want := []struct {
		reason    Reason
		transient bool
	}{
		{"not-allowlisted", false}, {"cost-policy", false},
		{"provider-disabled", true}, {"node-disabled", true}, {"provider-unhealthy", true},
		{"driver-unsupported", false}, {"arch-unsupported", false}, {"image-unsupported", false},
		{"network-unsupported", false}, {"vault-unsupported", false}, {"files-unsupported", false},
		{"service-unsupported", false},
		{"resources-exceeded", false}, {"duration-exceeded", false},
		{"attribute-unknown", false}, {"constraint-unmet", false},
		{"quota-exhausted", true},
	}

	if len(checks) != len(want) {
		t.Fatalf("checks give %d reasons, want %d", len(checks), len(want))
	}

	for i, c := range checks {
		if c.reason != want[i].reason || c.reason.Transient() != want[i].transient {
			t.Errorf("check %d gives %q, transient %v; want %q, transient %v",
				i, c.reason, c.reason.Transient(), want[i].reason, want[i].transient)
		}
	}
}
