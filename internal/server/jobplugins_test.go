// -------------------------------------------------------------------------------
// Job Plugin Route Tests
//
// Author: Alex Freidah
//
// The routes as a job plugin sees them, over real gRPC: register keeping the
// source as sent with the plugin's patch, which every launch applies again; a
// parameterized job changed at each dispatch, plan and run instead; warnings
// answered; a refusal answered as an invalid job; a plugin that is down
// answered as unavailable; and a periodic launch that calls no plugin.
// -------------------------------------------------------------------------------

package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/afreidah/vagabond/internal/api"
	"github.com/afreidah/vagabond/internal/config"
	"github.com/afreidah/vagabond/internal/jobs"
	"github.com/afreidah/vagabond/internal/state/memory"
	"github.com/afreidah/vagabond/internal/submission"
	"github.com/afreidah/vagabond/internal/submission/submissiontest"
	jobpluginv1 "github.com/afreidah/vagabond/jobplugin/v1"
)

// -------------------------------------------------------------------------
// FIXTURES
// -------------------------------------------------------------------------

// greetJob takes no metadata, so a plugin changes it when it is registered.
const greetJob = `
job "greet" {
  type = "batch"

  routing {
    providers = ["fn"]
  }

  task "greet" {
    driver = "function"

    config {
      function = "hello"
    }
  }
}
`

// wave renames a job's first task.
const wave = `[{"op": "replace", "path": "/task/0/name", "value": "wave"}]`

// The hooks a plugin takes.
var (
	mutate   = jobpluginv1.Hook_HOOK_MUTATE
	validate = jobpluginv1.Hook_HOOK_VALIDATE
)

// renamer takes both hooks, renaming a job's first task and warning that it
// checked it.
func renamer() *submissiontest.Plugin {
	return &submissiontest.Plugin{Hooks: []jobpluginv1.Hook{mutate, validate}, Patch: wave, Warnings: []string{"checked"}}
}

// pluginsAt connects to blocks until the test ends.
func pluginsAt(t *testing.T, blocks ...config.JobPluginBlock) *submission.Plugins {
	t.Helper()

	p, _, err := submission.New(blocks, nil)
	if err != nil {
		t.Fatalf("submission.New() = %v", err)
	}

	t.Cleanup(func() { _ = p.Close() })

	return p
}

// withPlugin passes the server's jobs through plugin, served as name.
func withPlugin(t *testing.T, name string, plugin *submissiontest.Plugin) Option {
	t.Helper()

	addr, _ := submissiontest.Serve(t, plugin)

	return WithPlugins(pluginsAt(t, config.JobPluginBlock{Name: name, Address: addr}))
}

// -------------------------------------------------------------------------
// CHANGED JOBS
// -------------------------------------------------------------------------

// Register keeps the source as sent with the plugin's patch, registering it
// again changes nothing, and a dispatch runs the job as the patch left it
// without sending it to the mutate hook again.
func TestJobPlugins_RegisterKeepsThePatch(t *testing.T) {
	plugin := renamer()
	h := loggedHarness(t, nil, withPlugin(t, "rename", plugin))

	for _, wantChanged := range []bool{true, false} {
		var resp api.RegisterResponse
		if status := h.call(t, http.MethodPost, "/v1/jobs", api.RegisterRequest{Source: greetJob}, &resp); status != http.StatusOK ||
			resp.Version != 1 || resp.Changed != wantChanged {
			t.Fatalf("register: status %d, %+v; want version 1, changed %t", status, resp, wantChanged)
		}

		if len(resp.Warnings) == 0 || resp.Warnings[0] != `Job plugin "rename": checked` {
			t.Errorf("register warnings = %q, want the plugin's", resp.Warnings)
		}
	}

	var stored api.JobVersion
	if h.call(t, http.MethodGet, "/v1/job/greet/source", nil, &stored); stored.Source != greetJob {
		t.Errorf("stored source = %q, want the source as sent", stored.Source)
	}

	var started api.DispatchResponse
	h.call(t, http.MethodPost, "/v1/job/greet/dispatch", api.DispatchRequest{}, &started)

	if exec := h.awaitExecution(t, started.DispatchID, "succeeded"); exec.Task != "wave" {
		t.Errorf("the dispatch ran task %q, want the plugin's wave", exec.Task)
	}

	if len(started.Warnings) == 0 {
		t.Error("the dispatch answered without the plugin's warnings")
	}

	if got := len(plugin.Requests(mutate)); got != 2 {
		t.Errorf("mutate calls = %d, want 2, the registers' alone", got)
	}
}

