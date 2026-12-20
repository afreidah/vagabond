// -------------------------------------------------------------------------------
// Registry Tests
//
// Author: Alex Freidah
//
// The acceptance test is first: a configuration naming one provider per
// execution family reaches admission as inputs, with no cloud account in the
// path. The rest cover what a registry does when something is wrong: a provider
// that fails a refresh or is disabled survives, and stays visible to a plan.
// -------------------------------------------------------------------------------

package registry

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/afreidah/vagabond/internal/agent"
	"github.com/afreidah/vagabond/internal/agent/agenttest"
	"github.com/afreidah/vagabond/internal/agent/executor/executortest"
	"github.com/afreidah/vagabond/internal/agent/fingerprint"
	"github.com/afreidah/vagabond/internal/config"
	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/nodes"
	"github.com/afreidah/vagabond/internal/plugin"
	"github.com/afreidah/vagabond/internal/providers/gcp/cloudrun"
	"github.com/afreidah/vagabond/internal/providers/pool"
	"github.com/afreidah/vagabond/internal/quota"
	"github.com/afreidah/vagabond/internal/scheduler"
	"github.com/afreidah/vagabond/internal/state"
	"github.com/afreidah/vagabond/internal/testkit"
)

// -------------------------------------------------------------------------
// HELPERS
// -------------------------------------------------------------------------

// fixturePath is the deployment registering all three families.
var fixturePath = filepath.Join("testdata", "providers.hcl")

// build is the common shape: decode a snippet and construct a registry, failing
// on anything either step reports.
func build(t *testing.T, src string) *Registry {
	t.Helper()

	cfg, diags := config.Load("test.hcl", []byte(src))
	if diags.HasErrors() {
		t.Fatalf("loading configuration failed: %s", diags.Error())
	}

	r, diags := New(t.Context(), cfg)
	if diags.HasErrors() {
		t.Fatalf("building registry failed: %s", diags.Error())
	}

	return r
}

// joined builds a registry of providers over a homelab pool that a real agent
// has joined under each of names, running the fake executor, which serves.
func joined(t *testing.T, providers []config.Provider, names ...string) *Registry {
	t.Helper()

	listener := testkit.Loopback(t)
	conns := nodes.New(nil)

	go func() { _ = conns.Serve(t.Context(), listener, nil) }()

	r, diags := New(t.Context(), &config.File{Providers: providers}, WithNodes(conns))
	if diags.HasErrors() {
		t.Fatalf("building registry failed: %s", diags.Error())
	}

	for _, name := range names {
		agenttest.Run(t, &agent.Config{Servers: []string{listener.Addr().String()}, Pool: "homelab", Name: name},
			fingerprint.Node{Architecture: "amd64", CPU: 8000, Memory: 4096}, &executortest.Fake{Host: "127.0.0.1"})

		testkit.Eventually(t, 5*time.Second, name+" to join", func() bool {
			_, ok := conns.Get(name)

			return ok
		})
	}

	return r
}

// providerNames lists every configured provider in the order admission reads
// them, enabled or not.
func providerNames(r *Registry) []string {
	inputs := r.Inputs(job.DefaultNamespace, nil)

	names := make([]string, 0, len(inputs))
	for i := range inputs {
		names = append(names, inputs[i].Provider)
	}

	return names
}

// -------------------------------------------------------------------------
// ACCEPTANCE
// -------------------------------------------------------------------------

