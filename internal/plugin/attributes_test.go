// -------------------------------------------------------------------------------
// Attribute Projection Tests
//
// Author: Alex Freidah
//
// The projection is derived rather than stored, so the tests that matter are
// the ones pinning what a job file can rely on seeing: which names appear, and
// what an unadvertised limit looks like.
// -------------------------------------------------------------------------------

package plugin

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/afreidah/vagabond/internal/job"
)

// -------------------------------------------------------------------------
// PROJECTION
// -------------------------------------------------------------------------

// Every typed field the function fixture advertises appears under its name.
func TestCapabilities_Attributes(t *testing.T) {
	c := FixtureFunction(time.Now())
	attrs := c.Attributes()

	want := map[string]string{
		AttrDrivers:         "function",
		AttrArchitecture:    "amd64,arm64",
		AttrMaxDuration:     "15m0s",
		AttrMaxCPU:          "6000",
		AttrMaxMemory:       "10240",
		AttrInternetEgress:  "true",
		AttrArbitraryImages: "false",
		AttrPrivateNetwork:  "false",
		AttrVault:           "false",
	}

	for name, wantValue := range want {
		if got := attrs[name]; got != wantValue {
			t.Errorf("attrs[%q] = %q, want %q", name, got, wantValue)
		}
	}
}

// An unadvertised limit is absent, not "0". A constraint comparing against a
// zero here would read "no limit" as "a limit of nothing".
func TestCapabilities_AttributesOmitUnadvertisedLimits(t *testing.T) {
	c := FixtureContainer(time.Now())
	attrs := c.Attributes()

	if _, ok := attrs[AttrMaxDuration]; ok {
		t.Errorf("%s present for a provider advertising no duration limit", AttrMaxDuration)
	}

	if _, ok := attrs[AttrMaxCPU]; !ok {
		t.Errorf("%s missing for a provider that does advertise one", AttrMaxCPU)
	}
}

// The worker fixture offers no architecture at all, which must read as the
// attribute being absent rather than as an empty string that could match.
func TestCapabilities_AttributesOmitEmptySets(t *testing.T) {
	c := FixtureWorker(time.Now())
	attrs := c.Attributes()

	if got, ok := attrs[AttrArchitecture]; ok {
		t.Errorf("%s = %q for a provider offering none, want absent", AttrArchitecture, got)
	}
}

// Every feature is always present, because "this provider does not do that" is
// a claim a constraint needs to be able to match on, and each reads true alone.
func TestCapabilities_AttributesAlwaysIncludeFeatures(t *testing.T) {
	var none Capabilities

	for _, f := range featureAttributes {
		if got, ok := none.Attributes()[f.attribute]; !ok || got != "false" {
			t.Errorf("attrs[%q] = %q (present=%v), want \"false\"", f.attribute, got, ok)
		}

		only := Capabilities{Features: f.feature}
		for _, other := range featureAttributes {
			if got, want := only.Attributes()[other.attribute], strconv.FormatBool(other == f); got != want {
				t.Errorf("with only %s: attrs[%q] = %q, want %q", f.attribute, other.attribute, got, want)
			}
		}
	}
}

// Each call builds a fresh map, so mutating one cannot change the next.
func TestCapabilities_AttributesAreDerived(t *testing.T) {
	c := Capabilities{Drivers: []job.DriverName{job.DriverContainer}}

	first := c.Attributes()
	first[AttrDrivers] = "mutated"

	if c.Attributes()[AttrDrivers] != "container" {
		t.Error("mutating a returned map changed what the next call produces")
	}
}

// -------------------------------------------------------------------------
// ATTRIBUTE QUERIES
// -------------------------------------------------------------------------

// Isolation is published as the provider gives it, and left out when it gives
// none, so a constraint on it matches nothing that did not say.
func TestAttributes_PublishIsolationOnlyWhenKnown(t *testing.T) {
	vm := Capabilities{Isolation: IsolationVM}
	if got := vm.Attributes()[AttrIsolation]; got != IsolationVM {
		t.Errorf("%s = %q, want %q", AttrIsolation, got, IsolationVM)
	}

	var unknown Capabilities
	if got, ok := unknown.Attributes()[AttrIsolation]; ok {
		t.Errorf("%s = %q with no isolation given, want it left out", AttrIsolation, got)
	}
}