// A parameterized job is validated at register with its metadata unfilled,
// and each dispatch, plan and run is sent to the mutate hook with it filled,
// running the job as the plugin changed it.
func TestJobPlugins_ParameterizedChangedAtDispatch(t *testing.T) {
	plugin := renamer()
	h := loggedHarness(t, nil, withPlugin(t, "rename", plugin))
	meta := map[string]string{"version": "2"}

	h.call(t, http.MethodPost, "/v1/jobs", api.RegisterRequest{Source: helloJob}, nil)

	var started api.DispatchResponse
	h.call(t, http.MethodPost, "/v1/job/hello/dispatch", api.DispatchRequest{Meta: meta}, &started)

	if exec := h.awaitExecution(t, started.DispatchID, "succeeded"); exec.Task != "wave" {
		t.Errorf("the dispatch ran task %q, want the plugin's wave", exec.Task)
	}

	var plan api.Plan
	if h.call(t, http.MethodPost, "/v1/jobs/plan", api.PlanRequest{Name: "hello", Meta: meta}, &plan); len(plan.Warnings) == 0 {
		t.Error("the plan answered without the plugin's warnings")
	}

	h.call(t, http.MethodPost, "/v1/jobs/run", api.RunRequest{Source: helloJob, Meta: meta}, nil)

	want := []submission.Operation{submission.Dispatch, submission.Plan, submission.Run}

	mutated := plugin.Requests(mutate)
	if len(mutated) != len(want) {
		t.Fatalf("mutate calls = %d, want %d: none at register", len(mutated), len(want))
	}

	for i, req := range mutated {
		var d jobs.Document
		if err := json.Unmarshal(req.GetJob(), &d); err != nil || req.GetOperation() != want[i] || d.Meta["version"] != "2" {
			t.Errorf("mutate call %d was %s with version %q, %v; want %s with 2", i, req.GetOperation(), d.Meta["version"], err, want[i])
		}
	}

	if len(plugin.Requests(validate)) != 4 {
		t.Errorf("validate calls = %d, want one for each submission", len(plugin.Requests(validate)))
	}
}

// -------------------------------------------------------------------------
// REFUSALS
// -------------------------------------------------------------------------

// A job a plugin refuses is an invalid job carrying the plugin's reasons,
// and nothing is stored.
func TestJobPlugins_RefusedJobIsNotStored(t *testing.T) {
	policy := &submissiontest.Plugin{Hooks: []jobpluginv1.Hook{validate},
		Violations: []*jobpluginv1.Violation{{Code: "mirror", Message: "Images come from the mirror"}}}
	h := loggedHarness(t, nil, withPlugin(t, "policy", policy))

	var resp api.Error
	if status := h.call(t, http.MethodPost, "/v1/jobs", api.RegisterRequest{Source: sleepyJob}, &resp); status != http.StatusBadRequest ||
		len(resp.Diagnostics) != 1 || resp.Diagnostics[0].Summary != `Refused by job plugin "policy": Images come from the mirror` {
		t.Errorf("register: status %d, %+v; want 400 with the plugin's refusal", status, resp)
	}

	if _, err := h.jobs.Job(t.Context(), "default", "sleepy"); err == nil {
		t.Error("a refused job was stored")
	}
}

// A plugin that cannot be reached under the fail policy makes every
// submission unavailable, naming the plugin.
func TestJobPlugins_PluginDownIsUnavailable(t *testing.T) {
	gone, stop := submissiontest.Serve(t, &submissiontest.Plugin{})
	stop()

	h := loggedHarness(t, nil, WithPlugins(pluginsAt(t, config.JobPluginBlock{Name: "policy", Address: gone})))

	var resp api.Error
	if status := h.call(t, http.MethodPost, "/v1/jobs", api.RegisterRequest{Source: sleepyJob}, &resp); status != http.StatusServiceUnavailable ||
		!strings.Contains(resp.Error, `job plugin "policy"`) {
		t.Errorf("register: status %d, %+v; want 503 naming the plugin", status, resp)
	}
}

// -------------------------------------------------------------------------
// LAUNCHES
// -------------------------------------------------------------------------

// registerPatched stores source in store as job name's version with one
// patch, ops, made by plugin rename.
func registerPatched(t *testing.T, store serverJobs, name, source, ops string) {
	t.Helper()

	parsed, diags := jobs.ForRegister("job", []byte(source))
	if diags.HasErrors() {
		t.Fatalf("loading the job: %s", diags.Error())
	}

	patches := []jobs.Patch{{Plugin: "rename", Ops: json.RawMessage(ops)}}

	if _, _, err := store.Register(t.Context(), "default", name, []byte(source), patches, &parsed.Spec.Jobs[0], registeredAt); err != nil {
		t.Fatalf("Register(%s) = %v", name, err)
	}
}

// A periodic launch applies the patches its version kept and calls no
// plugin.
func TestJobPlugins_LaunchAppliesKeptPatches(t *testing.T) {
	store := memory.NewJobs()
	registerPatched(t, store, "minutely", minutelyJob, wave)

	plugin := renamer()
	s, log := periodicServer(t, store, memory.NewExecutions(), "server:a", registeredAt.Add(90*time.Second))
	withPlugin(t, "rename", plugin)(s)

	pass(t, s)

	if got := log.count("periodic launch"); got != 1 {
		t.Errorf("launches = %d, want 1", got)
	}

	if plugin.Describes() != 0 {
		t.Error("a periodic launch called the plugin")
	}
}

// A version whose kept patch no longer applies is refused, naming the plugin
// that made it, until the job is registered again.
func TestJobPlugins_StalePatchIsRefused(t *testing.T) {
	h := loggedHarness(t, nil)
	registerPatched(t, h.jobs, "greet", greetJob, `[{"op": "remove", "path": "/meta"}]`)

	var resp api.Error
	if status := h.call(t, http.MethodPost, "/v1/job/greet/dispatch", api.DispatchRequest{}, &resp); status != http.StatusBadRequest ||
		len(resp.Diagnostics) != 1 || resp.Diagnostics[0].Summary != `Job plugin "rename"'s change no longer applies` {
		t.Errorf("dispatch: status %d, %+v; want 400 naming the plugin", status, resp)
	}
}
