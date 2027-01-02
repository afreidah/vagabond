// -------------------------------------------------------------------------------
// Run, Register and Execution Tests
//
// Author: Alex Freidah
//
// The commands that start runs and read them back, against a server over the
// fake function provider, which finishes inside Submit with whatever exit code
// the test sets, and the fake container provider, whose runs last until the
// test ends them.
// -------------------------------------------------------------------------------

package cli

import (
	"bytes"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/afreidah/vagabond/internal/api"
	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/plugin"
	"github.com/afreidah/vagabond/internal/testkit"
)

// -------------------------------------------------------------------------
// HARNESS
// -------------------------------------------------------------------------

// functionConfig is one synchronous provider.
const functionConfig = `provider "fn" { type = "fake-function" }`

// functionJob runs one task on it.
const functionJob = `
job "hello" {
  type = "batch"

  task "greet" {
    driver = "function"

    config {
      function = "hello"
    }
  }
}
`

// containerConfig is one provider whose runs last until a test ends them.
const containerConfig = `provider "box" { type = "fake-container" }`

// containerJob runs one container task.
const containerJob = `
job "ci" {
  type = "batch"

  task "test" {
    driver = "container"

    config {
      image = "golang:1.27"
    }
  }
}
`

// background is a command running on its own goroutine, with streams a test
// can read while it runs.
type background struct {
	stdout, stderr testkit.Buffer
	code           chan int
}

// start runs the CLI in the background.
func start(args ...string) *background {
	b := &background{code: make(chan int, 1)}

	go func() { b.code <- Run(args, strings.NewReader(""), &b.stdout, &b.stderr) }()

	return b
}

// awaitOutput waits until stdout reads want.
func (b *background) awaitOutput(t *testing.T, want string) {
	t.Helper()

	deadline := time.Now().Add(10 * time.Second)

	for b.stdout.String() != want {
		if time.Now().After(deadline) {
			t.Fatalf("stdout %q, want %q; stderr:\n%s", b.stdout.String(), want, b.stderr.String())
		}

		time.Sleep(10 * time.Millisecond)
	}
}

// exit waits for the command to finish and returns its exit code.
func (b *background) exit(t *testing.T) int {
	t.Helper()

	select {
	case code := <-b.code:
		return code
	case <-time.After(30 * time.Second):
		t.Fatalf("the command did not finish; stderr:\n%s", b.stderr.String())

		return 0
	}
}

// finishRun ends, as succeeded, the container run whose dispatch a run
// reported on stderr.
func (s *testServer) finishRun(t *testing.T, stderr string) {
	t.Helper()

	id, err := execution.ParseID(s.firstExecution(t, stderr))
	if err != nil {
		t.Fatalf("ParseID() = %v", err)
	}

	p, _ := s.registry.Provider("box")

	if err := p.(*plugin.FakeContainerProvider).Finish(id); err != nil {
		t.Fatalf("Finish() = %v", err)
	}
}

// exitWith makes the server's function provider exit with code.
func (s *testServer) exitWith(t *testing.T, code int) {
	t.Helper()

	p, _ := s.registry.Provider("fn")
	p.(*plugin.FakeSyncProvider).ExitCode = new(code)
}

// -------------------------------------------------------------------------
// RUN AND DISPATCH
// -------------------------------------------------------------------------

// job run waits for the task and exits with its result.
func TestJobRun_ExitsWithTheTaskResult(t *testing.T) {
	tests := []struct {
		name     string
		exitCode int
		want     int
		verdict  string
	}{
		{"succeeded", 0, ExitSuccess, "greet succeeded on fn"},
		{"task failed", 3, ExitFailure, "greet failed (exit 3) on fn"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := serve(t, functionConfig)
			s.exitWith(t, tt.exitCode)

			code, _, stderr := s.at([]string{"job", "run"}, testkit.JobFile(t, functionJob))

			if code != tt.want || !strings.Contains(stderr, tt.verdict) {
				t.Errorf("exit %d, want %d with %q:\n%s", code, tt.want, tt.verdict, stderr)
			}
		})
	}
}