// The fixture deployment reaches admission as inputs, ordered, tagged, and
// with its disabled provider kept.
func TestFixtureLoadsIntoInputs(t *testing.T) {
	t.Parallel()

	cfg, diags := config.LoadFile(fixturePath)
	if diags.HasErrors() {
		t.Fatalf("loading %s failed: %s", fixturePath, diags.Error())
	}

	r, diags := New(t.Context(), cfg)
	if diags.HasErrors() {
		t.Fatalf("building registry failed: %s", diags.Error())
	}

	if err := r.Refresh(t.Context()); err != nil {
		t.Fatalf("refresh failed: %s", err)
	}

	inputs := r.Inputs(job.DefaultNamespace, nil)
	if len(inputs) != 3 {
		t.Fatalf("got %d inputs, want 3", len(inputs))
	}

	// Ordered by name, so a plan built from them is diffable.
	want := []string{"container-primary", "function-primary", "worker-primary"}
	if diff := cmp.Diff(want, providerNames(r)); diff != "" {
		t.Errorf("names mismatch (-want +got):\n%s", diff)
	}

	container := inputs[0]

	if !container.Enabled || !container.Healthy {
		t.Errorf("container-primary: enabled=%t healthy=%t, want both true",
			container.Enabled, container.Healthy)
	}

	if diff := cmp.Diff([]job.DriverName{job.DriverContainer}, container.Capabilities.Drivers); diff != "" {
		t.Errorf("drivers mismatch (-want +got):\n%s", diff)
	}

	if budgets := r.Budgets(); !budgets.Total("container-primary").Unlimited() {
		t.Error("container-primary declared no pools but enforces some")
	} else if budgets.Total("function-primary").Unlimited() {
		t.Error("function-primary declared a pool that did not reach the budgets")
	}

	// The provider's meta has to arrive where a constraint can see it.
	attrs := container.Attributes(quota.Usage{})
	if got := attrs[plugin.MetaPrefix+"region"]; got != "us-south" {
		t.Errorf("provider.meta.region = %q, want us-south", got)
	}

	// A disabled provider is kept, so a plan can say why it was not used.
	worker := inputs[2]
	if worker.Enabled {
		t.Error("worker-primary is enabled, want it off")
	}

	// Refresh skips it, so it advertises nothing at all.
	if worker.Capabilities.Drivers != nil {
		t.Errorf("a disabled provider advertised %v", worker.Capabilities.Drivers)
	}
}

// The example configuration an operator is pointed at loads and builds;
// nothing else checks it.
func TestExampleConfigBuilds(t *testing.T) {
	t.Parallel()

	path := filepath.Join("..", "..", "examples", "config.hcl")

	cfg, diags := config.LoadFile(path)
	if diags.HasErrors() {
		t.Fatalf("example configuration does not load: %s", diags.Error())
	}

	r, diags := New(t.Context(), cfg)
	if diags.HasErrors() {
		t.Fatalf("example configuration does not build: %s", diags.Error())
	}

	if r.Len() == 0 {
		t.Error("example configuration registered no providers")
	}
}

// -------------------------------------------------------------------------
// CONSTRUCTION
// -------------------------------------------------------------------------

// A nil configuration builds an empty registry.
func TestNewNilConfig(t *testing.T) {
	t.Parallel()

	r, diags := New(t.Context(), nil)
	if diags.HasErrors() {
		t.Fatalf("building an empty registry failed: %s", diags.Error())
	}

	if r.Len() != 0 {
		t.Errorf("Len() = %d, want 0", r.Len())
	}

	if got := r.Inputs(job.DefaultNamespace, nil); len(got) != 0 {
		t.Errorf("Inputs() = %v, want empty", got)
	}
}

// An unknown provider type is refused, naming the type, the provider and the
// known types.
func TestNewUnknownType(t *testing.T) {
	t.Parallel()

	cfg, diags := config.Load("test.hcl", []byte(`
provider "mystery" { type = "fake-quantum" }
`))
	if diags.HasErrors() {
		t.Fatalf("loading configuration failed: %s", diags.Error())
	}

	_, diags = New(t.Context(), cfg)
	if !diags.HasErrors() {
		t.Fatal("an unknown provider type was accepted")
	}

	// The operator reading it is looking at a typo.
	for _, want := range []string{"fake-quantum", "mystery", TypeFakeContainer} {
		if !strings.Contains(diags.Error(), want) {
			t.Errorf("diagnostics %q do not mention %q", diags.Error(), want)
		}
	}
}

