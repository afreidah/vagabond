// -------------------------------------------------------------------------------
// Server Tests
//
// Author: Alex Freidah
//
// The API end to end over httptest, against fake providers, the memory ledger
// and the memory stores. The Postgres stores are covered by the integration
// suite.
// -------------------------------------------------------------------------------

package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/afreidah/vagabond/internal/api"
	"github.com/afreidah/vagabond/internal/config"
	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/ledger"
	"github.com/afreidah/vagabond/internal/plugin"
	"github.com/afreidah/vagabond/internal/registry"
	"github.com/afreidah/vagabond/internal/state"
	"github.com/afreidah/vagabond/internal/state/memory"
	"github.com/afreidah/vagabond/internal/telemetry"
	"github.com/afreidah/vagabond/internal/testkit"
)

// -------------------------------------------------------------------------
// FIXTURES
// -------------------------------------------------------------------------

// testConfig is one provider that answers inside Submit and one that runs
// until cancelled, so both a finished run and a cancel can be observed. Only
// the second has meta, so a listing shows it where it was given.
const testConfig = `
provider "fn" { type = "fake-function" }

provider "box" {
  type = "fake-container"

  meta {
    groups = "free,eu"
  }
}
`

// helloJob is a parameterized function job routed to the synchronous provider.
const helloJob = `
job "hello" {
  type = "batch"

  parameterized {
    meta "version" {}
  }

  routing {
    providers = ["fn"]
  }

  task "greet" {
    driver = "function"

    config {
      function = "hello-${meta.version}"
    }
  }
}
`

// sleepyJob runs on the container provider, which never finishes on its own.
const sleepyJob = `
job "sleepy" {
  type = "batch"

  routing {
    providers = ["box"]
  }

  task "wait" {
    driver = "container"

    config {
      image = "alpine:3.20"
    }
  }
}
`

// taggedJob takes its image tag from a dispatch, else from its meta block.
const taggedJob = `
job "tagged" {
  type = "batch"

  meta {
    tag = "3.20"
  }

  parameterized {
    meta "tag" { optional = true }
  }

  routing {
    providers = ["box"]
  }

  task "wait" {
    driver = "container"

    config {
      image = "alpine:${meta.tag}"
    }
  }
}
`

// harness is a server under test, the stores behind it, and its container
// provider, which a test moves runs along on. A token set is sent on every
// request.
type harness struct {
	url        string
	jobs       *memory.Jobs
	executions *memory.Executions
	box        *plugin.FakeContainerProvider
	token      string
}

// as is a copy of the harness sending secret as its API token.
func (h *harness) as(secret string) *harness {
	sender := *h
	sender.token = secret

	return &sender
}

// send is req carrying the harness's token, when it has one.
func (h *harness) send(req *http.Request) (*http.Response, error) {
	if h.token != "" {
		req.Header.Set(api.TokenHeader, h.token)
	}

	return http.DefaultClient.Do(req)
}

// fixtures is the registry and ledger configured from testConfig, the two fake
// providers most tests run on.
func fixtures(t *testing.T) (*registry.Registry, *ledger.Ledger) {
	t.Helper()

	return configured(t, testConfig)
}

// configured builds the registry from source with opts, refreshed, and an
// empty memory ledger over it.
func configured(t *testing.T, source string, opts ...registry.Option) (*registry.Registry, *ledger.Ledger) {
	t.Helper()

	ctx := context.Background()

	cfg, diags := config.Load("test.hcl", []byte(source))
	if diags.HasErrors() {
		t.Fatalf("config: %s", diags.Error())
	}

	reg, diags := registry.New(ctx, cfg, opts...)
	if diags.HasErrors() {
		t.Fatalf("registry: %s", diags.Error())
	}

	if err := reg.Refresh(ctx); err != nil {
		t.Fatalf("Refresh() = %v", err)
	}

	led, err := ledger.New(ctx, reg.Budgets(), ledger.NewMemory(nil))
	if err != nil {
		t.Fatalf("ledger: %v", err)
	}

	return reg, led
}

// newHarness starts a server over the fixtures and returns its URL.
func newHarness(t *testing.T) *harness {
	t.Helper()

	return loggedHarness(t, nil)
}

// jsonTelemetry logs JSON lines to out and keeps its spans in spans, when
// spans is not nil.
func jsonTelemetry(out io.Writer, spans *tracetest.SpanRecorder) *telemetry.Telemetry {
	var provider trace.TracerProvider
	if spans != nil {
		provider = sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
	}

	return telemetry.Of(telemetry.NewLogger(out, telemetry.Options{JSON: true}), provider)
}

// loggedHarness is newHarness with the server logging, tracing and counting
// through tel, built with opts.
func loggedHarness(t *testing.T, tel *telemetry.Telemetry, opts ...Option) *harness {
	t.Helper()

	reg, led := fixtures(t)
	stores := memoryStores()

	s := New(reg, led, stores, tel, opts...)
	s.followPoll = 10 * time.Millisecond
	s.heartbeat = 50 * time.Millisecond

	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)

	box, _ := reg.Provider("box")

	return &harness{
		url: srv.URL, jobs: stores.Jobs.(*memory.Jobs), executions: stores.Executions.(*memory.Executions),
		box: box.(*plugin.FakeContainerProvider),
	}
}