// job run shows a container task's output while the task runs, prints it once
// when the task ends, and exits with its result.
func TestJobRun_StreamsOutputWhileTheTaskRuns(t *testing.T) {
	s := serve(t, containerConfig)
	cmd := start("job", "run", "-address", s.address, testkit.JobFile(t, containerJob))

	cmd.awaitOutput(t, "fake execution output\n")

	// The task ends only now, so the output above arrived while it ran.
	s.finishRun(t, cmd.stderr.String())

	if code := cmd.exit(t); code != ExitSuccess || cmd.stdout.String() != "fake execution output\n" {
		t.Errorf("exit %d with stdout %q, want success and the output once", code, cmd.stdout.String())
	}
}

// A run nothing can take never ran, and says to plan it.
func TestJobRun_NothingCanRunIt(t *testing.T) {
	code, _, stderr := serve(t, functionConfig).at([]string{"job", "run"}, testkit.JobFile(t, containerJob))

	if code != ExitNoCapacity || !strings.Contains(stderr, "job plan") {
		t.Errorf("exit %d, want %d:\n%s", code, ExitNoCapacity, stderr)
	}
}

// A job file is validated before it is sent, and a mistake with a position is
// reported against its source.
func TestJobRun_InvalidJobIsNotSent(t *testing.T) {
	code, _, stderr := serve(t, functionConfig).at([]string{"job", "run"},
		testkit.JobFile(t, `job "ci" {`))

	if code != ExitFailure || !strings.Contains(stderr, "test.vagabond.hcl") {
		t.Errorf("exit %d, stderr:\n%s", code, stderr)
	}
}

// A server built as vagabond server builds it renders a task's templates at
// submit: one that renders KEY=value lines runs, and one that does not leaves
// the work unrun, saying where, quoting nothing, and not sending the author to
// job plan, since no provider would render it differently.
func TestJobRun_RendersTemplates(t *testing.T) {
	tests := map[string]struct {
		data string
		want int
		says string
	}{
		"lines":     {data: "MODE=release", want: ExitSuccess, says: "greet succeeded on fn"},
		"not lines": {data: "s3cret", want: ExitNoCapacity, says: "template 1 renders line 1, which is not KEY=value"},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			job := strings.Replace(functionJob, `driver = "function"`, `driver = "function"

    template {
      env  = true
      data = "`+tt.data+`"
    }`, 1)

			code, _, stderr := serve(t, functionConfig).at([]string{"job", "run"}, testkit.JobFile(t, job))

			unrun := tt.want != ExitSuccess && (strings.Contains(stderr, "s3cret") || strings.Contains(stderr, "job plan"))

			if code != tt.want || !strings.Contains(stderr, tt.says) || unrun {
				t.Errorf("exit %d, want %d with %q:\n%s", code, tt.want, tt.says, stderr)
			}
		})
	}
}

// A registered job dispatches by name, and a stopped one is refused. A purged
// one is no longer found while its run still reads back, and registering it
// again starts at version 1.
func TestJobDispatch_RegisteredStoppedAndPurged(t *testing.T) {
	s := serve(t, functionConfig)
	path := testkit.JobFile(t, functionJob)

	code, stdout, stderr := s.at([]string{"job", "register"}, path)
	if code != ExitSuccess || !strings.Contains(stdout, `"hello" registered as version 1`) {
		t.Fatalf("register: exit %d\n%s%s", code, stdout, stderr)
	}

	code, _, dispatched := s.at([]string{"job", "dispatch"}, "hello")
	if code != ExitSuccess {
		t.Fatalf("dispatch: exit %d\n%s", code, dispatched)
	}

	if code, _, stderr := s.at([]string{"job", "stop"}, "hello"); code != ExitSuccess {
		t.Fatalf("stop: exit %d\n%s", code, stderr)
	}

	code, _, stderr = s.at([]string{"job", "dispatch"}, "hello")
	if code != ExitFailure || !strings.Contains(stderr, "stopped") {
		t.Errorf("dispatch of a stopped job: exit %d\n%s", code, stderr)
	}

	code, stdout, _ = s.at([]string{"job", "stop"}, "-purge", "hello")
	if code != ExitSuccess || !strings.Contains(stdout, `Job "hello" purged from namespace "default".`) {
		t.Fatalf("stop -purge: exit %d\n%s", code, stdout)
	}

	if code, _, stderr := s.at([]string{"job", "status"}, "hello"); code != ExitFailure || !strings.Contains(stderr, `job not registered: "hello"`) {
		t.Errorf("job status of a purged job: exit %d\n%s", code, stderr)
	}

	if code, _, stderr := s.at([]string{"dispatch", "status"}, uuid.FindString(dispatched)); code != ExitSuccess {
		t.Errorf("dispatch status of a purged job's run: exit %d\n%s", code, stderr)
	}

	if _, stdout, _ := s.at([]string{"job", "register"}, path); !strings.Contains(stdout, "version 1") {
		t.Errorf("register after a purge:\n%s", stdout)
	}
}

