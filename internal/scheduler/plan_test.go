// -------------------------------------------------------------------------------
// Task Plan Tests
//
// Author: Alex Freidah
//
// Where a service is deployed: every admitted provider once, best first, then
// those rejected only for reasons that may clear.
// -------------------------------------------------------------------------------

package scheduler

import (
	"slices"
	"testing"
)

// ranked is a candidate of provider, on node when it is a pool's.
func ranked(provider, node string) ScoredCandidate {
	return ScoredCandidate{Candidate: Candidate{Input: Input{Provider: provider}, Node: node}}
}

// A pool whose nodes rank apart is deployed to once, and of the rejected only
// those whose every reason may clear are deployed to.
func TestDeployable_AdmittedOnceThenTransient(t *testing.T) {
	plan := Plan{
		Ranking: Ranking{ranked("homelab", "box1"), ranked("cloud", ""), ranked("homelab", "box2")},
		Rejections: []Rejection{
			{Provider: "spent", Reason: ReasonQuotaExhausted},
			{Provider: "functions", Reason: ReasonServiceUnsupported},
			{Provider: "off", Reason: ReasonProviderDisabled, Also: []Reason{ReasonArchUnsupported}},
		},
	}

	if got, want := plan.Deployable(), []string{"homelab", "cloud", "spent"}; !slices.Equal(got, want) {
		t.Errorf("Deployable() = %v, want %v", got, want)
	}
}
