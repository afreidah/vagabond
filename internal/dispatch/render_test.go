// -------------------------------------------------------------------------------
// Template Rendering Tests
//
// Author: Alex Freidah
//
// What dispatch does with a task's templates at submit: render them once per
// submission, into that submission's copy of the task only, fail as internal
// when they cannot be rendered, and keep rendered values out of a provider's
// error.
// -------------------------------------------------------------------------------

package dispatch

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/identity"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/plugin"
)

// -------------------------------------------------------------------------
// FIXTURES
// -------------------------------------------------------------------------

// stubRenderer renders values, or fails with err, counting its calls and
// keeping the workload it last rendered for.
type stubRenderer struct {
	values   job.Rendered
	err      error
	calls    int
	workload identity.Workload
}

// Render returns the task holding the stub's values, or its error.
func (r *stubRenderer) Render(_ context.Context, w identity.Workload, task *job.Task) (*job.Task, error) {
	r.calls++
	r.workload = w

	if r.err != nil {
		return nil, r.err
	}

	return task.WithRendered(r.values), nil
}

// token is a render of one secret variable and a file holding it.
var token = job.Rendered{
	Env:   map[string]string{"TOKEN": "s3cret"},
	Files: []job.RenderedFile{{Path: "secrets/token", Content: "BEGIN s3cret END", Mode: 0o600}},
}

// templated is a container task with one template, which may reroute, so a
// test sees whether dispatch moved on.
func templated(t *testing.T) *job.Task {
	t.Helper()

	task := containerTask(t, reroutingRetry(3))
	task.Templates = []job.Template{{Data: "TOKEN=x", Env: true}}

	return task
}

// -------------------------------------------------------------------------
// RENDERING
// -------------------------------------------------------------------------

// The provider gets the rendered values in the task's environment, rendered
// for the execution submitted, and the task every attempt shares never holds
// them.
func TestSubmit_RendersIntoThatSubmissionOnly(t *testing.T) {
	t.Parallel()

	p := &scriptedProvider{name: "a", pollsToFinish: 1, finalState: execution.StateSucceeded}
	reg := newRegistry(p)
	task := templated(t)
	renderer := &stubRenderer{values: token}

	d := over(reg, WithSleeper(noWait), WithRenderer(renderer))

	outcome, err := d.runTaskIn(t, task, nil)
	if err != nil {
		t.Fatalf("RunTask() = %v", err)
	}

	want := identity.Workload{Namespace: origin.Namespace, Job: origin.Job, Task: task.Name, Execution: outcome.ID.String()}
	if renderer.workload != want {
		t.Errorf("rendered for %+v, want %+v", renderer.workload, want)
	}

	if env, _ := p.submitted.Environment(); env["TOKEN"] != "s3cret" || len(p.submitted.Files()) != 1 {
		t.Errorf("the provider saw TOKEN = %q and %d files, want the rendered value and file", env["TOKEN"], len(p.submitted.Files()))
	}

	if env, _ := task.Environment(); env["TOKEN"] != "" || len(task.Files()) != 0 {
		t.Error("the shared task kept the rendered values")
	}
}

// A task handed an identity and no templates is rendered too, and one whose
// only identity reaches nothing is not.
func TestSubmit_RendersAnIdentityWithoutTemplates(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		id    job.Identity
		calls int
	}{
		{"handed over", job.Identity{Name: "aws", Aud: []string{"sts.amazonaws.com"}, Env: true}, 1},
		{"for vault only", job.Identity{Name: job.VaultIdentity, Aud: []string{"vault.io"}}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			p := &scriptedProvider{name: "a", pollsToFinish: 1, finalState: execution.StateSucceeded}
			renderer := &stubRenderer{values: token}
			task := containerTask(t, reroutingRetry(1))
			task.Identities = []job.Identity{tc.id}

			if _, err := over(newRegistry(p), WithSleeper(noWait), WithRenderer(renderer)).runTaskIn(t, task, nil); err != nil {
				t.Fatalf("RunTask() = %v", err)
			}

			if renderer.calls != tc.calls {
				t.Errorf("rendered %d times, want %d", renderer.calls, tc.calls)
			}
		})
	}
}

