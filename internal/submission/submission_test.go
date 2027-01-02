// -------------------------------------------------------------------------------
// Job Plugin Tests
//
// Author: Alex Freidah
//
// Job plugins served over real gRPC in the test: mutations applied in order
// and kept as patches, when a job is sent to the mutate hook at all, the
// operations a plugin asks for, validations all asked on the final job, what a
// change is refused for, each failure under both policies, skipped
// namespaces, secret providers and fetches, describing again on a new
// connection, and mutual TLS.
// -------------------------------------------------------------------------------

package submission

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/hcl/v2"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/afreidah/vagabond/internal/config"
	"github.com/afreidah/vagabond/internal/identity"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/jobs"
	"github.com/afreidah/vagabond/internal/jobspec"
	"github.com/afreidah/vagabond/internal/ptr"
	"github.com/afreidah/vagabond/internal/submission/submissiontest"
	"github.com/afreidah/vagabond/internal/telemetry"
	"github.com/afreidah/vagabond/internal/testkit"
	"github.com/afreidah/vagabond/internal/tlsconfig"
	"github.com/afreidah/vagabond/internal/tlsconfig/tlstest"
	jobpluginv1 "github.com/afreidah/vagabond/jobplugin/v1"
)

// -------------------------------------------------------------------------
// FIXTURES
// -------------------------------------------------------------------------

// buildJob takes no metadata at dispatch, so its final form is known at
// register.
const buildJob = `
job "build" {
  task "compile" {
    driver = "container"

    config {
      image = "golang:1.27"
    }
  }
}
`

// deployJob takes its target at dispatch.
const deployJob = `
job "deploy" {
  parameterized {
    meta "target" {}
  }

  task "apply" {
    driver = "container"

    config {
      image = "tool:1"
      args  = ["${meta.target}"]
    }
  }
}
`

// The hooks a test plugin takes.
var (
	mutate   = jobpluginv1.Hook_HOOK_MUTATE
	validate = jobpluginv1.Hook_HOOK_VALIDATE
	both     = []jobpluginv1.Hook{mutate, validate}
)

// register is what most tests submit for, from the ci token, to default.
var register = Request{Operation: Register, Namespace: job.DefaultNamespace, Caller: "ci"}

// loaded loads source with meta, failing the test on any error.
func loaded(t *testing.T, source string, meta map[string]string) *job.Job {
	t.Helper()

	parsed, diags := jobs.Load("test", []byte(source), jobspec.Input{Meta: meta})
	if diags.HasErrors() {
		t.Fatalf("loading the job: %s", diags.Error())
	}

	return &parsed.Spec.Jobs[0]
}

// served serves plugin and returns the block that calls it, named name.
func served(t *testing.T, name string, plugin *submissiontest.Plugin) config.JobPluginBlock {
	t.Helper()

	addr, _ := submissiontest.Serve(t, plugin)

	return config.JobPluginBlock{Name: name, Address: addr}
}

// pluginsOf connects to blocks, counting through tel, until the test ends.
func pluginsOf(t *testing.T, tel *telemetry.Telemetry, blocks ...config.JobPluginBlock) *Plugins {
	t.Helper()

	p, _, err := New(blocks, tel)
	if err != nil {
		t.Fatalf("New() = %v", err)
	}

	t.Cleanup(func() { _ = p.Close() })

	return p
}

// sentJob is the job a hook call was sent, decoded.
func sentJob(t *testing.T, req *jobpluginv1.HookRequest) *jobs.Document {
	t.Helper()

	var d jobs.Document
	if err := json.Unmarshal(req.GetJob(), &d); err != nil {
		t.Fatalf("decoding the job sent: %v", err)
	}

	return &d
}

// -------------------------------------------------------------------------
// MUTATE
// -------------------------------------------------------------------------