// A tag no string can stand for fails construction.
func TestNewRejectsBadTags(t *testing.T) {
	t.Parallel()

	cfg, diags := config.Load("test.hcl", []byte(`
provider "tagged" {
  type = "fake-container"

  meta {
    replicas = ["a"]
  }
}
`))
	if diags.HasErrors() {
		t.Fatalf("loading configuration failed: %s", diags.Error())
	}

	if _, diags := New(t.Context(), cfg); !diags.HasErrors() {
		t.Fatal("expected a list tag to fail construction")
	}
}

// Providers are held in name order, whatever order they were configured in.
func TestNewSortsByName(t *testing.T) {
	t.Parallel()

	r := build(t, `
provider "zulu"   { type = "fake-container" }
provider "alpha"  { type = "fake-function" }
provider "mike"   { type = "fake-worker" }
`)

	want := []string{"alpha", "mike", "zulu"}
	if diff := cmp.Diff(want, providerNames(r)); diff != "" {
		t.Errorf("names mismatch (-want +got):\n%s", diff)
	}
}

// -------------------------------------------------------------------------
// QUOTA
// -------------------------------------------------------------------------

// The quota comes from whatever the caller reads it through, so plan and run
// see the same ledger; with no reader there are no pools.
func TestInputsCarryTheStanding(t *testing.T) {
	t.Parallel()

	r := build(t, `
provider "a" { type = "fake-container" }
provider "b" { type = "fake-function" }
`)

	standing := func(namespace, provider string) quota.Standing {
		return quota.Standing{Namespace: namespace + "/" + provider}
	}

	for _, in := range r.Inputs("ci", standing) {
		if want := "ci/" + in.Provider; in.Quota.Namespace != want {
			t.Errorf("%s read the quota of %q, want %q", in.Provider, in.Quota.Namespace, want)
		}
	}

	if q := r.Inputs("ci", nil)[0].Quota; !q.Unlimited() {
		t.Errorf("Quota without a reader = %+v, want no pools", q)
	}
}

// The budgets a ledger is built over carry each provider's pools and each
// namespace's share, and a namespace with none leaves the total as the only
// limit.
func TestBudgetsCarryTotalsAndShares(t *testing.T) {
	t.Parallel()

	r := build(t, `
provider "unmetered" { type = "fake-container" }

provider "fn" {
  type = "fake-function"

  pool "requests" {
    meter  = "executions"
    limit  = 100
    period = "monthly"
  }
}

namespace "ci" {
  quota "fn" {
    pool "requests" {
      meter  = "executions"
      limit  = 10
      period = "monthly"
    }
  }
}

namespace "empty" {}
`)

	switch budgets := r.Budgets(); {
	case len(budgets.Totals) != 2 || budgets.Total("fn").Unlimited() || !budgets.Total("unmetered").Unlimited():
		t.Errorf("Budgets().Totals = %v, want both providers, with fn's pool", budgets.Totals)
	case budgets.Share("ci", "fn").Unlimited():
		t.Error("ci's share of fn did not reach the budgets")
	case !budgets.Share("empty", "fn").Unlimited():
		t.Error("a namespace with no quotas has a share")
	}

	for _, name := range []string{"ci", "empty", job.DefaultNamespace} {
		if !r.HasNamespace(name) {
			t.Errorf("HasNamespace(%q) = false", name)
		}
	}

	if r.HasNamespace("undeclared") {
		t.Error("HasNamespace() accepted an undeclared namespace")
	}
}

// -------------------------------------------------------------------------
// REFRESH
// -------------------------------------------------------------------------

// failingProvider answers nothing, which is how an unreachable provider looks
// from here.
type failingProvider struct {
	plugin.StatusNotSupported
	plugin.ResultNotSupported
	plugin.CancelNotSupported

	name string
	err  error
}

