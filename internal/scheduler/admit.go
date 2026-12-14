// -------------------------------------------------------------------------------
// Admission
//
// Author: Alex Freidah
//
// Runs every check against every provider and assembles the verdict. The
// check order is the load-bearing decision: the plan table gives each
// provider one line, so whichever check rejects first is the answer a person
// reads. Nothing here calls a provider; everything arrives as a value.
// -------------------------------------------------------------------------------

package scheduler

import (
	"fmt"

	"github.com/afreidah/vagabond/internal/plugin"
)

// -------------------------------------------------------------------------
// ORDER
// -------------------------------------------------------------------------

// checks are the admission rules in run order, each under the one reason it
// gives. A check is a pure function returning why the provider cannot run the
// request, or nothing to admit it. The order decides the rejection a plan
// shows: policy first; availability before mismatches, since a disabled or
// unhealthy provider's stale snapshot would otherwise fail on missing drivers;
// mismatches cheapest first; capacity last, so a provider that can never run
// the driver says so rather than report its quota.
var checks = []struct {
	reason Reason
	check  func(req *Request, in *Input) string
}{
	{ReasonNotAllowlisted, checkAllowlist},
	{ReasonCostPolicy, checkCost},

	{ReasonProviderDisabled, checkEnabled},
	{ReasonNodeDisabled, checkNodeEnabled},
	{ReasonUnhealthy, checkHealthy},

	{ReasonDriverUnsupported, checkDriver},
	{ReasonArchUnsupported, checkArch},
	{ReasonImageUnsupported, lacks(plugin.FeatureArbitraryImages)},
	{ReasonNetworkUnsupported, lacks(plugin.FeatureInternetEgress | plugin.FeaturePrivateNetwork)},
	{ReasonVaultUnsupported, lacks(plugin.FeatureVault)},
	{ReasonFilesUnsupported, lacks(plugin.FeatureFiles)},
	{ReasonServiceUnsupported, lacks(plugin.FeatureServices)},
	{ReasonResourcesExceeded, checkResources},
	{ReasonDurationExceeded, checkDuration},
	{ReasonAttributeUnknown, checkAttributes},
	{ReasonConstraintUnmet, checkConstraints},

	{ReasonQuotaExhausted, checkQuota},
}

// -------------------------------------------------------------------------
// ADMISSION
// -------------------------------------------------------------------------

// Admit decides which providers can run the request. Every check runs against
// every provider rather than stopping at the first rejection, so a plan shows
// every fix at once; the result is ordered by provider name.
func Admit(req *Request, inputs []Input) Result {
	var result Result

	for i := range inputs {
		candidates, rejection := admitProvider(req, &inputs[i])
		if rejection != nil {
			result.Rejections = append(result.Rejections, *rejection)

			continue
		}

		result.Candidates = append(result.Candidates, candidates...)
	}

	result.Sort()

	return result
}

// admitProvider admits one provider, or each node of a provider made of
// nodes, since its properties are spread across them. With no node passing,
// the rejection is from the node that failed the fewest checks.
func admitProvider(req *Request, in *Input) ([]Candidate, *Rejection) {
	if len(in.Capabilities.Members) == 0 {
		if rejection := admitOne(req, in); rejection != nil {
			return nil, rejection
		}

		return []Candidate{candidateOf(in, "")}, nil
	}

	var (
		passed  []Candidate
		closest *Rejection
	)

	for i := range in.Capabilities.Members {
		member := &in.Capabilities.Members[i]

		// The node's snapshot, labels and operator state, with the provider's quota, meta and health
		as := *in
		as.Capabilities = member.Capabilities
		as.Labels = member.Labels
		as.NodeDisabled = member.Disabled

		rejection := admitOne(req, &as)
		if rejection == nil {
			passed = append(passed, candidateOf(&as, member.Name))

			continue
		}

		if closest == nil || len(rejection.Also) < len(closest.Also) {
			rejection.Detail = fmt.Sprintf("closest node %s: %s", member.Name, rejection.Detail)
			closest = rejection
		}
	}

	if len(passed) > 0 {
		return passed, nil
	}

	return nil, closest
}

// candidateOf is in admitted as it stood, on node when it is one. The
// registry hands each call its own snapshot, so nothing is copied here.
func candidateOf(in *Input, node string) Candidate {
	return Candidate{Input: *in, EstimatedCost: in.Capabilities.EstimatedCost, Node: node}
}

// admitOne runs every check against one provider, or returns nil if it can
// run the request. Only the first rejection keeps its detail, since it is the
// one a person reads; later ones add only their reason to Also.
func admitOne(req *Request, in *Input) *Rejection {
	var first *Rejection

	for _, c := range checks {
		detail := c.check(req, in)
		if detail == "" {
			continue
		}

		if first == nil {
			first = &Rejection{Provider: in.Provider, Reason: c.reason, Detail: detail}

			continue
		}

		first.Also = append(first.Also, c.reason)
	}

	return first
}