// Each plugin is sent the job as the one before it changed it, with how it
// was submitted, and the job comes back as the last left it, with every
// patch in order and every warning under its plugin's name.
func TestSubmit_MutatesInOrder(t *testing.T) {
	first := &submissiontest.Plugin{Hooks: both, Warnings: []string{"routing added"},
		Patch: `[{"op": "add", "path": "/routing", "value": {"max_cost_usd": 0}}]`}
	second := &submissiontest.Plugin{Hooks: both,
		Patch: `[{"op": "replace", "path": "/routing/max_cost_usd", "value": 2}]`}

	p := pluginsOf(t, nil, served(t, "first", first), served(t, "second", second))

	res, diags, err := p.Submit(t.Context(), register, loaded(t, buildJob, nil))
	if err != nil || diags.HasErrors() {
		t.Fatalf("Submit() = %v, %s", err, diags.Error())
	}

	if got := ptr.Deref(res.Job.Routing.MaxCost); got != 2 {
		t.Errorf("max_cost_usd = %d, want 2, the second plugin's", got)
	}

	if len(res.Patches) != 2 || res.Patches[0].Plugin != "first" || res.Patches[1].Plugin != "second" {
		t.Errorf("Patches = %+v, want first's then second's", res.Patches)
	}

	if want := `Job plugin "first": routing added`; len(res.Warnings) != 2 || res.Warnings[0] != want {
		t.Errorf("Warnings = %q, want first's under its name, from each of its hooks", res.Warnings)
	}

	sent := second.Requests(mutate)[0]
	if sent.GetOperation() != Register || sent.GetNamespace() != job.DefaultNamespace || sent.GetCaller() != "ci" {
		t.Errorf("second was sent %v to %q by %q, want register to default by ci",
			sent.GetOperation(), sent.GetNamespace(), sent.GetCaller())
	}

	if got := sentJob(t, sent).Routing; got == nil || ptr.Deref(got.MaxCost) != 0 {
		t.Errorf("second was sent routing %+v, want first's change", got)
	}

	if got := sentJob(t, first.Requests(validate)[0]).Routing; got == nil || ptr.Deref(got.MaxCost) != 2 {
		t.Errorf("validate was sent routing %+v, want the final job", got)
	}
}

// A job is sent to the mutate hook once in its life: when it is registered,
// or, when it takes metadata at dispatch, at each dispatch, run and plan,
// when it holds its final values. Every submission is validated.
func TestSubmit_MutatesOnce(t *testing.T) {
	cases := []struct {
		name    string
		req     Request
		source  string
		meta    map[string]string
		mutated bool
	}{
		{"registered", Request{Operation: Register}, buildJob, nil, true},
		{"dispatched after its registration", Request{Operation: Dispatch, Registered: true}, buildJob, nil, false},
		{"planned after its registration", Request{Operation: Plan, Registered: true}, buildJob, nil, false},
		{"run from a file", Request{Operation: Run}, buildJob, nil, true},
		{"parameterized, registered", Request{Operation: Register}, deployJob, map[string]string{"target": "${meta.target}"}, false},
		{"parameterized, dispatched", Request{Operation: Dispatch, Registered: true}, deployJob, map[string]string{"target": "x"}, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plugin := &submissiontest.Plugin{Hooks: both, Patch: `[{"op": "add", "path": "/routing", "value": {}}]`}

			res, diags, err := pluginsOf(t, nil, served(t, "a", plugin)).Submit(t.Context(), tc.req, loaded(t, tc.source, tc.meta))
			if err != nil || diags.HasErrors() {
				t.Fatalf("Submit() = %v, %s", err, diags.Error())
			}

			if mutated := len(plugin.Requests(mutate)) == 1; mutated != tc.mutated || (len(res.Patches) == 1) != tc.mutated {
				t.Errorf("mutated = %t with patches %+v, want %t", mutated, res.Patches, tc.mutated)
			}

			if len(plugin.Requests(validate)) != 1 {
				t.Errorf("validated %d times, want once", len(plugin.Requests(validate)))
			}
		})
	}
}

// A plugin listing operations is called for those alone, one listing none
// for every one, and one that names a hook the server does not know has it
// ignored.
func TestSubmit_Operations(t *testing.T) {
	dispatchOnly := &submissiontest.Plugin{Hooks: both, Operations: []jobpluginv1.Operation{Dispatch}}
	unknown := &submissiontest.Plugin{Hooks: []jobpluginv1.Hook{validate, jobpluginv1.Hook(9)}}

	p := pluginsOf(t, nil, served(t, "dispatch-only", dispatchOnly), served(t, "unknown", unknown))

	if _, diags, err := p.Submit(t.Context(), register, loaded(t, buildJob, nil)); err != nil || diags.HasErrors() {
		t.Fatalf("Submit() = %v, %s", err, diags.Error())
	}

	if len(dispatchOnly.Requests(mutate))+len(dispatchOnly.Requests(validate)) != 0 {
		t.Error("a plugin asking for dispatch alone was called at register")
	}

	if len(unknown.Requests(validate)) != 1 {
		t.Errorf("a plugin also naming an unknown hook validated %d times, want once", len(unknown.Requests(validate)))
	}
}

