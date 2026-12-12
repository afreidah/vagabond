// -------------------------------------------------------------------------------
// Admission Inputs and Results
//
// Author: Alex Freidah
//
// Admission answers one question: which providers can currently run this task,
// and for each that cannot, why not. Its inputs are values gathered beforehand
// and its output is normalized, so the scheduler never sees a provider type and
// admission never reaches a network. Each checker owns a single concern and
// names the reason it filtered.
// -------------------------------------------------------------------------------

package scheduler

import (
	"slices"
	"strconv"
	"strings"

	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/plugin"
	"github.com/afreidah/vagabond/internal/quota"
	"github.com/afreidah/vagabond/internal/state"
)

// -------------------------------------------------------------------------
// INPUTS
// -------------------------------------------------------------------------

// Input is everything admission knows about one provider. Enabled is whether
// the configuration file turns it on. Disabled is set when an operator turned
// it off through the API, and says when and by whom. Healthy is kept apart from
// both, because an operator's decision and a failing health check have
// different fixes. Quota is the provider's pools and the namespace's share of
// them; both must have room.
type Input struct {
	Provider     string
	Capabilities plugin.Capabilities
	Quota        quota.Standing
	Meta         map[string]string // the provider's meta block, matched as provider.meta.*
	Labels       map[string]string // a node's labels, set while that node is judged
	Tier         int               // the operator's preference, lower first
	Enabled      bool
	Disabled     *state.Disabled
	NodeDisabled *state.Disabled // a node turned off through the API, set while that node is judged
	Healthy      bool
}

// Attributes returns everything a constraint or affinity can match on for this
// provider, merging the quota-derived ones into the capability snapshot.
// provider.free_quota_percent depends on the task, since a pool the task does
// not charge cannot constrain it.
func (in *Input) Attributes(e quota.Execution) map[string]string {
	attrs := in.Capabilities.Attributes()
	attrs[plugin.AttrFreeQuotaPercent] = strconv.Itoa(in.Quota.FreePercent(e))
	attrs[plugin.AttrTier] = strconv.Itoa(in.Tier)

	// Meta sits under its own prefix, so it cannot shadow a capability
	for name, value := range in.Meta {
		attrs[plugin.MetaPrefix+name] = value
	}

	for name, value := range in.Labels {
		attrs[plugin.NodeLabelPrefix+name] = value
	}

	return attrs
}

// -------------------------------------------------------------------------
// OUTPUTS
// -------------------------------------------------------------------------

// Candidate is a provider that can run the task, or one node of a provider
// made of nodes. It embeds the input it was admitted from because scoring
// needs the quota snapshot, meta and node labels admission already holds.
// EstimatedCost is the provider's advertised price for one execution, zero for
// every current provider.
type Candidate struct {
	Input
	EstimatedCost job.Cost
	Node          string // empty for a provider not made of nodes
}

// Rejection is a provider that cannot run the task, and why: Reason for a
// machine to branch on, Detail with the numbers for a person. Also holds every
// other reason the provider failed, in checker order, so one plan shows every
// fix rather than one per rerun.
type Rejection struct {
	Provider string
	Reason   Reason
	Detail   string
	Also     []Reason
}

// Transient reports whether the provider may accept the job later unchanged:
// only when every reason it failed may clear, since a provider both disabled
// and outside the job's constraints stays ruled out once it is enabled.
func (r *Rejection) Transient() bool {
	return r.Reason.Transient() && !slices.ContainsFunc(r.Also, func(also Reason) bool {
		return !also.Transient()
	})
}

// Result is the outcome of admitting one task against every configured
// provider. Both slices are ordered by provider name, so plan output is stable
// and can be diffed in CI.
type Result struct {
	Candidates []Candidate
	Rejections []Rejection
}

// Admitted reports whether any provider can run the task.
func (r *Result) Admitted() bool {
	return len(r.Candidates) > 0
}

// Retryable reports whether a job admitted nowhere might be admitted later
// unchanged: true when at least one provider was rejected only for reasons
// that may clear, as spent quota may and a missing driver will not.
func (r *Result) Retryable() bool {
	return !r.Admitted() && slices.ContainsFunc(r.Rejections, func(rejection Rejection) bool {
		return rejection.Transient()
	})
}

// Sort orders candidates and rejections by provider name, so output does not
// depend on the order providers were evaluated in. A provider's nodes keep
// the order it listed them in, which is its placement.
func (r *Result) Sort() {
	slices.SortStableFunc(r.Candidates, func(a, b Candidate) int {
		return strings.Compare(a.Provider, b.Provider)
	})

	slices.SortFunc(r.Rejections, func(a, b Rejection) int {
		return strings.Compare(a.Provider, b.Provider)
	})
}
