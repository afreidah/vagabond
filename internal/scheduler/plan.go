// -------------------------------------------------------------------------------
// Task Plans
//
// Author: Alex Freidah
//
// Admission and ranking for one task, together: what job plan prints and the
// API returns. Kept here so both render the same decision.
// -------------------------------------------------------------------------------

package scheduler

import (
	"slices"

	"github.com/afreidah/vagabond/internal/job"
)

// Plan is where one task would run and why not elsewhere. Tiers is the mode
// the ranking was ordered under.
type Plan struct {
	Ranking    Ranking
	Rejections []Rejection
	Retryable  bool
	Tiers      job.TierMode
}

// PlanTask admits req against inputs and ranks what was admitted.
func PlanTask(req *Request, inputs []Input) Plan {
	result := Admit(req, inputs)

	return Plan{
		Ranking:    Rank(req, result.Candidates),
		Rejections: result.Rejections,
		Retryable:  result.Retryable(),
		Tiers:      req.Tiers(),
	}
}

// Deployable is every provider a service is deployed to, each once: those
// admitted, best first, then those rejected only for reasons that may clear,
// as spent quota, so they take requests once the reasons clear.
func (p *Plan) Deployable() []string {
	var providers []string

	// A pool's nodes rank one by one, so a pool can appear more than once
	for _, name := range p.Ranking.Providers() {
		if !slices.Contains(providers, name) {
			providers = append(providers, name)
		}
	}

	for i := range p.Rejections {
		if p.Rejections[i].Transient() {
			providers = append(providers, p.Rejections[i].Provider)
		}
	}

	return providers
}