// payloadJob is functionJob requiring a payload, which a template reads.
const payloadJob = `
job "hello" {
  type = "batch"

  parameterized {
    payload = "required"
  }

  task "greet" {
    driver = "function"

    config {
      function = "hello"
    }

    template {
      env  = true
      data = "BRANCH={{ payload }}"
    }
  }
}
`

// A registered job requiring a payload dispatches with one read from a file,
// and is refused without one or with a file that cannot be read.
func TestJobDispatch_Payload(t *testing.T) {
	s := serve(t, functionConfig)

	if code, stdout, stderr := s.at([]string{"job", "register"}, testkit.JobFile(t, payloadJob)); code != ExitSuccess {
		t.Fatalf("register: exit %d\n%s%s", code, stdout, stderr)
	}

	if code, _, stderr := s.at([]string{"job", "dispatch"}, "-payload", testkit.JobFile(t, "main"), "hello"); code != ExitSuccess {
		t.Errorf("dispatch with a payload: exit %d\n%s", code, stderr)
	}

	if code, _, stderr := s.at([]string{"job", "dispatch"}, "hello"); code != ExitFailure || !strings.Contains(stderr, "requires a payload") {
		t.Errorf("dispatch without a payload: exit %d\n%s", code, stderr)
	}

	missing := filepath.Join(t.TempDir(), "missing.patch")
	if code, _, stderr := s.at([]string{"job", "dispatch"}, "-payload", missing, "hello"); code != ExitFailure || !strings.Contains(stderr, missing) {
		t.Errorf("dispatch with a missing payload file: exit %d\n%s", code, stderr)
	}
}

// job run reads a payload from standard input beside a job file, and refuses
// to read both from it.
func TestJobRun_PayloadFromStdin(t *testing.T) {
	s := serve(t, functionConfig)

	var stdout, stderr bytes.Buffer

	args := []string{"job", "run", "-address", s.address, "-payload", "-", testkit.JobFile(t, payloadJob)}
	if code := Run(args, strings.NewReader("main"), &stdout, &stderr); code != ExitSuccess {
		t.Errorf("run with a piped payload: exit %d\n%s", code, stderr.String())
	}

	code, _, said := s.at([]string{"job", "run"}, "-payload", "-", "-")
	if code != ExitFailure || !strings.Contains(said, "cannot both be read from standard input") {
		t.Errorf("run reading both from standard input: exit %d\n%s", code, said)
	}
}

// A periodic job prints its next launch when registered and shows its
// schedule in its status. Running it is refused, and planning it says when it
// would first launch.
func TestPeriodicJob_RegisterStatusRunPlan(t *testing.T) {
	s := serve(t, functionConfig)
	path := testkit.JobFile(t, strings.Replace(functionJob, `type = "batch"`,
		"type = \"batch\"\n\n  periodic {\n    crons = [\"@yearly\"]\n  }", 1))
	nextYear := stamp(time.Date(time.Now().UTC().Year()+1, 1, 1, 0, 0, 0, 0, time.UTC))

	code, stdout, stderr := s.at([]string{"job", "register"}, path)
	if code != ExitSuccess || !strings.Contains(stdout, "Next launch: "+nextYear+" (in ") {
		t.Fatalf("register: exit %d\n%s%s", code, stdout, stderr)
	}

	_, shown, _ := s.at([]string{"job", "status"}, "hello")
	for _, want := range []string{"@yearly", "UTC", "Prohibit overlap = false", "Next launch      = " + nextYear} {
		if !strings.Contains(shown, want) {
			t.Errorf("job status hello lacks %q:\n%s", want, shown)
		}
	}

	code, _, stderr = s.at([]string{"job", "run"}, path)
	if code != ExitFailure || !strings.Contains(stderr, "vagabond job register") {
		t.Errorf("run: exit %d\n%s", code, stderr)
	}

	_, planned, _ := s.at([]string{"job", "plan"}, path)
	if !strings.Contains(planned, "If registered now, the next launch would be at "+nextYear+" (in ") {
		t.Errorf("plan:\n%s", planned)
	}
}