// Name returns the name the provider was given.
func (p *failingProvider) Name() string { return p.name }

// Capabilities fails with err.
func (p *failingProvider) Capabilities(context.Context) (plugin.Capabilities, error) {
	return plugin.Capabilities{}, p.err
}

// Submit fails with err.
func (p *failingProvider) Submit(
	context.Context, execution.ID, *job.Task,
) (plugin.Submission, error) {
	return plugin.Submission{}, p.err
}

// A provider that fails a refresh is marked unhealthy but kept with its last
// snapshot, and the providers after it are still refreshed.
func TestRefreshKeepsFailingProvider(t *testing.T) {
	t.Parallel()

	r := build(t, `
provider "flaky"  { type = "fake-container" }
provider "steady" { type = "fake-function" }
`)

	// A first refresh everything answers, so there is a snapshot to lose.
	if err := r.Refresh(context.Background()); err != nil {
		t.Fatalf("first refresh failed: %s", err)
	}

	boom := errors.New("connection refused")
	r.entries[0].provider = &failingProvider{name: "flaky", err: boom}

	err := r.Refresh(context.Background())
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want it to wrap the provider failure", err)
	}

	inputs := r.Inputs(job.DefaultNamespace, nil)

	if inputs[0].Healthy {
		t.Error("flaky is healthy after failing a refresh")
	}

	// A transient outage must not leave the provider unplaceable later.
	if inputs[0].Capabilities.Drivers == nil {
		t.Error("flaky lost its last known capabilities")
	}

	// A refresh that stopped at the first failure would leave the rest stale.
	if !inputs[1].Healthy || inputs[1].Capabilities.Drivers == nil {
		t.Error("steady was not refreshed after an earlier provider failed")
	}
}

// A disabled provider is not asked, so a failing one fails no refresh.
func TestRefreshSkipsDisabled(t *testing.T) {
	t.Parallel()

	r := build(t, `
provider "off" {
  type    = "fake-container"
  enabled = false
}
`)

	boom := errors.New("connection refused")
	r.entries[0].provider = &failingProvider{name: "off", err: boom}

	if err := r.Refresh(context.Background()); err != nil {
		t.Fatalf("refresh failed on a disabled provider: %s", err)
	}
}

// A provider disabled through the API is marked in Inputs and stays enabled
// by its configuration. A refresh still asks it, so a failure marks it
// unhealthy. Emptying the set clears the mark.
func TestSetDisabledMarksInputsAndKeepsRefreshing(t *testing.T) {
	t.Parallel()

	r := build(t, `
provider "off" { type = "fake-container" }
provider "on"  { type = "fake-container" }
`)

	disabled := state.Disabled{At: time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC), By: "alice"}
	r.SetDisabled(map[state.Ref]state.Disabled{{Kind: state.KindProvider, Name: "off"}: disabled})

	boom := errors.New("connection refused")
	r.entries[0].provider = &failingProvider{name: "off", err: boom}

	if err := r.Refresh(context.Background()); !errors.Is(err, boom) {
		t.Fatalf("Refresh() = %v, want the disabled provider asked and failing", err)
	}

	inputs := r.Inputs(job.DefaultNamespace, nil)

	if off := inputs[0]; off.Disabled == nil || *off.Disabled != disabled || !off.Enabled || off.Healthy {
		t.Errorf("off = %+v, want disabled by alice, enabled in configuration, and unhealthy", off)
	}

	if inputs[1].Disabled != nil {
		t.Errorf("on = %+v, want it not disabled", inputs[1])
	}

	r.SetDisabled(nil)

	if again := r.Inputs(job.DefaultNamespace, nil); again[0].Disabled != nil {
		t.Errorf("off = %+v after the set was emptied, want it not disabled", again[0])
	}
}

