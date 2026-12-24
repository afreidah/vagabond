// -------------------------------------------------------------------------------
// Admission Tests
//
// Author: Alex Freidah
//
// Every rejection reason has to be reachable: a baseline every checker admits,
// and one case per reason that changes exactly one thing. Nothing constructs a
// provider, since admission is a pure function over snapshots.
// -------------------------------------------------------------------------------

package scheduler

import (
	"slices"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/plugin"
	"github.com/afreidah/vagabond/internal/state"
)

// -------------------------------------------------------------------------
// HELPERS
// -------------------------------------------------------------------------

// observed is a fixed point in time, so that a snapshot counts as observed
// without any test depending on when it ran.
var observed = time.Date(2026, 9, 19, 12, 0, 0, 0, time.UTC)

// baseRequest is a task every baseline provider can run: one container, no
// architecture, no limits, no image, and no routing policy at all.
func baseRequest() *Request {
	return &Request{
		Task: &job.Task{
			Name:   "build",
			Driver: job.DriverContainer,
		},
	}
}

// baseInput is a provider that admits the baseline request. Each table case
// changes one field, so whatever it produces is attributable to that field.
func baseInput() Input {
	in := Input{
		Provider: "test",
		Capabilities: plugin.Capabilities{
			Drivers:       []job.DriverName{job.DriverContainer},
			Architectures: []job.Arch{job.ArchAMD64},
			Features: plugin.FeatureInternetEgress | plugin.FeaturePrivateNetwork |
				plugin.FeatureArbitraryImages | plugin.FeatureVault | plugin.FeatureFiles,
			ObservedAt: observed,
		},
		Enabled: true,
		Healthy: true,
	}
	setFreePercent(&in, 50)

	return in
}

// admitOnly runs admission against a single provider and returns the verdict.
func admitOnly(t *testing.T, req *Request, in *Input) *Result {
	t.Helper()

	result := Admit(req, []Input{*in})

	return &result
}

// apply builds the request and provider one table case describes.
func (tc reasonCase) apply() (*Request, Input) {
	req := baseRequest()
	if tc.request != nil {
		tc.request(req)
	}

	in := baseInput()
	if tc.input != nil {
		tc.input(&in)
	}

	return req, in
}

// -------------------------------------------------------------------------
// BASELINE
// -------------------------------------------------------------------------

// The baseline request is admitted by the baseline provider, and only there.
func TestAdmitBaseline(t *testing.T) {
	t.Parallel()

	result := admitOnly(t, baseRequest(), new(baseInput()))

	if !result.Admitted() {
		t.Fatalf("baseline was rejected: %+v", result.Rejections)
	}

	if len(result.Candidates) != 1 {
		t.Fatalf("got %d candidates, want 1", len(result.Candidates))
	}

	if got := result.Candidates[0].Provider; got != "test" {
		t.Errorf("candidate provider = %q, want test", got)
	}
}

// -------------------------------------------------------------------------
// EVERY REASON
// -------------------------------------------------------------------------

// reasonCase changes one thing about the baseline and names the reason that
// change should produce.
type reasonCase struct {
	request func(*Request)
	input   func(*Input)
	want    Reason
}