// serviceJob is a service no fake provider hosts.
const serviceJob = `
job "web" {
  type = "service"

  task "web" {
    driver = "container"

    config {
      image = "busybox:1.36"
    }

    service {
      port = 8080
    }
  }
}
`

// A service registers, shows its deployments in its status in place of runs,
// none yet where no provider hosts services, as its plan says, and running it
// is refused.
func TestServiceJob_RegisterStatusRunPlan(t *testing.T) {
	s := serve(t, containerConfig)
	path := testkit.JobFile(t, serviceJob)

	code, planned, _ := s.at([]string{"job", "plan"}, path)
	if code != ExitFailure || !strings.Contains(planned, "service-unsupported") {
		t.Errorf("plan: exit %d\n%s", code, planned)
	}

	if code, stdout, stderr := s.at([]string{"job", "register"}, path); code != ExitSuccess {
		t.Fatalf("register: exit %d\n%s%s", code, stdout, stderr)
	}

	_, shown, _ := s.at([]string{"job", "status"}, "web")
	if !strings.Contains(shown, "Deployments\nNo deployments.") || strings.Contains(shown, "Recent dispatches") {
		t.Errorf("job status web:\n%s", shown)
	}

	code, _, stderr := s.at([]string{"job", "run"}, path)
	if code != ExitFailure || !strings.Contains(stderr, "is a service; deploy it with vagabond job register") {
		t.Errorf("run: exit %d\n%s", code, stderr)
	}
}

// Each deployment shows its provider, version, state, instances and why it
// failed.
func TestDeploymentTable(t *testing.T) {
	got := deploymentTable([]api.Deployment{
		{Provider: "homelab", Version: 2, State: "ready", Instances: 1},
		{Provider: "cloud", Version: 2, State: "failed", Detail: "the image did not pull"},
	})

	for _, want := range []string{"PROVIDER", "homelab   2        ready   1", "cloud     2        failed  0", "the image did not pull"} {
		if !strings.Contains(got, want) {
			t.Errorf("table lacks %q:\n%s", want, got)
		}
	}
}

// A time ahead reads as how long until it, and one behind or now as how long
// since, both to the second.
func TestRelative(t *testing.T) {
	now := time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)

	tests := []struct {
		at   time.Time
		want string
	}{
		{at: now.Add(3*time.Minute + 400*time.Millisecond), want: "in 3m0s"},
		{at: now.Add(-4 * time.Second), want: "4s ago"},
		{at: now, want: "0s ago"},
	}

	for _, tt := range tests {
		if got := relative(tt.at, now); got != tt.want {
			t.Errorf("relative(%s) = %q, want %q", tt.at, got, tt.want)
		}
	}
}

// Registering the same job again is not a new version.
func TestJobRegister_UnchangedIsNotAVersion(t *testing.T) {
	s := serve(t, functionConfig)
	path := testkit.JobFile(t, functionJob)

	s.at([]string{"job", "register"}, path)

	_, stdout, _ := s.at([]string{"job", "register"}, path)
	if !strings.Contains(stdout, "unchanged at version 1") {
		t.Errorf("second register:\n%s", stdout)
	}
}

// job inspect prints a version's source as registered, and job revert
// registers an earlier one again as a new version, unchanged when it already
// is current.
func TestJobInspectAndRevert(t *testing.T) {
	s := serve(t, functionConfig)
	second := strings.Replace(functionJob, `type = "batch"`, `type = "batch"
  namespace = "default"`, 1)

	s.at([]string{"job", "register"}, testkit.JobFile(t, functionJob))
	s.at([]string{"job", "register"}, testkit.JobFile(t, second))

	if _, stdout, _ := s.at([]string{"job", "inspect"}, "hello"); stdout != second {
		t.Errorf("job inspect = %q, want version 2 as registered", stdout)
	}

	if _, stdout, _ := s.at([]string{"job", "inspect"}, "-version", "1", "hello"); stdout != functionJob {
		t.Errorf("job inspect -version 1 = %q, want version 1 as registered", stdout)
	}

	for _, revert := range []struct{ version, want string }{
		{"1", "registered as version 3"},
		{"3", "unchanged at version 3"},
	} {
		code, stdout, stderr := s.at([]string{"job", "revert"}, "-version", revert.version, "hello")
		if code != ExitSuccess || !strings.Contains(stdout, revert.want) {
			t.Errorf("job revert -version %s: exit %d\n%s%s", revert.version, code, stdout, stderr)
		}
	}

	if _, stdout, _ := s.at([]string{"job", "inspect"}, "hello"); stdout != functionJob {
		t.Errorf("job inspect after the revert = %q, want version 1's source", stdout)
	}
}