// -------------------------------------------------------------------------
// QUERIES
// -------------------------------------------------------------------------

// A configured provider is found by name, and an unconfigured name is not.
func TestProviderLookup(t *testing.T) {
	t.Parallel()

	r := build(t, `provider "container-primary" { type = "fake-container" }`)

	p, ok := r.Provider("container-primary")
	if !ok {
		t.Fatal("configured provider was not found")
	}

	if got := p.Name(); got != "container-primary" {
		t.Errorf("Name() = %q, want container-primary", got)
	}

	if _, ok := r.Provider("nope"); ok {
		t.Error("an unconfigured name was found")
	}
}

// Every Inputs call hands out its own copy of the cached snapshot, so a caller
// that changes its drivers does not change what the next one sees.
func TestInputsAreIndependent(t *testing.T) {
	t.Parallel()

	r := build(t, `provider "container-primary" { type = "fake-container" }`)

	if err := r.Refresh(context.Background()); err != nil {
		t.Fatalf("refresh failed: %s", err)
	}

	first := r.Inputs(job.DefaultNamespace, nil)[0]
	first.Capabilities.Drivers[0] = job.DriverWorker

	if got := r.Inputs(job.DefaultNamespace, nil)[0].Capabilities.Drivers[0]; got != job.DriverContainer {
		t.Errorf("mutating one input changed the registry: driver = %q", got)
	}
}

// vault = true admits a task with a vault block on the provider and on each
// node of a pool, which admission judges alone; without it the task is refused.
func TestInputsCarryTheVaultOptIn(t *testing.T) {
	t.Parallel()

	r := joined(t, []config.Provider{
		{Name: "cloud", Type: TypeFakeContainer, Vault: true},
		{Name: "homelab", Type: pool.TypeContainerd, Vault: true},
		{Name: "plain", Type: TypeFakeContainer},
	}, "box1")

	if err := r.Refresh(t.Context()); err != nil {
		t.Fatalf("refresh failed: %s", err)
	}

	req := &scheduler.Request{Task: &job.Task{Name: "deploy", Driver: job.DriverContainer, Vault: &job.Vault{}}}
	result := scheduler.Admit(req, r.Inputs(job.DefaultNamespace, nil))

	var admitted []string
	for i := range result.Candidates {
		admitted = append(admitted, result.Candidates[i].Provider+"/"+result.Candidates[i].Node)
	}

	if diff := cmp.Diff([]string{"cloud/", "homelab/box1"}, admitted); diff != "" {
		t.Errorf("candidates mismatch (-want +got):\n%s", diff)
	}

	if len(result.Rejections) != 1 || result.Rejections[0].Provider != "plain" ||
		result.Rejections[0].Reason != scheduler.ReasonVaultUnsupported {
		t.Errorf("rejections = %+v, want plain refused with %s", result.Rejections, scheduler.ReasonVaultUnsupported)
	}
}

// A provider that advertises services without implementing plugin.Service
// loses the bit, so admission refuses it a service instead of the deployer
// waiting on it forever.
func TestInputsDropServicesWithoutTheContract(t *testing.T) {
	t.Parallel()

	r := build(t, `provider "cloud" { type = "fake-container" }`)

	p, _ := r.Provider("cloud")
	p.(*plugin.FakeContainerProvider).Caps.Features |= plugin.FeatureServices

	if err := r.Refresh(t.Context()); err != nil {
		t.Fatalf("refresh failed: %s", err)
	}

	if got := r.Inputs(job.DefaultNamespace, nil)[0].Capabilities.Features; got.Has(plugin.FeatureServices) {
		t.Errorf("features = %v, want services cleared", got)
	}
}