// reasonCases is shared by the table test and the coverage test, so that
// retiring a case cannot leave a reason silently unproduced.
var reasonCases = map[string]reasonCase{
	"job routes elsewhere": {
		request: func(r *Request) {
			r.Routing = &job.Routing{Providers: []string{"somewhere-else"}}
		},
		want: ReasonNotAllowlisted,
	},
	"provider charges and job will not pay": {
		input: func(in *Input) { in.Capabilities.EstimatedCost = 5 },
		want:  ReasonCostPolicy,
	},
	"driver not offered": {
		input: func(in *Input) {
			in.Capabilities.Drivers = []job.DriverName{job.DriverFunction}
		},
		want: ReasonDriverUnsupported,
	},
	"architecture not offered": {
		request: func(r *Request) {
			r.Task.Execution = &job.ExecutionRequirements{
				Architecture: new(job.ArchARM64),
			}
		},
		want: ReasonArchUnsupported,
	},
	"image the provider will not run": {
		request: func(r *Request) { r.Image = "golang:1.27" },
		input:   func(in *Input) { in.Capabilities.Features &^= plugin.FeatureArbitraryImages },
		want:    ReasonImageUnsupported,
	},
	"private networking unavailable": {
		request: func(r *Request) {
			r.Task.Network = &job.Network{Private: new(true)}
		},
		input: func(in *Input) { in.Capabilities.Features &^= plugin.FeaturePrivateNetwork },
		want:  ReasonNetworkUnsupported,
	},
	"egress unavailable": {
		request: func(r *Request) {
			r.Task.Network = &job.Network{Internet: new(true)}
		},
		input: func(in *Input) { in.Capabilities.Features &^= plugin.FeatureInternetEgress },
		want:  ReasonNetworkUnsupported,
	},
	"vault the provider is not set to take": {
		request: func(r *Request) { r.Task.Vault = &job.Vault{} },
		input:   func(in *Input) { in.Capabilities.Features &^= plugin.FeatureVault },
		want:    ReasonVaultUnsupported,
	},
	"files the provider cannot place": {
		request: func(r *Request) {
			r.Task.Templates = []job.Template{{Data: "x", Destination: new("secrets/x")}}
		},
		input: func(in *Input) { in.Capabilities.Features &^= plugin.FeatureFiles },
		want:  ReasonFilesUnsupported,
	},
	"a service on a provider hosting none": {
		request: func(r *Request) {
			r.Task.Service = &job.Service{Port: 8080}
		},
		input: func(in *Input) { in.Capabilities.Features &^= plugin.FeatureServices },
		want:  ReasonServiceUnsupported,
	},
	"more memory than the provider allows": {
		request: func(r *Request) {
			r.Task.Resources = &job.Resources{Memory: new(4096)}
		},
		input: func(in *Input) {
			in.Capabilities.MaxResources = plugin.Limits{Memory: new(512)}
		},
		want: ReasonResourcesExceeded,
	},
	"more cpu than the provider allows": {
		request: func(r *Request) {
			r.Task.Resources = &job.Resources{CPU: new(4000)}
		},
		input: func(in *Input) {
			in.Capabilities.MaxResources = plugin.Limits{CPU: new(1800)}
		},
		want: ReasonResourcesExceeded,
	},
	"no room left": {
		request: func(r *Request) {
			r.Task.Resources = &job.Resources{CPU: new(1)}
		},
		input: func(in *Input) {
			in.Capabilities.MaxResources = plugin.Limits{CPU: new(0)}
		},
		want: ReasonResourcesExceeded,
	},
	"an undeclared size over the limit at the provider's default": {
		input: func(in *Input) {
			in.Capabilities.MaxResources = plugin.Limits{Memory: new(512)}
			in.Capabilities.DefaultResources = plugin.Resources{Memory: 1024}
		},
		want: ReasonResourcesExceeded,
	},
	"longer than the provider allows": {
		request: func(r *Request) {
			r.Execution.Duration = 20 * time.Minute
		},
		input: func(in *Input) {
			in.Capabilities.MaxDuration = 15 * time.Minute
		},
		want: ReasonDurationExceeded,
	},
	"constraint names an attribute nobody publishes": {
		request: func(r *Request) {
			r.Routing = &job.Routing{Constraints: []job.Constraint{{
				Attribute: "provider.architekture",
				Operator:  job.OperatorSetContains,
				Value:     "amd64",
			}}}
		},
		want: ReasonAttributeUnknown,
	},
	"constraint not satisfied": {
		request: func(r *Request) {
			r.Routing = &job.Routing{Constraints: []job.Constraint{{
				Attribute: plugin.AttrArchitecture,
				Operator:  job.OperatorSetContains,
				Value:     "arm64",
			}}}
		},
		want: ReasonConstraintUnmet,
	},
	"operator turned it off": {
		input: func(in *Input) { in.Enabled = false },
		want:  ReasonProviderDisabled,
	},
	"operator turned it off through the API": {
		input: func(in *Input) { in.Disabled = &state.Disabled{At: observed} },
		want:  ReasonProviderDisabled,
	},
	"operator turned the node off through the API": {
		input: func(in *Input) { in.NodeDisabled = &state.Disabled{At: observed} },
		want:  ReasonNodeDisabled,
	},
	"provider is not answering": {
		input: func(in *Input) { in.Healthy = false },
		want:  ReasonUnhealthy,
	},
	"free tier is spent": {
		input: func(in *Input) { setFreePercent(in, 0) },
		want:  ReasonQuotaExhausted,
	},
}