// A change that renames the job, moves it to another namespace, or makes a
// job a job file would be refused for is refused under the plugin's name,
// whatever its policy.
func TestSubmit_RefusesChanges(t *testing.T) {
	cases := map[string]struct{ patch, want string }{
		"renamed":   {`[{"op": "replace", "path": "/name", "value": "other"}]`, `Job plugin "a" moved the job`},
		"moved":     {`[{"op": "add", "path": "/namespace", "value": "ops"}]`, `Job plugin "a" moved the job`},
		"not a job": {`[{"op": "replace", "path": "/task/0/driver", "value": "teleport"}]`, `Job plugin "a" changed the job: Unknown driver`},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			block := served(t, "a", &submissiontest.Plugin{Hooks: both, Patch: tc.patch})
			block.FailurePolicy = config.FailurePolicyIgnore

			_, diags, err := pluginsOf(t, nil, block).Submit(t.Context(), register, loaded(t, buildJob, nil))
			if err != nil || !strings.Contains(diags.Error(), tc.want) {
				t.Errorf("Submit() = %v, %q; want diagnostics containing %q", err, diags.Error(), tc.want)
			}
		})
	}
}

// -------------------------------------------------------------------------
// VALIDATE
// -------------------------------------------------------------------------

// Every plugin is asked, so a refusal lists each one's violations under its
// name with its code, and each refusal is counted.
func TestSubmit_ValidatorsAllAsked(t *testing.T) {
	tel := telemetry.Of(slog.New(slog.DiscardHandler), nil)
	images := &submissiontest.Plugin{Hooks: []jobpluginv1.Hook{validate},
		Violations: []*jobpluginv1.Violation{{Code: "mirror", Message: "Images come from the mirror"}}}
	cost := &submissiontest.Plugin{Hooks: []jobpluginv1.Hook{validate},
		Violations: []*jobpluginv1.Violation{{Message: "Jobs here cost nothing"}}}

	p := pluginsOf(t, tel, served(t, "images", images), served(t, "cost", cost))

	_, diags, err := p.Submit(t.Context(), register, loaded(t, buildJob, nil))
	if err != nil || len(diags) != 2 {
		t.Fatalf("Submit() = %v, %q; want two refusals", err, diags.Error())
	}

	want := [][2]string{
		{`Refused by job plugin "images": Images come from the mirror`, "The plugin's code for this refusal is mirror."},
		{`Refused by job plugin "cost": Jobs here cost nothing`, ""},
	}

	for i, d := range diags {
		if d.Summary != want[i][0] || d.Detail != want[i][1] {
			t.Errorf("refusal %d = %q, %q; want %q, %q", i, d.Summary, d.Detail, want[i][0], want[i][1])
		}
	}

	if got := testutil.ToFloat64(tel.Metrics.JobPlugins.Refusals.WithLabelValues("cost")); got != 1 {
		t.Errorf("refusals counted for cost = %v, want 1", got)
	}
}

// A plugin that skips the job's namespace is never called, and nil Plugins
// pass the job through unchanged.
func TestSubmit_SkipsNamespaces(t *testing.T) {
	plugin := &submissiontest.Plugin{Hooks: both}
	block := served(t, "a", plugin)
	block.SkipNamespaces = []string{"ops"}

	j := loaded(t, buildJob, nil)

	for _, p := range []*Plugins{pluginsOf(t, nil, block), nil} {
		res, diags, err := p.Submit(t.Context(), Request{Operation: Plan, Namespace: "ops"}, j)
		if err != nil || diags.HasErrors() || res.Job != j {
			t.Errorf("Submit() = %+v, %v, %s; want the job unchanged", res, err, diags.Error())
		}
	}

	if plugin.Describes() != 0 {
		t.Error("a plugin skipping ops was called")
	}
}

// -------------------------------------------------------------------------
// FAILURES
// -------------------------------------------------------------------------

// failure is a plugin that gets no usable answer, and the call that fails.
type failure struct {
	block config.JobPluginBlock
	call  string
}