// A node disabled through the API is marked on its own member of the pool and
// nowhere else, and a provider of the same name as a node is not taken for it.
func TestSetDisabledMarksTheNode(t *testing.T) {
	t.Parallel()

	r := joined(t, []config.Provider{{Name: "homelab", Type: pool.TypeContainerd}}, "box1", "box2")

	at := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	d := state.Disabled{At: at, By: "alice", Deadline: at.Add(time.Hour)}
	r.SetDisabled(map[state.Ref]state.Disabled{
		{Kind: state.KindNode, Name: "box1"}:     d,
		{Kind: state.KindProvider, Name: "box2"}: d,
	})

	in := r.Inputs(job.DefaultNamespace, nil)[0]
	if in.Disabled != nil {
		t.Errorf("homelab = %+v, want the pool itself not disabled", in.Disabled)
	}

	members := make(map[string]*state.Disabled)
	for _, m := range in.Capabilities.Members {
		members[m.Name] = m.Disabled
	}

	if diff := cmp.Diff(map[string]*state.Disabled{"box1": &d, "box2": nil}, members); diff != "" {
		t.Errorf("members' disabled mismatch (-want +got):\n%s", diff)
	}

	if got := r.NodeDisabled("box1"); got == nil || *got != d || r.NodeDisabled("box2") != nil {
		t.Errorf("NodeDisabled(box1) = %+v, NodeDisabled(box2) = %+v; want box1 only", got, r.NodeDisabled("box2"))
	}
}

// A pool places a service's instance by admission over its members: a node
// turned off takes none, and the rest come in rank order. A provider not
// configured places nothing.
func TestPlacer_AdmitsAndRanksTheMembers(t *testing.T) {
	t.Parallel()

	r := joined(t, []config.Provider{{Name: "homelab", Type: pool.TypeContainerd}}, "box1", "box2", "box3")
	r.SetDisabled(map[state.Ref]state.Disabled{{Kind: state.KindNode, Name: "box2"}: {}})

	service := &job.Job{Type: new(job.TypeService), Tasks: []job.Task{{
		Name: "web", Driver: job.DriverContainer, Service: &job.Service{Port: 80},
		Config: &job.RawBlock{Body: testkit.Body(t, `image = "busybox:1.36"`)},
	}}}

	if got := r.placer("homelab")(service); !slices.Equal(got, []string{"box1", "box3"}) {
		t.Errorf("placer(homelab) = %v, want box1 and box3", got)
	}

	if got := r.placer("missing")(service); got != nil {
		t.Errorf("placer(missing) = %v, want nothing", got)
	}
}

// -------------------------------------------------------------------------
// PROVIDER TYPES
// -------------------------------------------------------------------------

// Every fake builds from nothing but a name, so the registry and job plan run
// with no cloud account.
func TestBuild(t *testing.T) {
	t.Parallel()

	for _, providerType := range []string{TypeFakeContainer, TypeFakeFunction, TypeFakeWorker} {
		t.Run(providerType, func(t *testing.T) {
			t.Parallel()

			p, diags := Build(t.Context(), providerType, Settings{Name: "named"})
			if diags.HasErrors() {
				t.Fatalf("building %s failed: %s", providerType, diags.Error())
			}

			if got := p.Name(); got != "named" {
				t.Errorf("Name() = %q, want named", got)
			}
		})
	}
}

// A real provider built with no configuration names the missing config block,
// rather than each absent attribute.
func TestBuildRealProviderNeedsConfig(t *testing.T) {
	t.Parallel()

	_, diags := Build(t.Context(), cloudrun.Type, Settings{Name: "gcp-cloud-run"})
	if !diags.HasErrors() {
		t.Fatal("a cloud-run provider built with no configuration")
	}

	if !strings.Contains(diags.Error(), "config block") {
		t.Errorf("diagnostics do not name the missing block: %s", diags.Error())
	}
}