// memoryStores is a fresh in-memory store for each of a server's stores,
// sharing one event log, for a test to replace the one it fakes.
func memoryStores() *Stores {
	mem := memory.NewStores()

	return &Stores{
		Executions: mem.Executions, Jobs: mem.Jobs, Disabled: mem.Disabled, Deployments: mem.Deployments,
		Events: mem.Events, SigningKeys: mem.SigningKeys,
	}
}

// openLogs requests an execution's output with query and returns the status
// and the body, which is closed when the test ends.
func (h *harness) openLogs(t *testing.T, id, query string) (int, *bufio.Reader) {
	t.Helper()

	return h.open(t, "/v1/execution/"+id+"/logs?"+query)
}

// open requests a streamed response at path and returns the status and the
// body, which is closed when the test ends.
func (h *harness) open(t *testing.T, path string) (int, *bufio.Reader) {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, h.url+path, nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}

	resp, err := h.send(req)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}

	t.Cleanup(func() { _ = resp.Body.Close() })

	return resp.StatusCode, bufio.NewReader(resp.Body)
}

// readLogs reads the rest of a logs body.
func readLogs(t *testing.T, body io.Reader) string {
	t.Helper()

	logs, err := io.ReadAll(body)
	if err != nil {
		t.Fatalf("reading logs: %v", err)
	}

	return string(logs)
}

// call sends body as JSON and decodes the response into out, returning the
// status.
func (h *harness) call(t *testing.T, method, path string, body, out any) int {
	t.Helper()

	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encoding: %v", err)
		}
	}

	req, err := http.NewRequestWithContext(t.Context(), method, h.url+path, &buf)
	if err != nil {
		t.Fatalf("request: %v", err)
	}

	resp, err := h.send(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()

	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatalf("decoding %s %s: %v", method, path, err)
		}
	}

	return resp.StatusCode
}

// awaitExecution polls a dispatch until its first execution reaches state.
func (h *harness) awaitExecution(t *testing.T, dispatch, state string) api.Execution {
	t.Helper()

	var d api.Dispatch

	testkit.Eventually(t, 5*time.Second, "dispatch "+dispatch+" to reach "+state, func() bool {
		h.call(t, http.MethodGet, "/v1/dispatch/"+dispatch, nil, &d)

		return len(d.Executions) > 0 && d.Executions[0].State == state
	})

	return d.Executions[0]
}

// -------------------------------------------------------------------------
// JOBS
// -------------------------------------------------------------------------

// Registering validates the job, stores it in the requested namespace, and
// answers with the version.
func TestRegister(t *testing.T) {
	h := newHarness(t)

	var resp api.RegisterResponse

	if status := h.call(t, http.MethodPost, "/v1/jobs", api.RegisterRequest{Source: helloJob}, &resp); status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}

	if resp.Name != "hello" || resp.Version != 1 || !resp.Changed {
		t.Errorf("response = %+v", resp)
	}

	// The store holds the source as sent, with no schedule
	stored, err := h.jobs.Job(t.Context(), "default", "hello")
	if err != nil || stored.Version != 1 || stored.Periodic != nil {
		t.Fatalf("Job() = %+v, %v; want version 1 with no schedule", stored, err)
	}

	if v, err := h.jobs.Version(t.Context(), "default", "hello", 1); err != nil || string(v.Source) != helloJob {
		t.Errorf("Version(1) = %+v, %v; want the source as sent", v, err)
	}
}

// A job that does not validate is refused with its diagnostics, and nothing is
// stored.
func TestRegister_InvalidJob(t *testing.T) {
	h := newHarness(t)

	var resp api.Error

	status := h.call(t, http.MethodPost, "/v1/jobs", api.RegisterRequest{Source: `job "x" { type = "nonsense" }`}, &resp)

	if status != http.StatusBadRequest || len(resp.Diagnostics) == 0 {
		t.Errorf("status = %d, body = %+v; want 400 with diagnostics", status, resp)
	}
}

// A stopped job cannot be dispatched until it is registered again.
func TestDispatch_StoppedJob(t *testing.T) {
	h := newHarness(t)
	registerAt(t, h.jobs, helloJob, time.Now())

	if err := h.jobs.Stop(t.Context(), "default", "hello", time.Now()); err != nil {
		t.Fatalf("Stop() = %v", err)
	}

	status := h.call(t, http.MethodPost, "/v1/job/hello/dispatch", api.DispatchRequest{}, nil)

	if status != http.StatusConflict {
		t.Errorf("status = %d, want 409", status)
	}
}