// Together the cases are the proof that no reason in the vocabulary is
// unreachable.
func TestAdmitProducesEveryReason(t *testing.T) {
	t.Parallel()

	for name, tc := range reasonCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			req, in := tc.apply()

			result := admitOnly(t, req, &in)
			if result.Admitted() {
				t.Fatalf("provider was admitted, want %s", tc.want)
			}

			assertRejection(t, &result.Rejections[0], tc.want)
		})
	}
}

// assertRejection checks what every rejection owes a reader: the code a machine
// branches on, the provider it belongs to, and prose carrying the numbers.
func assertRejection(t *testing.T, got *Rejection, want Reason) {
	t.Helper()

	if got.Reason != want {
		t.Errorf("reason = %s, want %s (also: %v)", got.Reason, want, got.Also)
	}

	if got.Provider != "test" {
		t.Errorf("rejection provider = %q, want test", got.Provider)
	}

	if got.Detail == "" {
		t.Error("rejection carries no detail for a person to read")
	}
}

// Every check's reason is claimed by a case above, so a check nothing triggers
// fails here.
func TestEveryReasonIsCovered(t *testing.T) {
	t.Parallel()

	claimed := make(map[Reason]bool, len(reasonCases))
	for _, tc := range reasonCases {
		claimed[tc.want] = true
	}

	for _, c := range checks {
		if !claimed[c.reason] {
			t.Errorf("no case produces %s", c.reason)
		}
	}
}

// The feature checks name the first feature missing in the words a plan shows,
// and the network check covers both networks, internet first.
func TestAdmitNamesTheFirstMissingFeature(t *testing.T) {
	t.Parallel()

	req := baseRequest()
	req.Image = "golang:1.27"
	req.Task.Network = &job.Network{Internet: new(true), Private: new(true)}
	req.Task.Vault = &job.Vault{}
	req.Task.Templates = []job.Template{{Data: "x", Destination: new("secrets/x")}}

	images := plugin.FeatureArbitraryImages
	internet := images | plugin.FeatureInternetEgress
	networks := internet | plugin.FeaturePrivateNetwork
	vault := networks | plugin.FeatureVault

	for _, tc := range []struct {
		features plugin.Features
		reason   Reason
		detail   string
	}{
		{0, ReasonImageUnsupported, "The task runs golang:1.27 and this provider runs only its own images."},
		{images, ReasonNetworkUnsupported, "The task requires internet egress and this provider offers none."},
		{internet, ReasonNetworkUnsupported, "The task requires private networking and this provider offers none."},
		{networks, ReasonVaultUnsupported, "The task reads secrets from Vault, and this provider is not set to take them."},
		{vault, ReasonFilesUnsupported, "The task's templates or identities write files, and this provider places none."},
	} {
		in := baseInput()
		in.Capabilities.Features = tc.features

		got := admitOnly(t, req, &in).Rejections[0]
		if got.Reason != tc.reason || got.Detail != tc.detail {
			t.Errorf("with %b: %s %q, want %s %q", tc.features, got.Reason, got.Detail, tc.reason, tc.detail)
		}
	}
}

// -------------------------------------------------------------------------
// COLLECTING EVERY REASON
// -------------------------------------------------------------------------