// Both node types build over a server's nodes, and are refused outside one,
// which has none.
func TestBuildNodeProviders(t *testing.T) {
	t.Parallel()

	for _, providerType := range []string{pool.TypeContainerd, pool.TypeFirecracker} {
		t.Run(providerType, func(t *testing.T) {
			t.Parallel()

			if p, diags := Build(t.Context(), providerType, Settings{Name: "homelab", Nodes: nodes.New(nil)}); diags.HasErrors() || p.Name() != "homelab" {
				t.Errorf("Build() over a server's nodes = %v, %s", p, diags.Error())
			}

			if p, diags := Build(t.Context(), providerType, Settings{Name: "homelab"}); p != nil || !diags.HasErrors() {
				t.Errorf("Build() with no nodes = %v, %s; want refused", p, diags.Error())
			}
		})
	}
}

// An unknown type is refused, naming the types there are.
func TestBuildUnknownType(t *testing.T) {
	t.Parallel()

	_, diags := Build(t.Context(), "kubernetes", Settings{Name: "k8s"})
	if !diags.HasErrors() || !strings.Contains(diags.Error(), pool.TypeFirecracker) {
		t.Errorf("Build() of an unknown type = %s; want refused, listing firecracker", diags.Error())
	}
}

// -------------------------------------------------------------------------
// CREDENTIALS
// -------------------------------------------------------------------------

// A resolved credential reaches the plugin as bytes, and the plugin never
// learns whether it came from a file, the environment or a command.
func TestNewResolvesCredentials(t *testing.T) {
	t.Setenv("VAGABOND_TEST_KEY", "a-secret")

	cfg, diags := config.Load("test.hcl", []byte(`
provider "needs-a-key" {
  type = "fake-container"
  credentials { env = "VAGABOND_TEST_KEY" }
}
`))
	if diags.HasErrors() {
		t.Fatalf("loading configuration failed: %s", diags.Error())
	}

	if _, diags := New(t.Context(), cfg); diags.HasErrors() {
		t.Fatalf("building with a credential failed: %s", diags.Error())
	}
}

// A credential that cannot be resolved fails its provider at build, naming the
// provider and the source, rather than as a rejection later.
func TestNewReportsCredentialFailure(t *testing.T) {
	t.Parallel()

	cfg, diags := config.Load("test.hcl", []byte(`
provider "unreachable-secret" {
  type = "fake-container"
  credentials { file = "/nowhere/key.json" }
}
`))
	if diags.HasErrors() {
		t.Fatalf("loading configuration failed: %s", diags.Error())
	}

	_, diags = New(t.Context(), cfg)
	if !diags.HasErrors() {
		t.Fatal("an unresolvable credential was accepted")
	}

	for _, want := range []string{"unreachable-secret", "/nowhere/key.json"} {
		if !strings.Contains(diags.Error(), want) {
			t.Errorf("diagnostics do not mention %q: %s", want, diags.Error())
		}
	}
}

// One broken provider does not hide the next one's problem.
func TestNewCollectsEveryProblem(t *testing.T) {
	t.Parallel()

	cfg, diags := config.Load("test.hcl", []byte(`
provider "bad-type"   { type = "fake-quantum" }
provider "bad-secret" {
  type = "fake-container"
  credentials { file = "/nowhere/key.json" }
}
`))
	if diags.HasErrors() {
		t.Fatalf("loading configuration failed: %s", diags.Error())
	}

	_, diags = New(t.Context(), cfg)

	// Diagnostics.Error renders only the first, so read every one.
	var reported string
	for _, d := range diags {
		reported += d.Summary + " " + d.Detail + "\n"
	}

	for _, want := range []string{"bad-type", "bad-secret"} {
		if !strings.Contains(reported, want) {
			t.Errorf("diagnostics stopped before %q:\n%s", want, reported)
		}
	}
}

// -------------------------------------------------------------------------
// RECREDENTIAL
// -------------------------------------------------------------------------

// recredentialProvider records every credential it is handed, or refuses them
// all with err.
type recredentialProvider struct {
	failingProvider

	handed [][]byte
	err    error
}

