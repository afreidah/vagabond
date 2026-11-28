// -------------------------------------------------------------------------------
// Architecture - the CPU architectures Vagabond schedules against
//
// Author: Alex Freidah
//
// A closed vocabulary following the same shape as DriverName. Validation is
// exact and rejects case variants, so one spelling reaches job files and
// persisted rows rather than two.
// -------------------------------------------------------------------------------

package job

import "slices"

// Arch is a CPU architecture a task requires or a provider offers.
type Arch string

// The architectures Vagabond schedules against. The set is closed, so widening
// it is a change to the workload model rather than to provider configuration.
const (
	ArchAMD64 Arch = "amd64"
	ArchARM64 Arch = "arm64"
)

var archNames = []Arch{ArchAMD64, ArchARM64}

// Arches returns the valid architectures in declaration order, as a copy.
func Arches() []Arch {
	return slices.Clone(archNames)
}

// Valid reports whether a is an architecture Vagabond schedules against.
func (a Arch) Valid() bool {
	return slices.Contains(archNames, a)
}

// String returns the architecture as written in a job file.
func (a Arch) String() string {
	return string(a)
}