// A provider that fails several checks reports all of them, so that fixing the
// first does not simply reveal the second on the next run.
func TestAdmitCollectsEveryReason(t *testing.T) {
	t.Parallel()

	req := baseRequest()
	req.Execution.Duration = 20 * time.Minute
	req.Image = "golang:1.27"

	in := baseInput()
	in.Capabilities = plugin.FixtureWorker(observed)
	setFreePercent(&in, 0)

	result := admitOnly(t, req, &in)

	rejection := result.Rejections[0]

	if rejection.Reason != ReasonDriverUnsupported {
		t.Errorf("first reason = %s, want %s", rejection.Reason, ReasonDriverUnsupported)
	}

	want := []Reason{
		ReasonImageUnsupported,
		ReasonDurationExceeded,
		ReasonQuotaExhausted,
	}

	if diff := cmp.Diff(want, rejection.Also); diff != "" {
		t.Errorf("collected reasons mismatch (-want +got):\n%s", diff)
	}
}

// The first rejection is the only one carrying prose, because it is the only
// one the plan table renders.
func TestAdmitDetailsOnlyTheFirst(t *testing.T) {
	t.Parallel()

	req := baseRequest()

	in := baseInput()
	in.Enabled = false
	in.Healthy = false

	rejection := admitOnly(t, req, &in).Rejections[0]

	if rejection.Detail == "" {
		t.Error("the rendered rejection carries no detail")
	}

	if diff := cmp.Diff([]Reason{ReasonUnhealthy}, rejection.Also); diff != "" {
		t.Errorf("collected reasons mismatch (-want +got):\n%s", diff)
	}
}

// A provider turned off through the API is rejected saying when, and naming
// who when the operator's certificate gave a name.
func TestAdmitNamesWhoDisabledIt(t *testing.T) {
	t.Parallel()

	for by, want := range map[string]string{
		"":      "An operator disabled this provider at 2026-09-19T12:00:00Z.",
		"alice": "alice disabled this provider at 2026-09-19T12:00:00Z.",
	} {
		in := baseInput()
		in.Disabled = &state.Disabled{At: observed, By: by}

		rejection := admitOnly(t, baseRequest(), &in).Rejections[0]
		if rejection.Reason != ReasonProviderDisabled || rejection.Detail != want {
			t.Errorf("rejection = %+v, want %s with %q", rejection, ReasonProviderDisabled, want)
		}
	}
}

// -------------------------------------------------------------------------
// THE THREE FIXTURES
// -------------------------------------------------------------------------

// A real container task against all three execution families: only the
// container family admits it, and each other rejection says why.
func TestAdmitContainerTaskAcrossFixtures(t *testing.T) {
	t.Parallel()

	req, _ := NewRequest(&job.Task{
		Name:      "test",
		Driver:    job.DriverContainer,
		Timeout:   new(job.Duration("20m")),
		Resources: &job.Resources{CPU: new(2000), Memory: new(2048)},
		Execution: &job.ExecutionRequirements{Architecture: new(job.ArchAMD64)},
		Network:   &job.Network{Internet: new(true)},
	}, nil, "")
	req.Image = "golang:1.27"

	inputs := []Input{
		fixtureInput("code-engine", plugin.FixtureContainer),
		fixtureInput("lambda", plugin.FixtureFunction),
		fixtureInput("workers", plugin.FixtureWorker),
	}

	result := Admit(req, inputs)

	// Only the container family can run a general CI task.
	if diff := cmp.Diff([]string{"code-engine"}, candidateNames(&result)); diff != "" {
		t.Errorf("candidates mismatch (-want +got):\n%s", diff)
	}

	rejections := map[string]Rejection{}
	for _, r := range result.Rejections {
		rejections[r.Provider] = r
	}

	// Both refuse on the driver; the collected reasons are where they differ
	for _, name := range []string{"lambda", "workers"} {
		if got := rejections[name].Reason; got != ReasonDriverUnsupported {
			t.Errorf("%s: reason = %s, want %s", name, got, ReasonDriverUnsupported)
		}
	}

	// Lambda offers both architectures; Workers offers none
	lambda := rejections["lambda"].Also
	if slices.Contains(lambda, ReasonArchUnsupported) {
		t.Errorf("lambda rejected on architecture it offers: %v", lambda)
	}

	workers := rejections["workers"].Also
	if !slices.Contains(workers, ReasonArchUnsupported) {
		t.Errorf("workers did not reject on architecture: %v", workers)
	}

	for _, want := range []Reason{ReasonImageUnsupported, ReasonDurationExceeded} {
		if !slices.Contains(lambda, want) {
			t.Errorf("lambda did not report %s: %v", want, lambda)
		}
	}
}