// A purge answers with the job as it stood, after which the job is not found,
// and purging it again is a 404.
func TestStopJob_Purge(t *testing.T) {
	h := newHarness(t)
	registerAt(t, h.jobs, helloJob, time.Now())

	var purged api.Job
	if status := h.call(t, http.MethodDelete, "/v1/job/hello?purge=true", nil, &purged); status != http.StatusOK ||
		purged.Name != "hello" || purged.Stopped {
		t.Fatalf("purge: status %d, job %+v; want 200 with hello as it stood", status, purged)
	}

	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		if status := h.call(t, method, "/v1/job/hello?purge=true", nil, nil); status != http.StatusNotFound {
			t.Errorf("%s after a purge = %d, want 404", method, status)
		}
	}
}

// A job's source answers with the current version by default and any other
// by ?version=; a version or job that is not registered is a 404, and a
// version that is not a number a 400.
func TestJobSource(t *testing.T) {
	h := newHarness(t)
	second := strings.Replace(helloJob, "hello-", "hi-", 1)

	registerAt(t, h.jobs, helloJob, time.Now())
	registerAt(t, h.jobs, second, time.Now())

	for query, want := range map[string]api.JobVersion{
		"":           {Version: 2, Source: second},
		"?version=1": {Version: 1, Source: helloJob},
	} {
		var got api.JobVersion
		if status := h.call(t, http.MethodGet, "/v1/job/hello/source"+query, nil, &got); status != http.StatusOK ||
			got.Version != want.Version || got.Source != want.Source {
			t.Errorf("source%s: status %d, version %d; want 200 with version %d as registered",
				query, status, got.Version, want.Version)
		}
	}

	for path, want := range map[string]int{
		"/v1/job/hello/source?version=9":  http.StatusNotFound,
		"/v1/job/absent/source":           http.StatusNotFound,
		"/v1/job/hello/source?version=x":  http.StatusBadRequest,
		"/v1/job/hello/source?version=-1": http.StatusBadRequest,
	} {
		if status := h.call(t, http.MethodGet, path, nil, nil); status != want {
			t.Errorf("GET %s = %d, want %d", path, status, want)
		}
	}
}

// An unregistered job is a 404.
func TestDispatch_UnknownJob(t *testing.T) {
	h := newHarness(t)

	if status := h.call(t, http.MethodPost, "/v1/job/absent/dispatch", api.DispatchRequest{}, nil); status != http.StatusNotFound {
		t.Errorf("status = %d, want 404", status)
	}
}

// -------------------------------------------------------------------------
// DISPATCH
// -------------------------------------------------------------------------

// A dispatch answers at once with its ID, and its execution is readable by
// dispatch and by ID once it finishes.
func TestDispatch_RunsAndIsReadable(t *testing.T) {
	h := newHarness(t)
	registerAt(t, h.jobs, helloJob, time.Now())

	var started api.DispatchResponse

	req := api.DispatchRequest{Meta: map[string]string{"version": "1"}}
	if status := h.call(t, http.MethodPost, "/v1/job/hello/dispatch", req, &started); status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}

	exec := h.awaitExecution(t, started.DispatchID, "succeeded")

	if exec.JobVersion != 1 || exec.DispatchID != started.DispatchID || !exec.HasResult {
		t.Errorf("execution = %+v", exec)
	}

	var byID api.Execution

	if status := h.call(t, http.MethodGet, "/v1/execution/"+exec.ID, nil, &byID); status != http.StatusOK || byID.ID != exec.ID {
		t.Errorf("GET execution = %d, %+v", status, byID)
	}

	var d api.Dispatch

	if status := h.call(t, http.MethodGet, "/v1/dispatch/"+started.DispatchID, nil, &d); status != http.StatusOK || d.Meta["version"] != "1" {
		t.Errorf("GET dispatch = %d, %+v; want the metadata it was given", status, d)
	}
}

// Metadata the job does not declare is refused before anything runs.
func TestDispatch_UndeclaredMetadata(t *testing.T) {
	h := newHarness(t)
	registerAt(t, h.jobs, helloJob, time.Now())

	req := api.DispatchRequest{Meta: map[string]string{"version": "1", "branch": "main"}}

	if status := h.call(t, http.MethodPost, "/v1/job/hello/dispatch", req, nil); status != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", status)
	}
}

// A run of a job requiring a payload is refused without one, dispatched or run
// from its file, and a payload sent to a job that takes none is refused.
func TestDispatch_PayloadRefusals(t *testing.T) {
	h := newHarness(t)
	registerAt(t, h.jobs, patchJob, time.Now())

	tests := map[string]struct {
		path string
		body any
		want string
	}{
		"dispatched without one": {"/v1/job/patch/dispatch", api.DispatchRequest{}, `job "patch" requires a payload`},
		"run without one":        {"/v1/jobs/run", api.RunRequest{Source: patchJob}, `job "patch" requires a payload`},
		"sent to a job taking none": {
			"/v1/jobs/run", api.RunRequest{Source: poolJob, Payload: []byte("x")}, `Unexpected payload for job "local"`,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var resp api.Error

			status := h.call(t, http.MethodPost, tt.path, tt.body, &resp)
			if status != http.StatusBadRequest || !strings.Contains(fmt.Sprintf("%+v", resp), tt.want) {
				t.Errorf("status = %d, body = %+v; want 400 mentioning %q", status, resp, tt.want)
			}
		})
	}
}

