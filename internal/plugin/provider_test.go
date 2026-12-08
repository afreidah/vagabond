// -------------------------------------------------------------------------------
// Provider Interface Tests
//
// Author: Alex Freidah
//
// The compile-time assertions below are the point of this file: the interface
// has to be satisfiable by all three execution families without any of them
// contorting, and a family that needed an unimplemented panic to compile would
// mean the boundary is drawn wrong.
// -------------------------------------------------------------------------------

package plugin

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/ptr"
	"github.com/afreidah/vagabond/internal/testkit"
)

// All three execution families satisfy one interface.
var (
	_ Provider = (*FakeContainerProvider)(nil)
	_ Provider = (*FakeSyncProvider)(nil)
)

// The asynchronous fake holds its output, as Cloud Run does, and the memory
// log takes a capture.
var (
	_ LogCapturer   = (*FakeContainerProvider)(nil)
	_ execution.Log = (*MemoryLog)(nil)
)

// -------------------------------------------------------------------------
// ASYNCHRONOUS FAMILY
// -------------------------------------------------------------------------

// A container provider acknowledges work and reports no result, because the
// result arrives later through ingest.
func TestProvider_ContainerSubmitIsAsynchronous(t *testing.T) {
	p := NewFakeContainerProvider("fake-container")
	id := testkit.NewID(t)

	sub, err := p.Submit(t.Context(), id, &job.Task{})
	if err != nil {
		t.Fatalf("Submit returned unexpected error: %v", err)
	}

	if err := sub.Validate(); err != nil {
		t.Fatalf("Submit produced an invalid submission: %v", err)
	}

	if sub.Result != nil {
		t.Error("a container submission carries a result")
	}

	if sub.State != execution.StateAccepted {
		t.Errorf("State = %q, want %q", sub.State, execution.StateAccepted)
	}

	if sub.ProviderID == "" {
		t.Error("the provider reported no identifier of its own")
	}
}

// Status reports the state a recorded run was advanced to.
func TestProvider_ContainerStatusTracksTheRun(t *testing.T) {
	p := NewFakeContainerProvider("fake-container")
	id := testkit.NewID(t)

	if _, err := p.Submit(t.Context(), id, &job.Task{}); err != nil {
		t.Fatalf("Submit returned unexpected error: %v", err)
	}

	if err := p.Advance(id, execution.StateRunning); err != nil {
		t.Fatalf("Advance returned unexpected error: %v", err)
	}

	status, err := p.Status(t.Context(), id)
	if err != nil {
		t.Fatalf("Status returned unexpected error: %v", err)
	}

	if status.State != execution.StateRunning {
		t.Errorf("State = %q, want %q", status.State, execution.StateRunning)
	}
}

// Cancelling something that already finished is not an error. The caller wanted
// it not running, and it is not.
func TestProvider_CancelAfterTerminalIsNotAnError(t *testing.T) {
	p := NewFakeContainerProvider("fake-container")
	id := testkit.NewID(t)

	if _, err := p.Submit(t.Context(), id, &job.Task{}); err != nil {
		t.Fatalf("Submit returned unexpected error: %v", err)
	}

	if err := p.Advance(id, execution.StateSucceeded); err != nil {
		t.Fatalf("Advance returned unexpected error: %v", err)
	}

	if err := p.Cancel(t.Context(), id); err != nil {
		t.Errorf("cancelling a finished execution returned %v, want nil", err)
	}
}

// -------------------------------------------------------------------------
// SYNCHRONOUS FAMILY
// -------------------------------------------------------------------------

// A function provider finishes inside Submit, which is the whole reason
// Submission carries an optional result.
func TestProvider_FunctionSubmitIsSynchronous(t *testing.T) {
	p := NewFakeFunctionProvider("fake-function")
	id := testkit.NewID(t)

	sub, err := p.Submit(t.Context(), id, &job.Task{})
	if err != nil {
		t.Fatalf("Submit returned unexpected error: %v", err)
	}

	if err := sub.Validate(); err != nil {
		t.Fatalf("Submit produced an invalid submission: %v", err)
	}

	if sub.Result == nil {
		t.Fatal("a function submission carries no result")
	}

	if !sub.State.Terminal() {
		t.Errorf("State = %q, want a terminal state", sub.State)
	}

	if sub.Result.ID != id {
		t.Errorf("Result.ID = %s, want %s", sub.Result.ID, id)
	}
}