// fixtureInput wraps a capability fixture in an otherwise healthy provider.
func fixtureInput(name string, fixture func(time.Time) plugin.Capabilities) Input {
	in := Input{
		Provider:     name,
		Capabilities: fixture(observed),
		Enabled:      true,
		Healthy:      true,
	}
	setFreePercent(&in, 50)

	return in
}

// candidateNames returns the admitted providers in result order.
func candidateNames(r *Result) []string {
	names := make([]string, 0, len(r.Candidates))
	for i := range r.Candidates {
		names = append(names, r.Candidates[i].Provider)
	}

	return names
}

// -------------------------------------------------------------------------
// DETERMINISM
// -------------------------------------------------------------------------

// Plan output has to be diffable in CI, which it is not if the order depends on
// how providers happened to be configured.
func TestAdmitIsOrderedByProvider(t *testing.T) {
	t.Parallel()

	req := baseRequest()

	inputs := []Input{
		fixtureInput("zulu", plugin.FixtureContainer),
		fixtureInput("alpha", plugin.FixtureContainer),
		fixtureInput("mike", plugin.FixtureFunction),
		fixtureInput("bravo", plugin.FixtureFunction),
	}

	result := Admit(req, inputs)

	if diff := cmp.Diff([]string{"alpha", "zulu"}, candidateNames(&result)); diff != "" {
		t.Errorf("candidates mismatch (-want +got):\n%s", diff)
	}

	var rejected []string
	for _, r := range result.Rejections {
		rejected = append(rejected, r.Provider)
	}

	if diff := cmp.Diff([]string{"bravo", "mike"}, rejected); diff != "" {
		t.Errorf("rejections mismatch (-want +got):\n%s", diff)
	}
}

// Admission leaves its inputs unchanged, so a plan and the run after it judge
// the same snapshot.
func TestAdmitDoesNotMutateInputs(t *testing.T) {
	t.Parallel()

	inputs := []Input{fixtureInput("code-engine", plugin.FixtureContainer)}
	before := inputs[0].Capabilities.Clone()

	Admit(baseRequest(), inputs)

	if diff := cmp.Diff(before, inputs[0].Capabilities); diff != "" {
		t.Errorf("admission changed its input (-before +after):\n%s", diff)
	}
}

// -------------------------------------------------------------------------
// RETRYABILITY
// -------------------------------------------------------------------------

// The reason a caller waits rather than edits has to survive being collected
// alongside permanent ones.
func TestRetryable(t *testing.T) {
	t.Parallel()

	spent := baseInput()
	setFreePercent(&spent, 0)

	onQuota := Admit(baseRequest(), []Input{spent})
	if !onQuota.Retryable() {
		t.Error("a job refused only on quota is not retryable")
	}

	mismatched := baseInput()
	mismatched.Capabilities.Drivers = []job.DriverName{job.DriverWorker}

	onDriver := Admit(baseRequest(), []Input{mismatched})
	if onDriver.Retryable() {
		t.Error("a job refused on driver support is retryable")
	}
}

// A disabled provider only waits for enabling when it is in the job's group:
// outside it, enabling it changes nothing, so the plan must not say to wait.
func TestRetryable_DisabledOutsideTheGroup(t *testing.T) {
	t.Parallel()

	req := baseRequest()
	req.Routing = &job.Routing{Constraints: []job.Constraint{{
		Attribute: plugin.MetaPrefix + "groups",
		Operator:  job.OperatorSetContains,
		Value:     "eu",
	}}}

	for _, tt := range []struct {
		groups string
		want   bool
	}{
		{groups: "free,eu", want: true},
		{groups: "free,us", want: false},
	} {
		in := baseInput()
		in.Meta = map[string]string{"groups": tt.groups}
		in.Disabled = &state.Disabled{At: observed, By: "operator"}

		result := Admit(req, []Input{in})
		if got := result.Retryable(); got != tt.want {
			t.Errorf("groups %q: Retryable() = %v, want %v", tt.groups, got, tt.want)
		}
	}
}