// -------------------------------------------------------------------------
// STATUS AND EXECUTIONS
// -------------------------------------------------------------------------

// job status lists registered jobs and shows one with its dispatches and
// executions, and an execution reads back by ID.
func TestStatus_JobAndExecution(t *testing.T) {
	s := serve(t, functionConfig)

	s.at([]string{"job", "register"}, testkit.JobFile(t, functionJob))
	_, _, dispatched := s.at([]string{"job", "dispatch"}, "hello")

	_, list, _ := s.at([]string{"job", "status"})
	if !strings.Contains(list, "hello") || !strings.Contains(list, "registered") {
		t.Errorf("job status:\n%s", list)
	}

	_, shown, _ := s.at([]string{"job", "status"}, "hello")
	if !strings.Contains(shown, "Recent executions") || !strings.Contains(shown, "succeeded") ||
		!strings.Contains(shown, "Recent dispatches\nID") || !strings.Contains(shown, uuid.FindString(dispatched)) {
		t.Fatalf("job status hello:\n%s", shown)
	}

	id := executionID(t, s)

	code, record, stderr := s.at([]string{"execution", "status"}, id)
	if code != ExitSuccess || !strings.Contains(record, "Exit Code   = 0") {
		t.Errorf("execution status: exit %d\n%s%s", code, record, stderr)
	}

	if code, _, stderr := s.at([]string{"execution", "logs"}, id); code != ExitSuccess {
		t.Errorf("execution logs: exit %d\n%s", code, stderr)
	}
}

// An unknown execution is an error.
func TestExecutionStatus_Unknown(t *testing.T) {
	code, _, stderr := serve(t, functionConfig).at([]string{"execution", "status"},
		"01920000-0000-7000-8000-000000000000")

	if code != ExitFailure || !strings.Contains(stderr, "not found") {
		t.Errorf("exit %d, stderr:\n%s", code, stderr)
	}
}

// A finished run is found again without its ID: job run names its dispatch and
// execution, execution list lists it as the flags narrow, and dispatch status
// shows the run it belongs to.
func TestExecutionList_FindsARun(t *testing.T) {
	s := serve(t, functionConfig)

	_, _, stderr := s.at([]string{"job", "run", "-meta", "commit=4f1c2ab"}, testkit.JobFile(t, functionJob))

	ids := uuid.FindAllString(stderr, -1)
	if len(ids) != 2 || !strings.Contains(stderr, "(execution "+ids[1]+")") {
		t.Fatalf("job run named %v, want its dispatch then its execution:\n%s", ids, stderr)
	}

	dispatch, execution := ids[0], ids[1]

	code, list, errs := s.at([]string{"execution", "list"}, "-job", "hello", "-state", "succeeded")
	if code != ExitSuccess || !strings.Contains(list, execution) || !strings.Contains(list, "JOB") {
		t.Errorf("execution list: exit %d\n%s%s", code, list, errs)
	}

	if _, none, _ := s.at([]string{"execution", "list"}, "-provider", "elsewhere"); none != "No executions match.\n" {
		t.Errorf("execution list -provider elsewhere = %q, want none", none)
	}

	code, shown, errs := s.at([]string{"dispatch", "status"}, dispatch)
	if code != ExitSuccess || !strings.Contains(shown, "State     = succeeded") || !strings.Contains(shown, execution) ||
		!strings.Contains(shown, "Metadata\ncommit = 4f1c2ab") {
		t.Errorf("dispatch status: exit %d\n%s%s", code, shown, errs)
	}
}