// A worker has no process to exit, so its result carries no exit code and still
// reports success.
func TestProvider_WorkerResultHasNoExitCode(t *testing.T) {
	p := NewFakeWorkerProvider("fake-worker")

	sub, err := p.Submit(t.Context(), testkit.NewID(t), &job.Task{})
	if err != nil {
		t.Fatalf("Submit returned unexpected error: %v", err)
	}

	if sub.Result.ExitCode != nil {
		t.Errorf("a worker result carries exit code %d", *sub.Result.ExitCode)
	}

	if sub.State != execution.StateSucceeded {
		t.Errorf("State = %q, want %q", sub.State, execution.StateSucceeded)
	}
}

// A non-zero exit reports StateFailed with no Go error.
func TestProvider_NonZeroExitFailsTheSubmission(t *testing.T) {
	p := NewFakeFunctionProvider("fake-function")
	p.ExitCode = new(1)

	// A failing build is still a successful submission, so err stays nil
	sub, err := p.Submit(t.Context(), testkit.NewID(t), &job.Task{})
	if err != nil {
		t.Fatalf("a non-zero exit produced a Go error: %v", err)
	}

	if sub.State != execution.StateFailed {
		t.Errorf("State = %q, want %q", sub.State, execution.StateFailed)
	}
}

// -------------------------------------------------------------------------
// UNSUPPORTED OPERATIONS
// -------------------------------------------------------------------------

// The embedded helpers are the demonstration: a provider with no work outliving
// Submit declares that in two lines instead of two method bodies.
func TestProvider_SyncProviderRejectsStatusResultAndCancel(t *testing.T) {
	p := NewFakeWorkerProvider("fake-worker")
	id := testkit.NewID(t)

	_, err := p.Status(t.Context(), id)
	if !errors.Is(err, ErrUnsupported) {
		t.Errorf("Status error = %v, want ErrUnsupported", err)
	}

	// Nothing left to fetch: the result came back from Submit.
	if _, err := p.Result(t.Context(), id); !errors.Is(err, ErrUnsupported) {
		t.Errorf("Result error = %v, want ErrUnsupported", err)
	}

	if err := p.Cancel(t.Context(), id); !errors.Is(err, ErrUnsupported) {
		t.Errorf("Cancel error = %v, want ErrUnsupported", err)
	}
}

// -------------------------------------------------------------------------
// FETCHING A RESULT
// -------------------------------------------------------------------------

// A container provider's result has to be asked for, which is the whole reason
// the method exists: the platform holds it and the submission did not. Its
// output is read apart, whole.
func TestProvider_ContainerResultIsFetched(t *testing.T) {
	p := NewFakeContainerProvider("fake-container")
	id := testkit.NewID(t)

	if _, err := p.Submit(t.Context(), id, &job.Task{Name: "test"}); err != nil {
		t.Fatalf("Submit returned unexpected error: %v", err)
	}

	result, err := p.Result(t.Context(), id)
	if err != nil {
		t.Fatalf("Result returned unexpected error: %v", err)
	}

	if result.ID != id {
		t.Errorf("result ID = %s, want %s", result.ID, id)
	}

	if result.ExitCode == nil || *result.ExitCode != 0 {
		t.Errorf("exit code = %v, want 0", result.ExitCode)
	}

	ended := make(chan struct{})
	close(ended)

	// A second capture resumes where the first left off, so it adds nothing
	logs := &MemoryLog{}

	for range 2 {
		if err := p.CaptureLogs(t.Context(), id, logs, ended); err != nil || logs.String() != fakeOutput {
			t.Errorf("CaptureLogs() = %q, %v; want the run's output once", logs.String(), err)
		}
	}

	if err := p.CaptureLogs(t.Context(), testkit.NewID(t), &MemoryLog{}, ended); err == nil {
		t.Error("CaptureLogs() of an unknown run succeeded")
	}
}

// The memory log counts from where it was placed, and holds only what was
// written after.
func TestMemoryLog_StartsAt(t *testing.T) {
	logs := &MemoryLog{}
	_, _ = logs.Write([]byte("dropped"))

	if err := logs.StartsAt(100); err != nil {
		t.Fatal(err)
	}

	_, _ = logs.Write([]byte("kept"))

	var out strings.Builder
	if _, err := logs.WriteTo(&out); err != nil || out.String() != "kept" || logs.Len() != 104 || logs.Start() != 100 {
		t.Errorf("holds %q from %d, %d long, %v; want kept from 100, 104 long", out.String(), logs.Start(), logs.Len(), err)
	}
}

// A workload failing is an answer, not an error: Result returns it normally and
// the exit code is what says the task failed.
func TestProvider_ContainerResultCarriesNonZeroExit(t *testing.T) {
	p := NewFakeContainerProvider("fake-container")
	p.ExitCode = 3

	id := testkit.NewID(t)

	if _, err := p.Submit(t.Context(), id, &job.Task{Name: "test"}); err != nil {
		t.Fatalf("Submit returned unexpected error: %v", err)
	}

	result, err := p.Result(t.Context(), id)
	if err != nil {
		t.Fatalf("a failing workload made Result an error: %v", err)
	}

	if ptr.Deref(result.ExitCode) != 3 {
		t.Errorf("exit code = %d, want 3", ptr.Deref(result.ExitCode))
	}
}

