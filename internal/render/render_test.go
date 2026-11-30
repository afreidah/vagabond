// -------------------------------------------------------------------------------
// Template Rendering Tests
//
// Author: Alex Freidah
//
// Templates that read nothing from Vault, rendered with no Vault at all: how
// their lines become the environment or a file, what env reads, and that every
// failure says where it happened without quoting what was rendered. Reading
// Vault is tested against a real one in the integration suite.
// -------------------------------------------------------------------------------

package render

import (
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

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

	if got, err := noVault.Render(t.Context(), rec, &job.Task{}); len(got.Env) != 0 || len(got.Files) != 0 || err != nil {
		t.Errorf("Render() with no templates = %v, %v; want nothing", got, err)
	}

	got, err := noVault.Render(t.Context(), rec, taskWith(false,
		"MODE=release\n# a comment\n\nREGION={{ \"us\" }}-east\n",
		"MODE=debug",
	))
	if err != nil {
		t.Fatalf("Render() = %v", err)
	}

	if got.Env["MODE"] != "debug" || got.Env["REGION"] != "us-east" || len(got.Env) != 2 {
		t.Errorf("Render() = %v, want MODE from the later template and REGION rendered", got.Env)
	}
}

// A file template keeps what it renders whole, at its cleaned path and its
// permission bits, the default when it sets none, beside an env template.
func TestRender_Files(t *testing.T) {
	t.Parallel()

	task := taskWith(false, "MODE=debug")
	task.Templates = append(task.Templates,
		job.Template{Data: "not = KEY=value\n{{ \"ca\" }}\n", Destination: new("secrets/./ca.pem"), Perms: new("0600")},
		job.Template{Data: "plain", Destination: new("local/app.conf")},
	)

	got, err := noVault.Render(t.Context(), rec, task)
	if err != nil {
		t.Fatalf("Render() = %v", err)
	}

	want := []job.RenderedFile{
		{Path: "secrets/ca.pem", Content: "not = KEY=value\nca\n", Mode: 0o600},
		{Path: "local/app.conf", Content: "plain", Mode: 0o644},
	}

	if diff := cmp.Diff(want, got.Files); diff != "" || got.Env["MODE"] != "debug" {
		t.Errorf("Render() files (-want +got):\n%s\nenv %v", diff, got.Env)
	}
}

// env reads the task's metadata, renders a name it lacks empty, never reads
// the server's own environment, and sees nothing an earlier template rendered.
func TestRender_Env(t *testing.T) {
	t.Parallel()

	task := taskWith(false, "A=one", `B={{ env "A" }}x{{ env "VAGABOND_META_REPO" }}x{{ env "MISSING" }}x{{ env "PATH" }}`)
	task.Meta = map[string]string{"repo": "munchbox"}

	got, err := noVault.Render(t.Context(), rec, task)
	if err != nil {
		t.Fatalf("Render() = %v", err)
	}

	if got.Env["B"] != "xmunchboxxx" {
		t.Errorf("Render() B = %q, want only the metadata", got.Env["B"])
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
			want: "template 1, line 1: " + ErrNoVaultBlock.Error(),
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
