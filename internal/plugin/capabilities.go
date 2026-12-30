// -------------------------------------------------------------------------------
// Capabilities - what a provider advertises about itself
//
// Author: Alex Freidah
//
// Admission decides whether a provider could run a task without calling that
// provider, so everything admission needs is expressed here as data: values
// observed earlier and cached, never handles that reach the network when read.
// A field earns its place only if admission branches on it or a plan reports
// it.
// -------------------------------------------------------------------------------

package plugin

import (
	"maps"
	"slices"
	"time"

	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/state"
)

// -------------------------------------------------------------------------
// CONSTANTS
// -------------------------------------------------------------------------

// How a provider keeps one workload from the others on the same machine: in a
// container on a shared kernel, or in a virtual machine of its own.
const (
	IsolationContainer = "container"
	IsolationVM        = "vm"
)

// -------------------------------------------------------------------------
// TYPES
// -------------------------------------------------------------------------

// Resources is a task size in the units of job.Resources: CPU in millicores,
// memory in MiB.
type Resources struct {
	CPU    int // millicores; 1000 is one vCPU
	Memory int // MiB
}

// Or is r with fallback in place of anything r leaves zero.
func (r Resources) Or(fallback Resources) Resources {
	if r.CPU == 0 {
		r.CPU = fallback.CPU
	}

	if r.Memory == 0 {
		r.Memory = fallback.Memory
	}

	return r
}

// Cloud is what tells one managed container platform from another: the
// largest task it runs and the size of one declaring none, its longest run,
// and how it keeps workloads apart.
type Cloud struct {
	Max         Resources
	Default     Resources
	MaxDuration time.Duration
	Isolation   string
}

// Features is a set of things a provider offers that a task may need, a bit
// each. The set is never stored or sent, so bits may be renumbered.
type Features uint64

// The features. InternetEgress reaches the internet; PrivateNetwork reaches the
// provider's private networks; ArbitraryImages runs any container image, not
// only its own; Files places the files a task's templates write; Services
// hosts a service job's task; Caches restores a task's cache before it runs
// and saves it after it exits zero, which no task needs, so it narrows no
// placement.
const (
	FeatureInternetEgress Features = 1 << iota
	FeaturePrivateNetwork
	FeatureArbitraryImages
	FeatureFiles
	FeatureServices
	FeatureCaches
)

// Limits is the largest task a provider accepts. A nil field advertises no
// limit; zero is a real limit that admits nothing, as a full pool node says.
type Limits struct {
	CPU    *int // millicores
	Memory *int // MiB
}

// Capabilities is what a provider advertises so that admission can decide
// without contacting it.
//
// ObservedAt is when the snapshot was taken; admission does not read it, and a
// plan reports it with each candidate. The zero value advertises nothing,
// because admission rejects what it cannot confirm. EstimatedCost is zero for
// every current provider and exists so that max_cost_usd = 0 is checked
// against a published number. Billing matters only with FeatureServices.
//
// Methods take a pointer receiver: a value copy still shares the slices'
// backing arrays, so it buys no immutability. Clone takes a real copy.
type Capabilities struct {
	Drivers       []job.DriverName
	Architectures []job.Arch

	MaxResources Limits
	MaxDuration  time.Duration // zero means the provider advertised no limit

	DefaultResources Resources // the size of a task declaring none; zero if unset

	Features Features // FeatureServices is cleared by the registry for a provider without the contract

	Isolation string // how a workload is kept from others: an Isolation value, empty if unknown

	EstimatedCost job.Cost // one execution, once free-tier no longer covers it
	Billing       Billing  // how a service's instance time is billed

	ObservedAt time.Time

	Members []Member // a provider's nodes, each judged and placed on its own; empty otherwise
}

// Member is one node of a provider made of nodes: its name, what it alone can
// do, and the labels its agent was started with. Disabled is set when an
// operator turned the node off through the API, by the registry, never by a
// plugin.
type Member struct {
	Name         string
	Capabilities Capabilities
	Labels       map[string]string
	Disabled     *state.Disabled
}

// Clone returns a copy that shares nothing with the original. Assignment shares
// the slices' backing arrays, and one cached snapshot serves every candidate.
func (c *Capabilities) Clone() Capabilities {
	out := *c
	out.Drivers = slices.Clone(c.Drivers)
	out.Architectures = slices.Clone(c.Architectures)

	// The limits are pointers, so each gets its own copy.
	if c.MaxResources.CPU != nil {
		out.MaxResources.CPU = new(*c.MaxResources.CPU)
	}

	if c.MaxResources.Memory != nil {
		out.MaxResources.Memory = new(*c.MaxResources.Memory)
	}

	// Members hold slices, a map and a pointer of their own, so each is cloned in turn.
	if c.Members != nil {
		out.Members = make([]Member, len(c.Members))
		for i := range c.Members {
			m := c.Members[i]
			m.Capabilities = m.Capabilities.Clone()
			m.Labels = maps.Clone(m.Labels)

			if m.Disabled != nil {
				m.Disabled = new(*m.Disabled)
			}

			out.Members[i] = m
		}
	}

	return out
}

// -------------------------------------------------------------------------
// CONSTRUCTOR
// -------------------------------------------------------------------------

// CloudContainer is the capability set of a managed platform that runs any
// amd64 container image with internet egress and no private network, as cloud
// describes it. Each call builds its own slices and limits.
func CloudContainer(cloud Cloud) Capabilities {
	return Capabilities{
		Drivers:       []job.DriverName{job.DriverContainer},
		Architectures: []job.Arch{job.ArchAMD64},

		MaxResources:     Limits{CPU: new(cloud.Max.CPU), Memory: new(cloud.Max.Memory)},
		MaxDuration:      cloud.MaxDuration,
		DefaultResources: cloud.Default,

		Features:  FeatureInternetEgress | FeatureArbitraryImages,
		Isolation: cloud.Isolation,

		ObservedAt: time.Now(),
	}
}

// -------------------------------------------------------------------------
// QUERIES
// -------------------------------------------------------------------------

// Has reports whether the set carries every feature in want, so one call asks
// about several at once.
func (f Features) Has(want Features) bool {
	return f&want == want
}

// Sized returns r with the provider's defaults in place of anything r leaves
// zero: the size a task actually runs at here.
func (c *Capabilities) Sized(r Resources) Resources {
	return r.Or(c.DefaultResources)
}