// A dispatch leaving out an optional key runs with the meta block's value in
// its image, and records that value as the metadata it ran with.
func TestDispatch_MetaBlockStandsIn(t *testing.T) {
	h := newHarness(t)
	registerAt(t, h.jobs, taggedJob, time.Now())

	var started api.DispatchResponse

	if status := h.call(t, http.MethodPost, "/v1/job/tagged/dispatch", api.DispatchRequest{}, &started); status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}

	h.awaitExecution(t, started.DispatchID, "accepted")

	var d api.Dispatch

	if status := h.call(t, http.MethodGet, "/v1/dispatch/"+started.DispatchID, nil, &d); status != http.StatusOK || d.Meta["tag"] != "3.20" {
		t.Errorf("GET dispatch = %d, %+v; want the meta block's tag", status, d)
	}
}

// A job file runs without being registered.
func TestRun_FileRunsWithoutRegistering(t *testing.T) {
	h := newHarness(t)

	var started api.DispatchResponse

	req := api.RunRequest{Source: helloJob, Meta: map[string]string{"version": "1"}}
	if status := h.call(t, http.MethodPost, "/v1/jobs/run", req, &started); status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}

	if exec := h.awaitExecution(t, started.DispatchID, "succeeded"); exec.JobVersion != 0 {
		t.Errorf("JobVersion = %d, want 0 for a file", exec.JobVersion)
	}
}

// A server running as many dispatches as it allows refuses another run with
// a 503 and Retry-After, which no record of it follows, and takes one again
// once a run ends.
func TestRun_RefusedAtTheDispatchLimit(t *testing.T) {
	h := loggedHarness(t, nil, WithMaxDispatches(1))
	exec := h.startSleepy(t)

	body, _ := json.Marshal(api.RunRequest{Source: sleepyJob})

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, h.url+"/v1/jobs/run", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("request: %v", err)
	}

	resp, err := h.send(req)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}

	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Retry-After") != retryAfter {
		t.Errorf("status %d, Retry-After %q; want 503 and %s", resp.StatusCode, resp.Header.Get("Retry-After"), retryAfter)
	}

	if listed := h.dispatches(t, ""); len(listed) != 1 {
		t.Errorf("%d dispatches recorded, want only the one running", len(listed))
	}

	h.succeed(t, &exec)

	testkit.Eventually(t, 10*time.Second, "the limit to take a run again", func() bool {
		return h.call(t, http.MethodPost, "/v1/jobs/run", api.RunRequest{Source: sleepyJob}, nil) == http.StatusOK
	})
}

// A run nothing can take has no executions; its dispatch says it got no
// answer, and why.
func TestRun_RefusedRunIsVisible(t *testing.T) {
	h := newHarness(t)

	nowhere := strings.Replace(sleepyJob, `providers = ["box"]`, `providers = ["fn"]`, 1)

	var started api.DispatchResponse

	if status := h.call(t, http.MethodPost, "/v1/jobs/run", api.RunRequest{Source: nowhere}, &started); status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}

	var d api.Dispatch

	testkit.Eventually(t, 5*time.Second, "the refused run to read as unanswered", func() bool {
		h.call(t, http.MethodGet, "/v1/dispatch/"+started.DispatchID, nil, &d)

		return d.State == "unanswered"
	})

	if d.Error == "" || len(d.Executions) != 0 || d.Ended == nil {
		t.Errorf("dispatch = %+v, want a reason, an end, and no executions", d)
	}
}

// A dispatch nothing recorded is a 404.
func TestDispatch_UnknownID(t *testing.T) {
	h := newHarness(t)

	if status := h.call(t, http.MethodGet, "/v1/dispatch/01a0dd13-4d4a-7c25-82a1-772b021746b8", nil, nil); status != http.StatusNotFound {
		t.Errorf("status = %d, want 404", status)
	}
}

// Cancelling a running execution stops its dispatch, and the record says so.
func TestCancel_StopsARunningDispatch(t *testing.T) {
	h := newHarness(t)

	var started api.DispatchResponse

	if status := h.call(t, http.MethodPost, "/v1/jobs/run", api.RunRequest{Source: sleepyJob}, &started); status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}

	exec := h.awaitExecution(t, started.DispatchID, "accepted")

	if status := h.call(t, http.MethodDelete, "/v1/execution/"+exec.ID, nil, nil); status != http.StatusOK {
		t.Fatalf("DELETE status = %d", status)
	}

	h.awaitExecution(t, started.DispatchID, "cancelled")
}

// refusingCancels is a memory store whose cancel requests fail, as a store
// with an error other than an outage does.
type refusingCancels struct {
	*memory.Executions
}

// RequestCancel fails.
func (refusingCancels) RequestCancel(context.Context, execution.ID, time.Time) error {
	return errors.New("disk full")
}