// Asking about an execution the provider never saw is Vagabond's own bug, so it
// classifies as internal and must not be rerouted.
func TestProvider_ResultForUnknownExecution(t *testing.T) {
	p := NewFakeContainerProvider("fake-container")

	_, err := p.Result(t.Context(), testkit.NewID(t))
	if err == nil {
		t.Fatal("expected an error for an unknown execution")
	}

	if classified, ok := errors.AsType[*Error](err); !ok || classified.Class != ClassInternal {
		t.Errorf("Result() = %v, want an internal *Error", err)
	}
}

// Unsupported is Vagabond's own fault for asking, so it is internal and never
// rerouted: another provider does not answer differently.
func TestProvider_UnsupportedIsInternalAndNotReroutable(t *testing.T) {
	p := NewFakeWorkerProvider("fake-worker")

	err := p.Cancel(t.Context(), testkit.NewID(t))

	classified, ok := errors.AsType[*Error](err)
	if !ok || classified.Class != ClassInternal {
		t.Fatalf("Cancel() = %v, want an internal *Error", err)
	}

	if classified.Reroutable() {
		t.Error("an unsupported operation reports as reroutable")
	}
}

// -------------------------------------------------------------------------
// SUBMISSION VALIDATION
// -------------------------------------------------------------------------

// Validate accepts only coherent state and result pairs a provider may report.
func TestSubmission_Validate(t *testing.T) {
	tests := []struct {
		name  string
		input Submission
		valid bool
	}{
		{
			name:  "acknowledged work",
			input: Submission{State: execution.StateAccepted},
			valid: true,
		},
		{
			name:  "already running",
			input: Submission{State: execution.StateRunning},
			valid: true,
		},
		{
			name:  "finished with a result",
			input: Submission{State: execution.StateSucceeded, Result: &execution.Result{}},
			valid: true,
		},
		{
			name:  "terminal with no result",
			input: Submission{State: execution.StateSucceeded},
			valid: false,
		},
		{
			name:  "result alongside queued work",
			input: Submission{State: execution.StateAccepted, Result: &execution.Result{}},
			valid: false,
		},
		{
			name:  "reporting our own bookkeeping back at us",
			input: Submission{State: execution.StatePending},
			valid: false,
		},
		{
			name:  "concluding an execution is lost",
			input: Submission{State: execution.StateLost},
			valid: false,
		},
		{
			name:  "no state at all",
			input: Submission{},
			valid: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.input.Validate()

			if tt.valid && err != nil {
				t.Errorf("Validate() = %v, want nil", err)
			}

			if !tt.valid && err == nil {
				t.Error("Validate() = nil, want an error")
			}

			if !tt.valid && err != nil && !errors.Is(err, ErrInvalidSubmission) {
				t.Errorf("error does not wrap ErrInvalidSubmission: %v", err)
			}
		})
	}
}

// -------------------------------------------------------------------------
// CAPABILITIES
// -------------------------------------------------------------------------

// Capabilities hands out a clone, so a caller that sorted the driver list could
// not reorder it for every other holder of that snapshot.
func TestProvider_CapabilitiesAreCloned(t *testing.T) {
	p := NewFakeContainerProvider("fake-container")

	first, err := p.Capabilities(context.Background())
	if err != nil {
		t.Fatalf("Capabilities returned unexpected error: %v", err)
	}

	if len(first.Drivers) == 0 {
		t.Fatal("the fake advertises no drivers")
	}

	first.Drivers[0] = "mutated"

	second, err := p.Capabilities(context.Background())
	if err != nil {
		t.Fatalf("Capabilities returned unexpected error: %v", err)
	}

	if second.Drivers[0] == "mutated" {
		t.Error("mutating a returned snapshot changed what the provider reports")
	}
}

// -------------------------------------------------------------------------
// FAKE PROVIDER BEHAVIOUR
// -------------------------------------------------------------------------

// The fakes are used by every downstream package's tests, so their own error
// paths are worth pinning rather than assuming.
func TestFakes_NameAndCapabilities(t *testing.T) {
	container := NewFakeContainerProvider("fake-container")
	sync := NewFakeWorkerProvider("fake-worker")

	if container.Name() != "fake-container" {
		t.Errorf("Name() = %q, want fake-container", container.Name())
	}

	if sync.Name() != "fake-worker" {
		t.Errorf("Name() = %q, want fake-worker", sync.Name())
	}

	caps, err := sync.Capabilities(context.Background())
	if err != nil {
		t.Fatalf("Capabilities returned unexpected error: %v", err)
	}

	if len(caps.Architectures) != 0 {
		t.Error("the worker fake advertises an architecture")
	}
}

