// -------------------------------------------------------------------------------
// Mismatch Checks
//
// Author: Alex Freidah
//
// The rejections that are permanent for a pairing: only changing the job
// changes the answer. They run cheapest first: set membership, feature bits,
// integer comparisons, then constraint evaluation, the only one that builds a
// map and parses operands.
// -------------------------------------------------------------------------------

package scheduler

import (
	"fmt"
	"slices"
	"strings"

	"github.com/afreidah/vagabond/internal/hclx"
	"github.com/afreidah/vagabond/internal/plugin"
)

// -------------------------------------------------------------------------
// EXECUTION CONTRACT
// -------------------------------------------------------------------------

// checkDriver rejects a provider that does not run the task's execution
// family.
func checkDriver(req *Request, in *Input) string {
	driver := req.Task.Driver
	if slices.Contains(in.Capabilities.Drivers, driver) {
		return ""
	}

	return fmt.Sprintf("The task uses the %s driver and this provider offers %s.",
		driver, orNone(in.Capabilities.Drivers))
}

// checkArch rejects a provider that cannot run the architecture the task
// named. A task that named none is admitted everywhere.
func checkArch(req *Request, in *Input) string {
	arch, required := req.Architecture()
	if !required || slices.Contains(in.Capabilities.Architectures, arch) {
		return ""
	}

	return fmt.Sprintf("The task requires %s and this provider offers %s.",
		arch, orNone(in.Capabilities.Architectures))
}

// -------------------------------------------------------------------------
// FEATURES
// -------------------------------------------------------------------------

// features is each feature a task can need and a provider lack, in the order
// a rejection looks for the first one missing: when the task needs it, and how
// its absence reads.
var features = []struct {
	feature plugin.Features
	needed  func(req *Request) bool
	detail  func(req *Request) string
}{
	{
		plugin.FeatureArbitraryImages,
		func(req *Request) bool { return req.Image != "" },
		func(req *Request) string {
			return fmt.Sprintf("The task runs %s and this provider runs only its own images.", req.Image)
		},
	},
	{
		plugin.FeatureInternetEgress,
		func(req *Request) bool { return req.Task.Network.NeedsInternet() },
		func(*Request) string { return "The task requires internet egress and this provider offers none." },
	},
	{
		plugin.FeaturePrivateNetwork,
		func(req *Request) bool { return req.Task.Network.NeedsPrivate() },
		func(*Request) string { return "The task requires private networking and this provider offers none." },
	},
	{
		plugin.FeatureVault,
		func(req *Request) bool { return req.Task.Vault != nil },
		func(*Request) string {
			return "The task reads secrets from Vault, and this provider is not set to take them."
		},
	},
	{
		plugin.FeatureFiles,
		func(req *Request) bool { return req.Task.WritesFiles() },
		func(*Request) string {
			return "The task's templates or identities write files, and this provider places none."
		},
	},
	{
		plugin.FeatureServices,
		func(req *Request) bool { return req.Task.Service != nil },
		func(*Request) string { return "The task is a service, and this provider hosts none." },
	},
}

// lacks returns a check rejecting a provider without a feature in mask that
// the task needs, naming the first missing. One reason can cover several
// features, as network-unsupported covers both networks.
func lacks(mask plugin.Features) func(req *Request, in *Input) string {
	return func(req *Request, in *Input) string {
		for _, f := range features {
			if mask.Has(f.feature) && f.needed(req) && !in.Capabilities.Features.Has(f.feature) {
				return f.detail(req)
			}
		}

		return ""
	}
}

// -------------------------------------------------------------------------
// LIMITS
// -------------------------------------------------------------------------

// checkResources rejects a provider whose ceiling is below the size the task
// would run at there: what it declared, or the provider's default for what it
// did not. A nil limit admits any size; zero admits nothing.
func checkResources(req *Request, in *Input) string {
	declared := plugin.Declared(req.Task)
	sized := in.Capabilities.Sized(declared)
	limits := in.Capabilities.MaxResources

	if limit := limits.CPU; limit != nil && sized.CPU > *limit {
		return fmt.Sprintf("The task %s %d millicores and this provider allows %d.",
			asks(declared.CPU), sized.CPU, *limit)
	}

	if limit := limits.Memory; limit != nil && sized.Memory > *limit {
		return fmt.Sprintf("The task %s %d MiB and this provider allows %d.",
			asks(declared.Memory), sized.Memory, *limit)
	}

	return ""
}

// asks words where a size came from: what the task declared, or the
// provider's default for a task that declared none.
func asks(declared int) string {
	if declared == 0 {
		return "declares none and is sized at"
	}

	return "asks for"
}

// checkDuration rejects a provider whose limit is below the task's declared
// timeout, so a provider never kills a task early. An unparseable timeout
// reads as none, since jobspec validation reports it, naming the task.
func checkDuration(req *Request, in *Input) string {
	limit, timeout := in.Capabilities.MaxDuration, req.Execution.Duration
	if limit == 0 || timeout <= limit {
		return ""
	}

	return fmt.Sprintf("The task's %s timeout exceeds the %s this provider allows.", timeout, limit)
}

// -------------------------------------------------------------------------
// ATTRIBUTES
// -------------------------------------------------------------------------

// checkAttributes rejects when a constraint or affinity names an unpublished
// attribute. Every provider gets the same verdict, so a typo reads as a job
// file to fix rather than as an unmet constraint.
func checkAttributes(req *Request, _ *Input) string {
	unknown := UnknownAttribute(req.Constraints(), req.Affinities())
	if unknown == "" {
		return ""
	}

	return fmt.Sprintf("Nothing publishes %q. Provider attributes are %s, and an operator's own "+
		"meta lives under %s.", unknown, strings.Join(plugin.KnownAttributes(), ", "), plugin.MetaPrefix)
}

// checkConstraints rejects a provider that does not satisfy every
// constraint, naming the first it fails.
func checkConstraints(req *Request, in *Input) string {
	constraints := req.Constraints()
	if len(constraints) == 0 {
		return ""
	}

	attrs := in.Attributes(req.Execution)

	unmet := UnmatchedConstraint(attrs, constraints)
	if unmet == nil {
		return ""
	}

	return fmt.Sprintf("The job requires %s %s %q and this provider publishes %s.",
		unmet.Attribute, unmet.Operator, unmet.Value, publishedValue(attrs, unmet.Attribute))
}

// -------------------------------------------------------------------------
// RENDERING
// -------------------------------------------------------------------------

// orNone renders a list of offerings, naming the empty case rather than
// printing a blank where a reader expects a value.
func orNone[T ~string](values []T) string {
	if len(values) == 0 {
		return "none"
	}

	return hclx.Join(values)
}

// publishedValue renders what a provider says about an attribute, naming the
// absent case so that "unset" and "empty" do not read alike.
func publishedValue(attrs map[string]string, name string) string {
	value, ok := attrs[name]
	if !ok {
		return "nothing for it"
	}

	return fmt.Sprintf("%q", value)
}