// A cancel for a dispatch another server holds that cannot be recorded fails
// with the store's error, rather than answering as if it were on its way.
func TestCancel_UnrecordableRequestFails(t *testing.T) {
	ctx := t.Context()
	reg, led := fixtures(t)
	executions := refusingCancels{memory.NewExecutions()}

	d := &execution.Dispatch{
		ID: testkit.NewID(t), Namespace: "default", Job: "sleepy", Tasks: 1, State: execution.DispatchRunning,
		Owner: "server:b:2", Epoch: 1, LeaseUntil: time.Now().Add(time.Minute), Created: time.Now(),
	}
	if err := executions.CreateDispatch(ctx, d); err != nil {
		t.Fatalf("CreateDispatch() = %v", err)
	}

	id := testkit.NewID(t)

	err := executions.Create(ctx, &execution.Record{
		ID: id, State: execution.StateRunning, UpdatedAt: time.Now(),
		Namespace: "default", Job: "sleepy", Dispatch: d.ID, Task: "wait", Provider: "box", Attempt: 1,
	}, d.Lease())
	if err != nil {
		t.Fatalf("Create() = %v", err)
	}

	stores := memoryStores()
	stores.Executions = executions

	srv := httptest.NewServer(New(reg, led, stores, nil).Handler())
	t.Cleanup(srv.Close)

	h := &harness{url: srv.URL}

	if status := h.call(t, http.MethodDelete, "/v1/execution/"+id.String(), nil, nil); status != http.StatusInternalServerError {
		t.Errorf("DELETE status = %d, want 500", status)
	}
}

// Cancelling a dispatch running here stops it, and its execution reads as
// cancelled.
func TestCancelDispatch_StopsItHere(t *testing.T) {
	h := newHarness(t)

	var started api.DispatchResponse

	if status := h.call(t, http.MethodPost, "/v1/jobs/run", api.RunRequest{Source: sleepyJob}, &started); status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}

	h.awaitExecution(t, started.DispatchID, "accepted")

	var d api.Dispatch

	if status := h.call(t, http.MethodDelete, "/v1/dispatch/"+started.DispatchID, nil, &d); status != http.StatusOK || d.DispatchID != started.DispatchID {
		t.Fatalf("DELETE status = %d, dispatch %+v", status, d)
	}

	h.awaitExecution(t, started.DispatchID, "cancelled")
}

// A dispatch another server holds, with no execution running, as between
// attempts, is asked to stop through its lease.
func TestCancelDispatch_AsksItsHolder(t *testing.T) {
	ctx := t.Context()
	reg, led := fixtures(t)
	executions := memory.NewExecutions()

	d := &execution.Dispatch{
		ID: testkit.NewID(t), Namespace: "default", Job: "sleepy", Tasks: 1, State: execution.DispatchRunning,
		Owner: "server:b:2", Epoch: 1, LeaseUntil: time.Now().Add(time.Minute), Created: time.Now(),
	}
	if err := executions.CreateDispatch(ctx, d); err != nil {
		t.Fatalf("CreateDispatch() = %v", err)
	}

	stores := memoryStores()
	stores.Executions = executions

	srv := httptest.NewServer(New(reg, led, stores, nil).Handler())
	t.Cleanup(srv.Close)

	h := &harness{url: srv.URL}

	if status := h.call(t, http.MethodDelete, "/v1/dispatch/"+d.ID.String(), nil, nil); status != http.StatusOK {
		t.Fatalf("DELETE status = %d", status)
	}

	got, err := executions.GetDispatch(ctx, d.ID)
	if err != nil || got.CancelRequested.IsZero() {
		t.Errorf("GetDispatch() = %+v, %v; want a cancel requested", got, err)
	}
}

// -------------------------------------------------------------------------
// PLANS AND ERRORS
// -------------------------------------------------------------------------

// A plan names the selected provider and why the others were refused.
func TestPlan_File(t *testing.T) {
	h := newHarness(t)

	var plan api.Plan

	req := api.PlanRequest{Source: helloJob, Meta: map[string]string{"version": "1"}}
	if status := h.call(t, http.MethodPost, "/v1/jobs/plan", req, &plan); status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}

	if len(plan.Tasks) != 1 || plan.Tasks[0].Selected != "fn" || len(plan.Tasks[0].Rejections) != 1 {
		t.Errorf("plan = %+v, want fn selected and box rejected", plan)
	}
}

// ran runs helloJob from a file until its execution succeeds, and returns
// that execution.
func (h *harness) ran(t *testing.T) api.Execution {
	t.Helper()

	var started api.DispatchResponse

	req := api.RunRequest{Source: helloJob, Meta: map[string]string{"version": "1"}}
	if status := h.call(t, http.MethodPost, "/v1/jobs/run", req, &started); status != http.StatusOK {
		t.Fatalf("run status = %d", status)
	}

	return h.awaitExecution(t, started.DispatchID, "succeeded")
}