// An operation naming an execution the provider never saw is Vagabond's bug,
// not the provider's, except a cancel: nothing is left running, so it holds.
func TestFakeContainerProvider_UnknownExecution(t *testing.T) {
	p := NewFakeContainerProvider("fake-container")
	id := testkit.NewID(t)

	if _, err := p.Status(t.Context(), id); !errors.Is(err, ErrUnknownExecution) {
		t.Errorf("Status on an unknown execution = %v, want ErrUnknownExecution", err)
	}

	if _, err := p.Result(t.Context(), id); !errors.Is(err, ErrUnknownExecution) {
		t.Errorf("Result on an unknown execution = %v, want ErrUnknownExecution", err)
	}

	if err := p.Cancel(t.Context(), id); err != nil {
		t.Errorf("Cancel on an unknown execution = %v, want nil", err)
	}

	if err := p.Advance(id, execution.StateRunning); err == nil {
		t.Error("Advance on an unknown execution returned no error")
	}

	if err := p.Finish(id); err == nil {
		t.Error("Finish on an unknown execution returned no error")
	}
}

// Cancel makes a run terminal, and the transition table refuses reviving it.
func TestFakeContainerProvider_CancelAndIllegalAdvance(t *testing.T) {
	p := NewFakeContainerProvider("fake-container")
	id := testkit.NewID(t)

	if _, err := p.Submit(t.Context(), id, &job.Task{}); err != nil {
		t.Fatalf("Submit returned unexpected error: %v", err)
	}

	if err := p.Cancel(t.Context(), id); err != nil {
		t.Fatalf("Cancel returned unexpected error: %v", err)
	}

	status, err := p.Status(t.Context(), id)
	if err != nil {
		t.Fatalf("Status returned unexpected error: %v", err)
	}

	if status.State != execution.StateCancelled {
		t.Errorf("State = %q, want %q", status.State, execution.StateCancelled)
	}

	// Cancelled is terminal, so reviving it must be refused
	if err := p.Advance(id, execution.StateRunning); err == nil {
		t.Error("advancing a cancelled execution back to running was allowed")
	}
}

// A configured SubmitErr comes back from the synchronous fake's Submit.
func TestFakeSyncProvider_SubmitError(t *testing.T) {
	p := NewFakeFunctionProvider("fake-function")
	p.SubmitErr = Infrastructure(errors.New("throttled"))

	if _, err := p.Submit(t.Context(), testkit.NewID(t), &job.Task{}); !errors.Is(err, ErrProvider) {
		t.Errorf("error = %v, want a classified provider failure", err)
	}
}

// A configured SubmitErr comes back from the container fake's Submit.
func TestProvider_SubmitErrorIsReturnedUnchanged(t *testing.T) {
	p := NewFakeContainerProvider("fake-container")
	p.SubmitErr = Infrastructure(errors.New("service unavailable"))

	_, err := p.Submit(t.Context(), testkit.NewID(t), &job.Task{})
	if !errors.Is(err, ErrProvider) {
		t.Errorf("error = %v, want a classified provider failure", err)
	}
}

// -------------------------------------------------------------------------
// PLATFORM RESOURCES
// -------------------------------------------------------------------------

// A platform resource is named from the execution id behind a fixed prefix.
func TestResourceName(t *testing.T) {
	id := testkit.NewID(t)

	if got := ResourceName(id); got != "vagabond-"+id.String() {
		t.Errorf("ResourceName() = %q, want vagabond-%s", got, id)
	}
}

// A finished execution is stamped with its end, and one still running with
// the time it was looked at.
func TestObservedStatus(t *testing.T) {
	id := testkit.NewID(t)
	started := time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)
	ended := started.Add(time.Minute)

	done := ObservedStatus(id, execution.StateSucceeded, "build-1", started, ended)
	if done.ID != id || done.State != execution.StateSucceeded || done.ProviderID != "build-1" ||
		!done.StartedAt.Equal(started) || !done.EndedAt.Equal(ended) || !done.UpdatedAt.Equal(ended) {
		t.Errorf("finished = %+v, want every field as given and UpdatedAt at the end", done)
	}

	before := time.Now()

	if running := ObservedStatus(id, execution.StateRunning, "build-1", started, time.Time{}); running.UpdatedAt.Before(before) {
		t.Errorf("running UpdatedAt = %s, want no earlier than %s", running.UpdatedAt, before)
	}
}