// A finished run is found among the namespace's runs without its ID: dispatch
// list lists it with its job as the flags narrow, and a state no run is in
// matches nothing.
func TestDispatchList_FindsARun(t *testing.T) {
	s := serve(t, functionConfig)

	_, _, stderr := s.at([]string{"job", "run"}, testkit.JobFile(t, functionJob))

	ids := uuid.FindAllString(stderr, -1)
	if len(ids) == 0 {
		t.Fatalf("job run named no dispatch:\n%s", stderr)
	}

	code, list, errs := s.at([]string{"dispatch", "list"}, "-job", "hello", "-state", "succeeded")
	if code != ExitSuccess || !strings.Contains(list, ids[0]+"  hello  0") || !strings.Contains(list, "JOB") {
		t.Errorf("dispatch list: exit %d\n%s%s", code, list, errs)
	}

	if _, none, _ := s.at([]string{"dispatch", "list"}, "-state", "running"); none != "No dispatches match.\n" {
		t.Errorf("dispatch list -state running = %q, want none", none)
	}
}

// A key the job marks secret runs, while dispatch status and the dispatch list
// show it withheld beside the metadata that is not secret.
func TestDispatch_SecretMetadataIsWithheld(t *testing.T) {
	s := serve(t, functionConfig)
	job := strings.Replace(functionJob, `type = "batch"`, `type = "batch"

  parameterized {
    meta "commit" {}
    meta "token" { secret = true }
  }`, 1)

	code, _, stderr := s.at([]string{"job", "run", "-meta", "commit=4f1c2ab", "-meta", "token=tok-123456"}, testkit.JobFile(t, job))
	if code != ExitSuccess {
		t.Fatalf("job run: exit %d\n%s", code, stderr)
	}

	_, shown, _ := s.at([]string{"dispatch", "status"}, uuid.FindString(stderr))
	if !strings.Contains(shown, "commit = 4f1c2ab\ntoken  = [redacted]") || strings.Contains(shown, "tok-123456") {
		t.Errorf("dispatch status:\n%s", shown)
	}

	client, err := api.NewClient(s.address, nil, "")
	if err != nil {
		t.Fatalf("NewClient() = %v", err)
	}

	listed, err := client.ListDispatches(t.Context(), "", api.DispatchFilter{Meta: true})
	if err != nil || len(listed) != 1 || listed[0].Meta["token"] != "[redacted]" || listed[0].Meta["commit"] != "4f1c2ab" {
		t.Errorf("ListDispatches() = %+v, %v; want token withheld and commit shown", listed, err)
	}
}

// dispatch cancel stops a running run, which then ends unanswered, and on a run
// that already ended says how it ended.
func TestDispatchCancel(t *testing.T) {
	s := serve(t, containerConfig)

	client, err := api.NewClient(s.address, nil, "")
	if err != nil {
		t.Fatalf("NewClient() = %v", err)
	}

	started, err := client.Run(t.Context(), "", api.RunRequest{Source: containerJob})
	if err != nil {
		t.Fatalf("Run() = %v", err)
	}

	id := started.DispatchID
	s.firstExecution(t, id)

	if code, stdout, stderr := s.at([]string{"dispatch", "cancel"}, id); code != ExitSuccess || !strings.Contains(stdout, id) {
		t.Fatalf("dispatch cancel: exit %d\n%s%s", code, stdout, stderr)
	}

	testkit.Eventually(t, 5*time.Second, "the cancelled run to end", func() bool {
		d, err := client.DispatchStatus(t.Context(), id)

		return err == nil && d.State == "unanswered"
	})

	code, stdout, _ := s.at([]string{"dispatch", "cancel"}, id)
	if code != ExitSuccess || stdout != "Dispatch "+id+" ended unanswered.\n" {
		t.Errorf("dispatch cancel of an ended run: exit %d, stdout %q", code, stdout)
	}
}