// A dispatch's lines name it from the context it runs on, the server's own
// line about how it finished included, with the trace it ran under. That
// trace is the dispatch's own, linked to the request that started it, with
// its task, execution and submit under it, and the run is counted.
func TestDispatch_Telemetry(t *testing.T) {
	var out testkit.Buffer

	spans := tracetest.NewSpanRecorder()
	tel := jsonTelemetry(&out, spans)
	h := loggedHarness(t, tel)
	exec := h.ran(t)

	finished := logLine(t, &out, "dispatch finished")

	testkit.Eventually(t, 5*time.Second, "the dispatch's span", func() bool { return endedSpan(spans, "dispatch") != nil })

	want := map[string]any{
		"component": "server", "dispatch_id": exec.DispatchID, "namespace": "default", "job": "hello",
		"job_version": float64(0), "succeeded": true,
	}

	for key, value := range want {
		if finished[key] != value {
			t.Errorf("%s = %v, want %v in %v", key, finished[key], value, finished)
		}
	}

	root := endedSpan(spans, "dispatch")
	traceID := root.SpanContext().TraceID()

	if finished["trace_id"] != traceID.String() {
		t.Errorf("trace_id = %v, want the dispatch's %s", finished["trace_id"], traceID)
	}

	if links := root.Links(); len(links) != 1 || links[0].SpanContext.TraceID() == traceID {
		t.Errorf("links = %+v, want one to the request's own trace", links)
	}

	for _, name := range []string{"task", "execution", "provider.submit"} {
		if span := endedSpan(spans, name); span == nil || span.SpanContext().TraceID() != traceID {
			t.Errorf("span %s = %v, want it in the dispatch's trace", name, span)
		}
	}

	counted := map[string]prometheus.Collector{
		"dispatches succeeded": tel.Metrics.Dispatch.Finished.WithLabelValues("succeeded"),
		"executions succeeded": tel.Metrics.Dispatch.Executions.WithLabelValues(exec.Provider, "succeeded"),
		"answered attempts":    tel.Metrics.Dispatch.Attempts.WithLabelValues(exec.Provider, "answered"),
		"runs requested":       tel.Metrics.HTTP.Requests.WithLabelValues("POST /v1/jobs/run", "200"),
	}

	for what, c := range counted {
		if n := testutil.ToFloat64(c); n != 1 {
			t.Errorf("%s = %v, want 1", what, n)
		}
	}
}

// logLine waits for the JSON line out carries with message msg and returns its
// fields.
func logLine(t *testing.T, out *testkit.Buffer, msg string) map[string]any {
	t.Helper()

	var found map[string]any

	testkit.Eventually(t, 5*time.Second, "the "+msg+" line", func() bool {
		for line := range strings.Lines(out.String()) {
			var fields map[string]any
			if json.Unmarshal([]byte(line), &fields) == nil && fields["msg"] == msg {
				found = fields

				return true
			}
		}

		return false
	})

	return found
}

// endedSpan returns the last span named name the recorder saw end, or nil.
func endedSpan(spans *tracetest.SpanRecorder, name string) sdktrace.ReadOnlySpan {
	var last sdktrace.ReadOnlySpan

	for _, span := range spans.Ended() {
		if span.Name() == name {
			last = span
		}
	}

	return last
}

// The listing is the namespace's newest first, cut at the limit and narrowed
// by job, state and provider; a bad state or limit is a 400.
func TestExecutions_List(t *testing.T) {
	h := newHarness(t)

	first, second := h.ran(t), h.ran(t)

	cases := map[string][]string{
		"":                           {second.ID, first.ID},
		"?limit=1":                   {second.ID},
		"?job=hello&state=succeeded": {second.ID, first.ID},
		"?provider=fn":               {second.ID, first.ID},
		"?job=other":                 {},
		"?provider=box":              {},
	}

	for query, want := range cases {
		var got []api.Execution

		if status := h.call(t, http.MethodGet, "/v1/executions"+query, nil, &got); status != http.StatusOK {
			t.Fatalf("GET /v1/executions%s = %d", query, status)
		}

		ids := make([]string, 0, len(got))
		for i := range got {
			ids = append(ids, got[i].ID)
		}

		if strings.Join(ids, ",") != strings.Join(want, ",") {
			t.Errorf("GET /v1/executions%s = %v, want %v", query, ids, want)
		}
	}

	for _, query := range []string{"?state=done", "?limit=-1", "?limit=many"} {
		if status := h.call(t, http.MethodGet, "/v1/executions"+query, nil, nil); status != http.StatusBadRequest {
			t.Errorf("GET /v1/executions%s = %d, want 400", query, status)
		}
	}
}

