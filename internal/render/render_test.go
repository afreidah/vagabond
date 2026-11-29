// -------------------------------------------------------------------------------
// Template Rendering Tests
//
// Author: Alex Freidah
//
// Templates that read nothing from Vault, rendered with no Vault at all: how
// their lines become the environment, and that every failure says where it
// happened without quoting what was rendered. Reading Vault is tested against
// a real one in the integration suite.
// -------------------------------------------------------------------------------

package render

import (
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/job"
)

// -------------------------------------------------------------------------
// FIXTURES
// -------------------------------------------------------------------------

// noVault is a renderer on a server with no vault block.
var noVault = New(nil, nil, slog.New(slog.DiscardHandler))

// taskWith is a task with one env template per text, and a vault block when
// login is set.
func taskWith(login bool, texts ...string) *job.Task {
	task := &job.Task{Name: "compile"}

	for _, text := range texts {
		task.Templates = append(task.Templates, job.Template{Data: text, Env: true})
	}

	if login {
		task.Vault = &job.Vault{}
	}

	return task
}

// rec is the execution a test renders for.
var rec = &execution.Record{Namespace: "ci", Job: "build", Task: "compile"}

// -------------------------------------------------------------------------
// RENDERING
// -------------------------------------------------------------------------

// A task without templates renders nothing; its lines become variables, and a
// later template wins over an earlier one.
func TestRender_Lines(t *testing.T) {
	t.Parallel()

	if env, err := noVault.Render(t.Context(), rec, &job.Task{}); env != nil || err != nil {
		t.Errorf("Render() with no templates = %v, %v; want nothing", env, err)
	}

	env, err := noVault.Render(t.Context(), rec, taskWith(false,
		"MODE=release\n# a comment\n\nREGION={{ \"us\" }}-east\n",
		"MODE=debug",
	))
	if err != nil {
		t.Fatalf("Render() = %v", err)
	}

	if env["MODE"] != "debug" || env["REGION"] != "us-east" || len(env) != 2 {
		t.Errorf("Render() = %v, want MODE from the later template and REGION rendered", env)
	}
}

// -------------------------------------------------------------------------
// FAILURES
// -------------------------------------------------------------------------

// Each failure names the template and, where there is one, the line, and
// never the text: here every rendered value is "s3cret".
func TestRender_FailuresQuoteNothing(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		task *job.Task
		want string
	}{
		"not KEY=value": {
			task: taskWith(false, "A=1\ns3cret"),
			want: "template 1 renders line 2, which is not KEY=value",
		},
		"bad escape in a value": {
			task: taskWith(false, `A="s3cret\q"`),
			want: "template 1 renders line 1, which is not KEY=value",
		},
		"key is not a variable name": {
			task: taskWith(false, "s3cret.key=1"),
			want: "template 1 renders a key that is not an environment variable name",
		},
		"unknown function": {
			task: taskWith(false, "A=1", `{{ $m := dict }}`),
			want: "template 2, line 1 does not parse",
		},
		"value the template cannot use": {
			task: taskWith(false, `{{ range "s3cret" }}{{ end }}`),
			want: "template 1, line 1 could not be rendered",
		},
		"secret without a vault block": {
			task: taskWith(false, `{{ with secret "secret/data/x" }}A=1{{ end }}`),
			want: "template 1, line 1 could not be rendered",
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := noVault.Render(t.Context(), rec, tt.task)

			if err == nil || !strings.Contains(err.Error(), tt.want) || strings.Contains(err.Error(), "s3cret") {
				t.Errorf("Render() = %v, want %q and no value", err, tt.want)
			}
		})
	}
}

// A task with a vault block on a server with none is refused before anything
// renders.
func TestRender_VaultBlockWithoutVault(t *testing.T) {
	t.Parallel()

	if _, err := noVault.Render(t.Context(), rec, taskWith(true, "A=1")); !errors.Is(err, ErrNoVault) {
		t.Errorf("Render() = %v, want ErrNoVault", err)
	}
}