// Recredential records credential, or refuses it.
func (p *recredentialProvider) Recredential(_ context.Context, credential []byte) error {
	if p.err != nil {
		return p.err
	}

	p.handed = append(p.handed, credential)

	return nil
}

// withKeyFile builds a registry of one provider reading its credential from a
// file holding "old", swaps in p, and returns the file's path.
func withKeyFile(t *testing.T, p *recredentialProvider) (*Registry, string) {
	t.Helper()

	path := filepath.Join(t.TempDir(), "key")
	writeKey(t, path, "old")

	r := build(t, `
provider "cloud" {
  type = "fake-container"
  credentials { file = "`+path+`" }
}
`)
	p.name = "cloud"
	r.entries[0].provider = p

	return r, path
}

// writeKey replaces the key file's contents.
func writeKey(t *testing.T, path, key string) {
	t.Helper()

	if err := os.WriteFile(path, []byte(key), 0o600); err != nil {
		t.Fatalf("writing the key: %v", err)
	}
}

// A rejected credential is read again from its source and handed over. A
// second rejection within recredentialEvery retries on that one rather than
// reading the source again.
func TestRecredential_ResolvesAgainAndHandsOver(t *testing.T) {
	t.Parallel()

	p := &recredentialProvider{}
	r, path := withKeyFile(t, p)

	writeKey(t, path, "new")

	if retry, err := r.Recredential(t.Context(), "cloud"); !retry || err != nil {
		t.Fatalf("Recredential() = %t, %v; want a retry", retry, err)
	}

	writeKey(t, path, "newer")

	if retry, err := r.Recredential(t.Context(), "cloud"); !retry || err != nil {
		t.Fatalf("second Recredential() = %t, %v; want a retry", retry, err)
	}

	if diff := cmp.Diff([][]byte{[]byte("new")}, p.handed); diff != "" {
		t.Errorf("credentials handed over (-want +got):\n%s", diff)
	}
}

// With nothing to refresh, a caller is told not to retry, and nothing fails.
func TestRecredential_NothingToRefresh(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		src  string
		name string
	}{
		"unknown provider": {
			src:  `provider "cloud" { type = "fake-container" }`,
			name: "elsewhere",
		},
		"no credentials block": {
			src:  `provider "cloud" { type = "fake-container" }`,
			name: "cloud",
		},
		"cannot take a credential": {
			src: `
provider "cloud" {
  type = "fake-container"
  credentials { env = "PATH" }
}
`,
			name: "cloud",
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			retry, err := build(t, tc.src).Recredential(t.Context(), tc.name)
			if retry || err != nil {
				t.Errorf("Recredential() = %t, %v; want no retry and no error", retry, err)
			}
		})
	}
}

// A source that can no longer be read fails the refresh, naming the provider.
func TestRecredential_SourceUnreadable(t *testing.T) {
	t.Parallel()

	p := &recredentialProvider{}
	r, path := withKeyFile(t, p)

	if err := os.Remove(path); err != nil {
		t.Fatalf("removing the key: %v", err)
	}

	retry, err := r.Recredential(t.Context(), "cloud")
	if retry || err == nil || !strings.Contains(err.Error(), "cloud") {
		t.Errorf("Recredential() = %t, %v; want no retry and an error naming the provider", retry, err)
	}

	if len(p.handed) != 0 {
		t.Errorf("handed over %d credentials, want none", len(p.handed))
	}
}

// A provider that refuses the new credential fails the refresh with its
// error.
func TestRecredential_ProviderRefuses(t *testing.T) {
	t.Parallel()

	unusable := errors.New("unusable key")
	r, _ := withKeyFile(t, &recredentialProvider{err: unusable})

	retry, err := r.Recredential(t.Context(), "cloud")
	if retry || !errors.Is(err, unusable) {
		t.Errorf("Recredential() = %t, %v; want no retry and the provider's error", retry, err)
	}
}