// A render that fails is internal: nothing is submitted and nothing reroutes.
func TestSubmit_RenderFailureIsInternal(t *testing.T) {
	t.Parallel()

	first := &scriptedProvider{name: "a"}
	second := &scriptedProvider{name: "b", pollsToFinish: 1, finalState: execution.StateSucceeded}
	broken := errors.New("template 1, line 2: reading secret/data/x: Vault answered 403: permission denied")

	d := over(newRegistry(first, second), WithSleeper(noWait), WithRenderer(&stubRenderer{err: broken}))

	_, err := d.runTaskIn(t, templated(t), nil)
	if !errors.Is(err, broken) || failureClass(err) != string(plugin.ClassInternal) {
		t.Fatalf("RunTask() = %v, want the render's failure, classed internal", err)
	}

	if first.submits+second.submits != 0 {
		t.Errorf("submitted %d times after a failed render, want none", first.submits+second.submits)
	}
}

// A task with templates on a dispatcher that renders none fails as internal.
func TestSubmit_TemplatesWithoutARenderer(t *testing.T) {
	t.Parallel()

	p := &scriptedProvider{name: "a"}

	if _, err := newDispatcher(t, newRegistry(p)).runTaskIn(t, templated(t), nil); !errors.Is(err, errNoRenderer) {
		t.Errorf("RunTask() = %v, want errNoRenderer", err)
	}
}

// A submission made again on a refreshed credential reuses the render, so a
// task logs in to Vault once.
func TestSubmit_RendersOnceThroughACredentialRetry(t *testing.T) {
	t.Parallel()

	p := &expiringProvider{name: "a", pollsToFinish: 1, finalState: execution.StateSucceeded}
	reg := newRegistry(&p.scriptedProvider)
	reg.providers["a"] = p

	renderer := &stubRenderer{values: token}

	if _, err := over(reg, WithSleeper(noWait), WithRenderer(renderer)).runTaskIn(t, templated(t), nil); err != nil {
		t.Fatalf("RunTask() = %v", err)
	}

	if renderer.calls != 1 || p.submits != 2 {
		t.Errorf("rendered %d times over %d submissions, want 1 over 2", renderer.calls, p.submits)
	}
}

// -------------------------------------------------------------------------
// SCRUBBING
// -------------------------------------------------------------------------

// A provider error quoting rendered values has them replaced, a file holding
// a variable's value whole rather than around it, and still matches what the
// provider returned.
func TestSubmit_ScrubsRenderedValuesFromAProviderError(t *testing.T) {
	t.Parallel()

	refused := plugin.Internal(errors.New(`400: file "BEGIN s3cret END" and env TOKEN="s3cret" are too long`))
	p := &scriptedProvider{name: "a", submitErr: refused}

	d := over(newRegistry(p), WithSleeper(noWait), WithRenderer(&stubRenderer{values: token}))

	_, err := d.runTaskIn(t, templated(t), nil)
	if err == nil || strings.Contains(err.Error(), "s3cret") || strings.Contains(err.Error(), "BEGIN") ||
		!strings.Contains(err.Error(), job.Redacted) {
		t.Fatalf("RunTask() = %v, want the values replaced whole", err)
	}

	if !errors.Is(err, refused) {
		t.Errorf("the scrubbed error no longer matches the provider's: %v", err)
	}
}

// A provider error quoting a secret metadata value has it replaced, while one
// not marked secret is left for the message to show.
func TestSubmit_ScrubsSecretMetadataFromAProviderError(t *testing.T) {
	t.Parallel()

	refused := plugin.Internal(errors.New(`400: env VAGABOND_META_TOKEN="tok-123456" for repo "afreidah/vagabond" refused`))
	p := &scriptedProvider{name: "a", submitErr: refused}

	task := &job.Task{
		Name: "run", Driver: job.DriverContainer,
		Meta:       map[string]string{"token": "tok-123456", "repo": "afreidah/vagabond"},
		SecretMeta: []string{"token"},
	}

	_, err := over(newRegistry(p), WithSleeper(noWait)).runTaskIn(t, task, nil)
	if err == nil || strings.Contains(err.Error(), "tok-123456") || !strings.Contains(err.Error(), "afreidah/vagabond") {
		t.Fatalf("RunTask() = %v, want the token replaced and the repo kept", err)
	}
}