// A job's status carries its recent dispatches, without their metadata, and
// its recent executions, read from the execution store.
func TestJobStatus_CarriesDispatchesAndExecutions(t *testing.T) {
	h := newHarness(t)
	registerAt(t, h.jobs, helloJob, time.Now())

	run := h.ran(t)

	var status api.JobStatus

	if code := h.call(t, http.MethodGet, "/v1/job/hello", nil, &status); code != http.StatusOK {
		t.Fatalf("GET /v1/job/hello = %d", code)
	}

	if len(status.Executions) != 1 || status.Executions[0].ID != run.ID || len(status.Versions) != 1 {
		t.Errorf("status = %+v, want version 1 and execution %s", status, run.ID)
	}

	if len(status.Dispatches) != 1 || status.Dispatches[0].DispatchID != run.DispatchID || status.Dispatches[0].Meta != nil {
		t.Errorf("dispatches = %+v, want %s without its metadata", status.Dispatches, run.DispatchID)
	}
}

// The listing is the namespace's newest first, cut at the limit and narrowed
// by job and state, each entry without executions and with its metadata only
// when asked for; a bad state or limit is a 400.
func TestDispatches_List(t *testing.T) {
	h := newHarness(t)

	first, second := h.ran(t).DispatchID, h.ran(t).DispatchID

	cases := map[string][]string{
		"":                 {second, first},
		"?limit=1":         {second},
		"?job=hello":       {second, first},
		"?job=other":       {},
		"?state=failed":    {},
		"?meta=true&job=x": {},
	}

	for query, want := range cases {
		got := h.dispatches(t, query)

		ids := make([]string, 0, len(got))
		for i := range got {
			ids = append(ids, got[i].DispatchID)
		}

		if strings.Join(ids, ",") != strings.Join(want, ",") {
			t.Errorf("GET /v1/dispatches%s = %v, want %v", query, ids, want)
		}
	}

	if plain := h.dispatches(t, ""); plain[0].Meta != nil || plain[0].Executions != nil {
		t.Errorf("an entry without ?meta=true = %+v, want neither metadata nor executions", plain[0])
	}

	if with := h.dispatches(t, "?meta=true"); with[0].Meta["version"] != "1" {
		t.Errorf("an entry with ?meta=true = %+v, want its metadata", with[0])
	}

	for _, query := range []string{"?state=done", "?limit=-1", "?limit=many"} {
		if status := h.call(t, http.MethodGet, "/v1/dispatches"+query, nil, nil); status != http.StatusBadRequest {
			t.Errorf("GET /v1/dispatches%s = %d, want 400", query, status)
		}
	}
}

// dispatches lists the dispatches query picks, failing the test on anything
// but a 200.
func (h *harness) dispatches(t *testing.T, query string) []api.Dispatch {
	t.Helper()

	var got []api.Dispatch

	if status := h.call(t, http.MethodGet, "/v1/dispatches"+query, nil, &got); status != http.StatusOK {
		t.Fatalf("GET /v1/dispatches%s = %d", query, status)
	}

	return got
}

// An execution ID nothing recorded is a 404, and one that is not an ID a 400.
func TestExecution_Missing(t *testing.T) {
	h := newHarness(t)

	if status := h.call(t, http.MethodGet, "/v1/execution/01a0dd13-4d4a-7c25-82a1-772b021746b8", nil, nil); status != http.StatusNotFound {
		t.Errorf("unknown ID status = %d, want 404", status)
	}

	if status := h.call(t, http.MethodGet, "/v1/execution/nope", nil, nil); status != http.StatusBadRequest {
		t.Errorf("malformed ID status = %d, want 400", status)
	}
}

// A namespace the configuration does not declare is refused.
func TestNamespace_Undeclared(t *testing.T) {
	h := newHarness(t)

	var resp api.Error

	status := h.call(t, http.MethodGet, "/v1/jobs?namespace=nowhere", nil, &resp)

	if status != http.StatusBadRequest || !strings.Contains(resp.Error, "not declared") {
		t.Errorf("status = %d, body = %+v", status, resp)
	}
}

// -------------------------------------------------------------------------
// STORE OUTAGE
// -------------------------------------------------------------------------

// downStore is a memory store that cannot be reached: every dispatch it is
// asked to record, every execution read, every collection, and every ping,
// fails as the Postgres store does.
type downStore struct {
	*memory.Executions
}

// Get fails, as a read from an unreachable store does.
func (downStore) Get(context.Context, execution.ID) (*execution.Record, error) {
	return nil, fmt.Errorf("get: %w", state.ErrUnavailable)
}

// CreateDispatch fails, as a write to an unreachable store does.
func (downStore) CreateDispatch(context.Context, *execution.Dispatch) error {
	return fmt.Errorf("create dispatch: %w", state.ErrUnavailable)
}

// Collect fails, as deleting from an unreachable store does.
func (downStore) Collect(context.Context, time.Time, execution.Retention) (execution.Collected, error) {
	return execution.Collected{}, fmt.Errorf("collect: %w", state.ErrUnavailable)
}

// Ping fails, as asking an unreachable store does.
func (downStore) Ping(context.Context) error {
	return state.ErrUnavailable
}

