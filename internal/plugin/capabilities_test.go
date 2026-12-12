// -------------------------------------------------------------------------------
// Capability Model Tests
//
// Author: Alex Freidah
//
// The sharing tests carry the weight here. A capability snapshot is read by
// admission once per candidate from a single cached value, so a mutation that
// leaks between holders would be found late and be hard to attribute to the
// code that caused it.
// -------------------------------------------------------------------------------

package plugin

import (
	"slices"
	"testing"
	"time"

	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/state"
)

// -------------------------------------------------------------------------
// CLONE
// -------------------------------------------------------------------------

// Assignment leaves both values on one backing array; this fails if Clone
// stops copying the slices.
func TestCapabilities_CloneDoesNotShareSlices(t *testing.T) {
	original := Capabilities{
		Drivers:       []job.DriverName{job.DriverContainer, job.DriverFunction},
		Architectures: []job.Arch{job.ArchAMD64},
	}

	clone := original.Clone()
	clone.Drivers[0] = job.DriverWorker
	clone.Architectures[0] = job.ArchARM64

	if original.Drivers[0] != job.DriverContainer {
		t.Errorf("mutating the clone changed the original driver to %q", original.Drivers[0])
	}

	if original.Architectures[0] != job.ArchAMD64 {
		t.Errorf("mutating the clone changed the original arch to %q", original.Architectures[0])
	}
}

// Appending to a clone must not reach into the original's spare capacity.
func TestCapabilities_CloneAppendIsIsolated(t *testing.T) {
	original := Capabilities{Drivers: make([]job.DriverName, 1, 4)}
	original.Drivers[0] = job.DriverContainer

	clone := original.Clone()
	clone.Drivers = append(clone.Drivers, job.DriverWorker)

	if len(original.Drivers) != 1 {
		t.Errorf("len(original.Drivers) = %d, want 1", len(original.Drivers))
	}
}

// Scalars carry over, and the pointer limits are copied rather than shared.
func TestCapabilities_CloneCopiesScalars(t *testing.T) {
	observed := time.Date(2026, 9, 17, 0, 0, 0, 0, time.UTC)
	original := Capabilities{
		MaxResources:     Limits{CPU: new(2000), Memory: new(4096)},
		MaxDuration:      15 * time.Minute,
		DefaultResources: Resources{CPU: 1000, Memory: 1024},
		Features:         FeatureInternetEgress | FeatureArbitraryImages,
		ObservedAt:       observed,
	}

	clone := original.Clone()

	if clone.MaxDuration != original.MaxDuration || clone.DefaultResources != original.DefaultResources ||
		*clone.MaxResources.CPU != 2000 || *clone.MaxResources.Memory != 4096 {
		t.Error("clone lost a limit")
	}

	// The limits are pointers; a clone must not share them.
	*clone.MaxResources.CPU = 1
	if *original.MaxResources.CPU != 2000 {
		t.Error("changing the clone's CPU limit changed the original's")
	}

	if !clone.ObservedAt.Equal(observed) || clone.Features != original.Features {
		t.Error("clone lost an observation or a feature")
	}
}

// A member's capabilities, labels and record of being disabled are its
// clone's own, so changing one leaves the original as it was.
func TestCapabilities_CloneDoesNotShareMembers(t *testing.T) {
	original := Capabilities{Members: []Member{{
		Name:         "box1",
		Capabilities: Capabilities{Drivers: []job.DriverName{job.DriverContainer}},
		Labels:       map[string]string{"rack": "a"},
		Disabled:     &state.Disabled{By: "alice"},
	}}}

	clone := original.Clone()
	m := &clone.Members[0]
	m.Capabilities.Drivers[0] = job.DriverWorker
	m.Labels["rack"] = "b"
	m.Disabled.By = "bob"

	if got := original.Members[0]; got.Capabilities.Drivers[0] != job.DriverContainer ||
		got.Labels["rack"] != "a" || got.Disabled.By != "alice" {
		t.Errorf("changing the clone's member changed the original's to %+v", got)
	}

	if m.Name != "box1" {
		t.Errorf("clone's member is named %q, want box1", m.Name)
	}
}

// -------------------------------------------------------------------------
// CONSTRUCTOR
// -------------------------------------------------------------------------

// testCloud is a platform taking up to 8 vCPU and 32 GiB for a day, a task
// declaring nothing sized at one vCPU and 2 GiB.
var testCloud = Cloud{
	Max:         Resources{CPU: 8000, Memory: 32768},
	Default:     Resources{CPU: 1000, Memory: 2048},
	MaxDuration: 24 * time.Hour,
	Isolation:   IsolationVM,
}

// A cloud container platform runs any amd64 image with internet and no private
// network, within its limits, sized by its defaults and kept apart as it says,
// observed now.
func TestCloudContainer(t *testing.T) {
	before := time.Now()
	caps := CloudContainer(testCloud)

	if !slices.Equal(caps.Drivers, []job.DriverName{job.DriverContainer}) ||
		!slices.Equal(caps.Architectures, []job.Arch{job.ArchAMD64}) {
		t.Errorf("drivers %v, architectures %v", caps.Drivers, caps.Architectures)
	}

	if *caps.MaxResources.CPU != 8000 || *caps.MaxResources.Memory != 32768 || caps.MaxDuration != 24*time.Hour {
		t.Errorf("limits = %d millicores, %d MiB, %s",
			*caps.MaxResources.CPU, *caps.MaxResources.Memory, caps.MaxDuration)
	}

	if caps.DefaultResources != testCloud.Default {
		t.Errorf("default resources = %+v, want %+v", caps.DefaultResources, testCloud.Default)
	}

	if caps.Features != FeatureInternetEgress|FeatureArbitraryImages || caps.Isolation != IsolationVM ||
		caps.ObservedAt.Before(before) {
		t.Errorf("capabilities = %+v", caps)
	}
}

// Two snapshots share nothing, so a caller changing one cannot change the next.
func TestCloudContainer_SharesNothing(t *testing.T) {
	first := CloudContainer(testCloud)
	second := CloudContainer(testCloud)

	first.Drivers[0] = job.DriverWorker
	*first.MaxResources.CPU = 1

	if second.Drivers[0] != job.DriverContainer || *second.MaxResources.CPU != 8000 {
		t.Error("two snapshots share state")
	}
}

// -------------------------------------------------------------------------
// QUERIES
// -------------------------------------------------------------------------

// Has asks for every feature named at once: a set carries all of them or does
// not, and asking for none is always met.
func TestFeatures_Has(t *testing.T) {
	set := FeatureInternetEgress | FeatureVault

	if !set.Has(FeatureInternetEgress|FeatureVault) || !set.Has(0) {
		t.Errorf("%b does not have what it carries", set)
	}

	if set.Has(FeatureVault | FeaturePrivateNetwork) {
		t.Errorf("%b has a feature it lacks", set)
	}
}

// A task's own size wins, and what it leaves zero takes the provider default.
func TestCapabilities_Sized(t *testing.T) {
	c := Capabilities{DefaultResources: Resources{CPU: 1000, Memory: 2048}}

	if got := c.Sized(Resources{Memory: 512}); got != (Resources{CPU: 1000, Memory: 512}) {
		t.Errorf("Sized = %+v, want 1000 millicores and 512 MiB", got)
	}
}