// Every set-valued attribute must actually render a set, or membership matching
// would be defined over something that is not one.
func TestSetValuedAttributesRenderCommaSeparated(t *testing.T) {
	c := FixtureFunction(time.Now())
	attrs := c.Attributes()

	value, ok := attrs[AttrArchitecture]
	if !ok {
		t.Fatalf("%s missing from the projection", AttrArchitecture)
	}

	if !strings.Contains(value, ",") {
		t.Errorf("%s = %q, want a comma-separated set", AttrArchitecture, value)
	}
}

// Reserved claims names under Prefix and nothing that merely resembles it.
func TestReserved(t *testing.T) {
	tests := []struct {
		name string
		want bool
	}{
		{name: AttrArchitecture, want: true},
		{name: "provider.anything", want: true},
		{name: "node.class", want: false},
		{name: "", want: false},
		{name: "providers.architecture", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Reserved(tt.name); got != tt.want {
				t.Errorf("Reserved(%q) = %v, want %v", tt.name, got, tt.want)
			}
		})
	}
}

// -------------------------------------------------------------------------
// FIXTURES
// -------------------------------------------------------------------------

// The fixtures encode the distinctions the admission tests depend on. If these
// drift, those tests stop testing what they claim to.
func TestFixtures_EncodeTheFamilyDistinctions(t *testing.T) {
	now := time.Now()

	if !FixtureContainer(now).Features.Has(FeatureArbitraryImages) {
		t.Error("the container fixture must run arbitrary images")
	}

	if FixtureFunction(now).Features.Has(FeatureArbitraryImages) {
		t.Error("the function fixture must not claim arbitrary images")
	}

	if FixtureFunction(now).MaxDuration != 15*time.Minute {
		t.Error("the function fixture must carry Lambda's 15 minute limit")
	}

	if FixtureContainer(now).MaxDuration != 0 {
		t.Error("the container fixture must advertise no duration limit")
	}

	if len(FixtureWorker(now).Architectures) != 0 {
		t.Error("the worker fixture must offer no architecture")
	}
}

// -------------------------------------------------------------------------
// THE ATTRIBUTE VOCABULARY
// -------------------------------------------------------------------------

// Every attribute the projection can emit has to be in the known set, or a
// constraint naming one would be reported as a typo.
func TestKnownAttributes_CoversTheProjection(t *testing.T) {
	c := FixtureFunction(time.Now())

	known := make(map[string]bool, len(KnownAttributes()))
	for _, name := range KnownAttributes() {
		known[name] = true
	}

	for name := range c.Attributes() {
		if !known[name] {
			t.Errorf("the projection emits %q, which is not in the known set", name)
		}
	}
}

// The quota attribute is emitted by admission rather than by a capability
// snapshot, so nothing else would catch it going missing.
func TestKnownAttributes_IncludesTheQuotaAttribute(t *testing.T) {
	if !Matchable(AttrFreeQuotaPercent) {
		t.Errorf("%q is not matchable", AttrFreeQuotaPercent)
	}
}

// A caller mutating the returned slice cannot reach the package vocabulary.
func TestKnownAttributes_ReturnsCopy(t *testing.T) {
	first := KnownAttributes()
	first[0] = "mutated"

	if KnownAttributes()[0] == "mutated" {
		t.Error("KnownAttributes() exposed the package-level vocabulary to mutation")
	}
}

// The closed set is checkable and the operator's own prefix is not, so a typo
// is caught while an operator still tags a provider with anything.
func TestMatchable(t *testing.T) {
	tests := []struct {
		name string
		want bool
	}{
		{name: AttrArchitecture, want: true},
		{name: AttrFreeQuotaPercent, want: true},
		{name: MetaPrefix + "region", want: true},
		{name: MetaPrefix + "anything at all", want: true},
		{name: "provider.architekture", want: false},
		{name: "provider.meta", want: false},
		{name: "node.class", want: false},
		{name: "", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Matchable(tt.name); got != tt.want {
				t.Errorf("Matchable(%q) = %v, want %v", tt.name, got, tt.want)
			}
		})
	}
}