// A dispatch or a collection refused because the store is unreachable is a
// 503, health says so, and a plan still answers from the snapshot.
func TestStoreOutage_RefusesNewWork(t *testing.T) {
	reg, led := fixtures(t)
	stores := memoryStores()
	stores.Executions = downStore{memory.NewExecutions()}

	srv := httptest.NewServer(New(reg, led, stores, nil).Handler())
	t.Cleanup(srv.Close)

	h := &harness{url: srv.URL}

	if status := h.call(t, http.MethodPost, "/v1/jobs/run", api.RunRequest{Source: sleepyJob}, nil); status != http.StatusServiceUnavailable {
		t.Errorf("run status = %d, want 503", status)
	}

	if status := h.call(t, http.MethodPost, "/v1/system/gc", nil, nil); status != http.StatusServiceUnavailable {
		t.Errorf("gc status = %d, want 503", status)
	}

	var health api.Health
	if status := h.call(t, http.MethodGet, "/v1/health", nil, &health); status != http.StatusServiceUnavailable || health.Store != "unreachable" {
		t.Errorf("health = %d %+v, want 503 unreachable", status, health)
	}

	// Liveness ignores the store, so a supervisor doesn't restart the server for an outage
	if status := h.call(t, http.MethodGet, livePath, nil, nil); status != http.StatusOK {
		t.Errorf("liveness = %d, want 200 while the store is down", status)
	}

	if status := h.call(t, http.MethodPost, "/v1/jobs/plan", api.PlanRequest{Source: sleepyJob}, nil); status != http.StatusOK {
		t.Errorf("plan status = %d, want 200", status)
	}
}

// A server whose store answers is healthy.
func TestHealth_Ok(t *testing.T) {
	var health api.Health

	if status := newHarness(t).call(t, http.MethodGet, "/v1/health", nil, &health); status != http.StatusOK || health.Store != "ok" {
		t.Errorf("health = %d %+v, want 200 ok", status, health)
	}
}

// -------------------------------------------------------------------------
// LIFECYCLE
// -------------------------------------------------------------------------

// A dispatch whose owner died mid-execution is claimed at startup, polled to
// its end, and recorded as finished by this server.
func TestServe_ResumesAnAbandonedDispatch(t *testing.T) {
	ctx := t.Context()

	reg, led := fixtures(t)
	executions := memory.NewExecutions()

	box, _ := reg.Provider("box")
	lapsed := time.Now().Add(-time.Hour)

	d := &execution.Dispatch{
		ID: testkit.NewID(t), Namespace: "default", Job: "sleepy", Tasks: 1,
		State: execution.DispatchRunning, Owner: "cli:dead:1", Epoch: 1, LeaseUntil: lapsed, Created: lapsed,
	}
	if err := executions.CreateDispatch(ctx, d); err != nil {
		t.Fatalf("CreateDispatch() = %v", err)
	}

	id := testkit.NewID(t)
	if _, err := box.Submit(ctx, id, &job.Task{Name: "wait"}); err != nil {
		t.Fatalf("Submit() = %v", err)
	}

	if err := box.(*plugin.FakeContainerProvider).Finish(id); err != nil {
		t.Fatalf("Finish() = %v", err)
	}

	err := executions.Create(ctx, &execution.Record{
		ID: id, State: execution.StateRunning, UpdatedAt: lapsed,
		Namespace: "default", Job: "sleepy", Dispatch: d.ID, Task: "wait", Provider: "box", Attempt: 1,
	}, d.Lease())
	if err != nil {
		t.Fatalf("Create() = %v", err)
	}

	stores := memoryStores()
	stores.Executions = executions

	listener := testkit.Loopback(t)
	srv := New(reg, led, stores, nil)

	serveCtx, stop := context.WithCancel(ctx)
	defer stop()

	go func() { _ = srv.Serve(serveCtx, listener, nil) }()

	var got *execution.Dispatch

	testkit.Eventually(t, 10*time.Second, "the abandoned dispatch to finish", func() bool {
		var err error

		got, err = executions.GetDispatch(ctx, d.ID)

		return err == nil && got.State != execution.DispatchRunning
	})

	if got.State != execution.DispatchSucceeded || got.Owner != srv.owner {
		t.Errorf("dispatch = %+v, want succeeded under this server", got)
	}
}

// The server reads which providers are disabled before serving, and stops
// cleanly when its context is cancelled.
func TestServe_StopsOnCancel(t *testing.T) {
	listener := testkit.Loopback(t)

	reg, led := fixtures(t)
	disabled := memory.NewDisabled()

	// Disabled in the store before the server starts, so only that first read tells the registry
	box := state.Ref{Kind: state.KindProvider, Name: "box"}
	if err := disabled.Disable(t.Context(), box, state.Disabled{At: time.Now()}); err != nil {
		t.Fatalf("Disable() = %v", err)
	}

	stores := memoryStores()
	stores.Disabled = disabled

	srv := New(reg, led, stores, nil)

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)

	go func() { done <- srv.Serve(ctx, listener, nil) }()

	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Serve() = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the server did not stop")
	}

	if in, _ := srv.provider("box"); in.Disabled == nil {
		t.Error("box is not disabled, so the server did not read the store before serving")
	}
}