// failures are plugins that fail the call, answer with what is not a patch
// or one that does not apply, do not answer in time, or cannot be reached,
// each served until the test ends.
func failures(t *testing.T) map[string]failure {
	t.Helper()

	gone, stop := submissiontest.Serve(t, &submissiontest.Plugin{})
	stop()

	plugins := map[string]*submissiontest.Plugin{
		"failed":         {Hooks: both, Err: status.Error(codes.Internal, "engine down")},
		"not a patch":    {Hooks: both, Patch: `{"op": "add"}`},
		"does not apply": {Hooks: both, Patch: `[{"op": "remove", "path": "/routing"}]`},
		"too slow":       {Hooks: both, Delay: time.Second},
	}

	out := map[string]failure{"cannot be found": {config.JobPluginBlock{Address: gone}, callDescribe}}

	for name, plugin := range plugins {
		addr, _ := submissiontest.Serve(t, plugin)
		out[name] = failure{config.JobPluginBlock{Address: addr}, callMutate}
	}

	for name, f := range out {
		f.block.Name, f.block.Timeout = "a", new(job.Duration("200ms"))
		out[name] = f
	}

	return out
}

// A plugin that gets no usable answer fails the submission under the fail
// policy, and the failed call is counted.
func TestSubmit_FailPolicy(t *testing.T) {
	for name, f := range failures(t) {
		t.Run(name, func(t *testing.T) {
			tel := telemetry.Of(slog.New(slog.DiscardHandler), nil)

			_, _, err := pluginsOf(t, tel, f.block).Submit(t.Context(), register, loaded(t, buildJob, nil))
			if want := `job plugin "a" got no usable answer to its ` + f.call + ` call`; err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("Submit() = %v, want %q", err, want)
			}

			if got := testutil.ToFloat64(tel.Metrics.JobPlugins.CallErrors.WithLabelValues("a", f.call)); got != 1 {
				t.Errorf("%s call errors counted = %v, want 1", f.call, got)
			}
		})
	}
}

// A plugin that gets no usable answer under the ignore policy is skipped,
// with a warning logged and answered, never half its answer applied.
func TestSubmit_IgnorePolicy(t *testing.T) {
	for name, f := range failures(t) {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer

			f.block.FailurePolicy = config.FailurePolicyIgnore
			j := loaded(t, buildJob, nil)

			res, diags, err := pluginsOf(t, telemetry.Of(slog.New(slog.NewTextHandler(&logs, nil)), nil), f.block).
				Submit(t.Context(), register, j)
			if err != nil || diags.HasErrors() || res.Job != j || len(res.Patches) != 0 {
				t.Fatalf("Submit() = %+v, %v, %s; want the job unchanged", res, err, diags.Error())
			}

			if len(res.Warnings) == 0 || !strings.HasPrefix(res.Warnings[0], `Job plugin "a" was skipped`) {
				t.Errorf("Warnings = %q, want the plugin skipped", res.Warnings)
			}

			if !strings.Contains(logs.String(), "job plugin skipped") {
				t.Errorf("logs = %s, want the plugin skipped", logs.String())
			}
		})
	}
}

// -------------------------------------------------------------------------
// SECRETS
// -------------------------------------------------------------------------

// fetchJob reads a secret the store plugin fetches, sending it the region.
const fetchJob = `
job "build" {
  meta {
    region = "us-east"
  }

  task "compile" {
    driver = "container"

    config {
      image = "golang:1.27"
    }

    env {
      TOKEN = "${secret.registry.token}"
    }

    secret "registry" {
      provider = "store"
      path     = "ci/registry"

      env {
        REGION = "${meta.region}"
      }
    }
  }
}
`

// fetching is a plugin taking only the fetch hook, holding a token at
// ci/registry.
func fetching() *submissiontest.Plugin {
	return &submissiontest.Plugin{
		Hooks:   []jobpluginv1.Hook{jobpluginv1.Hook_HOOK_FETCH},
		Secrets: map[string]map[string]string{"ci/registry": {"token": "t0ken"}},
	}
}