// Each list refuses a state that is not one of its own, a limit that lists
// nothing and an argument; dispatch status and dispatch cancel refuse an
// unknown dispatch, and dispatch cancel a missing ID; job inspect refuses an
// unknown job, and job revert one without -version.
func TestList_Refusals(t *testing.T) {
	s := serve(t, functionConfig)

	cases := []struct {
		words []string
		args  []string
		want  string
	}{
		{[]string{"execution", "list"}, []string{"-state", "done"}, "valid states are"},
		{[]string{"execution", "list"}, []string{"-limit", "0"}, "-limit 0 lists nothing"},
		{[]string{"execution", "list"}, []string{"extra"}, "takes no arguments"},
		{[]string{"dispatch", "list"}, []string{"-state", "pending"}, "valid states are running"},
		{[]string{"dispatch", "list"}, []string{"-limit", "-1"}, "-limit -1 lists nothing"},
		{[]string{"dispatch", "list"}, []string{"extra"}, "takes no arguments"},
		{[]string{"dispatch", "status"}, []string{"01920000-0000-7000-8000-000000000000"}, "not found"},
		{[]string{"dispatch", "cancel"}, []string{"01920000-0000-7000-8000-000000000000"}, "not found"},
		{[]string{"dispatch", "cancel"}, nil, "<id>"},
		{[]string{"job", "inspect"}, []string{"absent"}, "not registered"},
		{[]string{"job", "revert"}, []string{"absent"}, "-version must name"},
		{[]string{"job", "revert"}, []string{"-version", "2", "absent"}, "not registered"},
	}

	for _, c := range cases {
		if code, _, stderr := s.at(c.words, c.args...); code != ExitFailure || !strings.Contains(stderr, c.want) {
			t.Errorf("%v %v: exit %d, want %q in:\n%s", c.words, c.args, code, c.want, stderr)
		}
	}
}

// uuid finds an execution ID in text.
var uuid = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

// executionID runs the function job and returns the ID of its execution.
func executionID(t *testing.T, s *testServer) string {
	t.Helper()

	_, _, stderr := s.at([]string{"job", "run"}, testkit.JobFile(t, functionJob))

	return s.firstExecution(t, stderr)
}

// firstExecution returns the ID of the first execution of the dispatch a run
// reported on stderr.
func (s *testServer) firstExecution(t *testing.T, stderr string) string {
	t.Helper()

	dispatch := uuid.FindString(stderr)
	if dispatch == "" {
		t.Fatalf("no dispatch ID in:\n%s", stderr)
	}

	client, err := api.NewClient(s.address, nil, "")
	if err != nil {
		t.Fatalf("NewClient() = %v", err)
	}

	// A run just started may not have recorded its execution yet.
	var d *api.Dispatch

	testkit.Eventually(t, 5*time.Second, "dispatch "+dispatch+" to record an execution", func() bool {
		d, err = client.DispatchStatus(t.Context(), dispatch)

		return err == nil && len(d.Executions) > 0
	})

	return d.Executions[0].ID
}

// execution logs -f streams a running execution's output, prints it once, and
// exits when the execution ends.
func TestExecutionLogs_Follow(t *testing.T) {
	s := serve(t, containerConfig)

	client, err := api.NewClient(s.address, nil, "")
	if err != nil {
		t.Fatalf("NewClient() = %v", err)
	}

	started, err := client.Run(t.Context(), "", api.RunRequest{Source: containerJob})
	if err != nil {
		t.Fatalf("Run() = %v", err)
	}

	cmd := start("execution", "logs", "-f", "-address", s.address, s.firstExecution(t, started.DispatchID))

	cmd.awaitOutput(t, "fake execution output\n")
	s.finishRun(t, started.DispatchID)

	if code := cmd.exit(t); code != ExitSuccess || cmd.stdout.String() != "fake execution output\n" {
		t.Errorf("exit %d with stdout %q, want success and the output once", code, cmd.stdout.String())
	}
}

// execution logs -f on one that already ended prints its stored output, and on
// one nothing recorded is an error.
func TestExecutionLogs_FollowAnEndedExecution(t *testing.T) {
	s := serve(t, functionConfig)
	id := executionID(t, s)

	if code, stdout, stderr := s.at([]string{"execution", "logs", "-f"}, id); code != ExitSuccess || stdout != "" {
		t.Errorf("exit %d with stdout %q, want success and no output\n%s", code, stdout, stderr)
	}

	code, _, stderr := s.at([]string{"execution", "logs", "-f"}, "01920000-0000-7000-8000-000000000000")
	if code != ExitFailure || !strings.Contains(stderr, "not found") {
		t.Errorf("exit %d, stderr:\n%s", code, stderr)
	}
}