// A secret's provider must be a declared plugin taking the fetch hook, in
// every namespace, even one the plugin's hooks skip; one that does not
// describe itself fails the submission whatever its policy.
func TestSubmit_SecretProviders(t *testing.T) {
	gone, stop := submissiontest.Serve(t, &submissiontest.Plugin{})
	stop()

	skipping := served(t, "store", fetching())
	skipping.SkipNamespaces = []string{job.DefaultNamespace}

	tests := map[string]struct {
		blocks []config.JobPluginBlock
		diag   string
		err    string
	}{
		"fetches":         {blocks: []config.JobPluginBlock{served(t, "store", fetching())}},
		"skips namespace": {blocks: []config.JobPluginBlock{skipping}},
		"no plugins":      {diag: "Unknown secret provider"},
		"another plugin":  {blocks: []config.JobPluginBlock{served(t, "other", fetching())}, diag: "Unknown secret provider"},
		"no fetch hook": {
			blocks: []config.JobPluginBlock{served(t, "store", &submissiontest.Plugin{Hooks: both})},
			diag:   `names job plugin "store", which does not take the fetch hook`,
		},
		"cannot be found": {
			blocks: []config.JobPluginBlock{{Name: "store", Address: gone, FailurePolicy: config.FailurePolicyIgnore}},
			err:    `job plugin "store", the provider of secret "registry", did not describe itself`,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			tel := telemetry.Of(slog.New(slog.DiscardHandler), nil)

			var p *Plugins
			if tt.blocks != nil {
				p = pluginsOf(t, tel, tt.blocks...)
			}

			_, diags, err := p.Submit(t.Context(), register, loaded(t, fetchJob, nil))
			checkSubmitted(t, diags, err, tt.diag, tt.err)
		})
	}
}

// checkSubmitted fails t unless Submit's answer is the error holding wantErr,
// else the diagnostics holding wantDiag, else the job accepted.
func checkSubmitted(t *testing.T, diags hcl.Diagnostics, err error, wantDiag, wantErr string) {
	t.Helper()

	switch {
	case wantErr != "":
		if err == nil || !strings.Contains(err.Error(), wantErr) {
			t.Errorf("Submit() = %v, want %q", err, wantErr)
		}
	case wantDiag != "":
		if err != nil || !strings.Contains(diags.Error(), wantDiag) {
			t.Errorf("Submit() = %s, %v; want %q", diags.Error(), err, wantDiag)
		}
	case err != nil || diags.HasErrors():
		t.Errorf("Submit() = %s, %v; want the job accepted", diags.Error(), err)
	}
}

// A fetch sends the plugin the workload, the path and the env, and answers
// with its values.
func TestFetch(t *testing.T) {
	plugin := fetching()
	p := pluginsOf(t, telemetry.Of(slog.New(slog.DiscardHandler), nil), served(t, "store", plugin))

	w := identity.Workload{Namespace: "ci", Job: "build", Task: "compile", Execution: "e1"}

	values, err := p.Fetch(t.Context(), "store", w, "ci/registry", map[string]string{"REGION": "us-east"})
	if err != nil || values["token"] != "t0ken" {
		t.Fatalf("Fetch() = %v, %v; want the token", values, err)
	}

	want := &jobpluginv1.FetchRequest{
		Namespace: "ci", Job: "build", Task: "compile", Execution: "e1", Path: "ci/registry",
		Env: map[string]string{"REGION": "us-east"},
	}

	if sent := plugin.Fetched(); len(sent) != 1 || !proto.Equal(sent[0], want) {
		t.Errorf("Fetched() = %v, want %v", sent, want)
	}
}

// A fetch fails, under any policy, for a plugin that is not declared, does not
// take the fetch hook, cannot be reached, fails, or answers with more than
// maxFetchBytes; a plugin's error is redacted of the values it was sent, then
// shortened, and the failed call is counted.
func TestFetch_Failures(t *testing.T) {
	gone, stop := submissiontest.Serve(t, &submissiontest.Plugin{})
	stop()

	refusing := fetching()
	refusing.Err = status.Error(codes.PermissionDenied, "no reading ci/registry with hunter22 "+strings.Repeat("x", 400))

	large := fetching()
	large.Secrets["ci/registry"]["token"] = strings.Repeat("x", maxFetchBytes)

	tests := map[string]struct {
		block config.JobPluginBlock
		want  string
	}{
		"not declared":    {block: served(t, "other", fetching()), want: `no job plugin is named "store"`},
		"no fetch hook":   {block: served(t, "store", &submissiontest.Plugin{Hooks: both}), want: "does not take the fetch hook"},
		"cannot be found": {block: config.JobPluginBlock{Name: "store", Address: gone}, want: "did not describe itself"},
		"refused":         {block: served(t, "store", refusing), want: "PermissionDenied: no reading ci/registry with [redacted] xxx"},
		"too large":       {block: served(t, "store", large), want: "ResourceExhausted"},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			tel := telemetry.Of(slog.New(slog.DiscardHandler), nil)

			tt.block.FailurePolicy = config.FailurePolicyIgnore
			p := pluginsOf(t, tel, tt.block)

			_, err := p.Fetch(t.Context(), "store", identity.Workload{}, "ci/registry", map[string]string{"KEY": "hunter22"})
			if err == nil || !strings.Contains(err.Error(), tt.want) || strings.Contains(err.Error(), "hunter22") {
				t.Fatalf("Fetch() = %v, want %q and no value", err, tt.want)
			}

			if len(err.Error()) > maxFetchError+100 {
				t.Errorf("Fetch() error is %d bytes, want the plugin's cut to %d", len(err.Error()), maxFetchError)
			}

			if name == "refused" {
				if got := testutil.ToFloat64(tel.Metrics.JobPlugins.CallErrors.WithLabelValues("store", callFetch)); got != 1 {
					t.Errorf("fetch call errors counted = %v, want 1", got)
				}
			}
		})
	}
}

// -------------------------------------------------------------------------
// DESCRIBING
// -------------------------------------------------------------------------

// A plugin describes itself once per connection: again after its connection
// ends, so a plugin restarted with other hooks is called for those.
func TestSubmit_DescribedPerConnection(t *testing.T) {
	validator := &submissiontest.Plugin{Hooks: []jobpluginv1.Hook{validate}}
	addr, stop := submissiontest.Serve(t, validator)

	p := pluginsOf(t, nil, config.JobPluginBlock{Name: "a", Address: addr})

	for range 2 {
		if _, diags, err := p.Submit(t.Context(), register, loaded(t, buildJob, nil)); err != nil || diags.HasErrors() {
			t.Fatalf("Submit() = %v, %s", err, diags.Error())
		}
	}

	if validator.Describes() != 1 || len(validator.Requests(validate)) != 2 {
		t.Fatalf("described %d times and validated %d, want once and twice",
			validator.Describes(), len(validator.Requests(validate)))
	}

	stop()
	testkit.Eventually(t, 5*time.Second, "the connection to end with its server", func() bool {
		return p.plugins[0].conn.GetState() != connectivity.Ready
	})

	mutator := &submissiontest.Plugin{Hooks: []jobpluginv1.Hook{mutate}}
	submissiontest.ServeAt(t, addr, mutator)

	testkit.Eventually(t, 5*time.Second, "the restarted plugin to be described", func() bool {
		_, _, _ = p.Submit(t.Context(), register, loaded(t, buildJob, nil))

		return mutator.Describes() > 0
	})

	if len(mutator.Requests(validate)) != 0 {
		t.Errorf("the restarted plugin was called for %d validations, want its own hook alone",
			len(mutator.Requests(validate)))
	}
}

// -------------------------------------------------------------------------
// TLS
// -------------------------------------------------------------------------

// A plugin that requires a client certificate is called with the one the
// tls block names, and a tls block that cannot be read fails New.
func TestNew_MutualTLS(t *testing.T) {
	ca := tlstest.NewCA(t)
	serverCert, serverKey := ca.Server(t)
	clientCert, clientKey := ca.Client(t, "vagabond")

	serverTLS, _, err := tlsconfig.Server(serverCert, serverKey, ca.File, tls.RequireAndVerifyClientCert)
	if err != nil {
		t.Fatalf("tlsconfig.Server() = %v", err)
	}

	plugin := &submissiontest.Plugin{Hooks: []jobpluginv1.Hook{validate}}
	addr, _ := submissiontest.Serve(t, plugin, grpc.Creds(credentials.NewTLS(serverTLS)))

	block := config.JobPluginBlock{Name: "a", Address: addr,
		TLS: &config.TLSBlock{Cert: clientCert, Key: clientKey, CA: ca.File}}

	p, pairs, err := New([]config.JobPluginBlock{block}, nil)
	if err != nil || len(pairs) != 1 || pairs[0].Name() != "vagabond" {
		t.Fatalf("New() = %v, pairs %v; want the vagabond certificate", err, pairs)
	}

	t.Cleanup(func() { _ = p.Close() })

	if _, diags, err := p.Submit(t.Context(), register, loaded(t, buildJob, nil)); err != nil || diags.HasErrors() {
		t.Errorf("Submit() = %v, %s", err, diags.Error())
	}

	if len(plugin.Requests(validate)) != 1 {
		t.Error("the plugin was not called over mutual TLS")
	}

	block.TLS.CA = filepath.Join(t.TempDir(), "missing.pem")
	if _, _, err := New([]config.JobPluginBlock{block}, nil); err == nil || !strings.Contains(err.Error(), `job plugin "a" tls`) {
		t.Errorf("New(missing CA) = %v, want the plugin's tls error", err)
	}
}
