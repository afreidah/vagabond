// -------------------------------------------------------------------------------
// Template Tests
//
// Author: Alex Freidah
//
// Where a template's file may go is the one rule the server and the agent
// share, so the cases are the paths that try to leave the task directory or
// name no file. Perms, the functions a task's templates may call, and which
// values a submission scrubs from an error and how, follow.
// -------------------------------------------------------------------------------

package job

import (
	"errors"
	"io/fs"
	"slices"
	"testing"
)

// -------------------------------------------------------------------------
// FILES
// -------------------------------------------------------------------------

// A path under local/ or secrets/ is cleaned and kept; one that leaves the
// task directory, names a directory, or is absolute is refused.
func TestTaskPath(t *testing.T) {
	tests := []struct {
		input string
		want  string
		ok    bool
	}{
		{input: "secrets/ca.pem", want: "secrets/ca.pem", ok: true},
		{input: "local/conf/app.yml", want: "local/conf/app.yml", ok: true},
		{input: "secrets/./a/../ca.pem", want: "secrets/ca.pem", ok: true},
		{input: "secrets/../etc/passwd", want: "etc/passwd"},
		{input: "../secrets/a", want: "../secrets/a"},
		{input: "/secrets/a", want: "/secrets/a"},
		{input: "secrets/", want: "secrets"},
		{input: "alloc/a", want: "alloc/a"},
		{input: "", want: "."},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			if got, ok := TaskPath(tt.input); got != tt.want || ok != tt.ok {
				t.Errorf("TaskPath(%q) = %q, %v; want %q, %v", tt.input, got, ok, tt.want, tt.ok)
			}
		})
	}

	if _, ok := (&Template{}).Path(); ok {
		t.Error("Path() of a template with no destination names a file")
	}
}

// Perms default to 0644 and read as octal within 0777.
func TestTemplate_Mode(t *testing.T) {
	tests := []struct {
		perms *string
		want  fs.FileMode
		ok    bool
	}{
		{perms: nil, want: 0o644, ok: true},
		{perms: new("0600"), want: 0o600, ok: true},
		{perms: new("755"), want: 0o755, ok: true},
		{perms: new("0999")},
		{perms: new("4755")},
		{perms: new("rw")},
	}

	for _, tt := range tests {
		if got, ok := (&Template{Perms: tt.perms}).Mode(); got != tt.want || ok != tt.ok {
			t.Errorf("Mode() with perms %v = %v, %v; want %v, %v", tt.perms, got, ok, tt.want, tt.ok)
		}
	}
}

// -------------------------------------------------------------------------
// FUNCTIONS
// -------------------------------------------------------------------------

// A task's templates may call env always, secret only with a vault block, and
// payload only when its job takes one, which parsing marks with a payload that
// is not nil, empty included.
func TestTask_TemplateFuncs(t *testing.T) {
	tests := []struct {
		name string
		task Task
		want []string
	}{
		{"neither", Task{}, []string{EnvFunc}},
		{"vault block", Task{Vault: &Vault{}}, []string{EnvFunc, SecretFunc}},
		{"payload taken, none sent", Task{Payload: []byte{}}, []string{EnvFunc, PayloadFunc}},
		{"both", Task{Vault: &Vault{}, Payload: []byte("x")}, []string{EnvFunc, SecretFunc, PayloadFunc}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.task.TemplateFuncs(); !slices.Equal(got, tt.want) {
				t.Errorf("TemplateFuncs() = %v, want %v", got, tt.want)
			}
		})
	}
}

// -------------------------------------------------------------------------
// RENDERED
// -------------------------------------------------------------------------

// A submission's secrets are its secret metadata and every rendered value,
// file contents included; metadata not marked secret is not among them.
func TestTask_Secrets(t *testing.T) {
	task := &Task{
		Meta:       map[string]string{"token": "tok-123456", "repo": "afreidah/vagabond"},
		SecretMeta: []string{"token", "absent"},
	}

	rendered := task.WithRendered(Rendered{
		Env:   map[string]string{"A": "s3cret", "B": "s3"},
		Files: []RenderedFile{{Path: "secrets/a", Content: "BEGIN s3cret END"}},
	})

	want := []string{"BEGIN s3cret END", "s3", "s3cret", "tok-123456"}
	if got := slices.Sorted(slices.Values(rendered.secrets())); !slices.Equal(got, want) {
		t.Errorf("secrets() = %q, want %q", got, want)
	}

	if got := task.secrets(); !slices.Equal(got, []string{"tok-123456"}) {
		t.Errorf("secrets() before rendering = %q, want the secret metadata alone", got)
	}
}

// An error quoting a file's contents and a variable has each replaced whole
// and still matches the original; a value too short to replace is left, and
// an error quoting nothing comes back as it was.
func TestTask_Scrub(t *testing.T) {
	task := (&Task{}).WithRendered(Rendered{
		Env:   map[string]string{"TOKEN": "s3cret", "N": "1"},
		Files: []RenderedFile{{Path: "secrets/token", Content: "BEGIN s3cret END"}},
	})

	refused := errors.New(`400: file "BEGIN s3cret END" and env TOKEN="s3cret" on run 1`)

	got := task.Scrub(refused)
	if want := `400: file "[redacted]" and env TOKEN="[redacted]" on run 1`; got.Error() != want {
		t.Errorf("Scrub() = %q, want %q", got, want)
	}

	if !errors.Is(got, refused) {
		t.Error("the scrubbed error no longer matches the original")
	}

	untouched := errors.New("status 400")
	if got := task.Scrub(untouched); !errors.Is(got, untouched) || got.Error() != untouched.Error() {
		t.Errorf("Scrub() = %v, want the error as it was", got)
	}

	if got := task.Scrub(nil); got != nil {
		t.Errorf("Scrub(nil) = %v", got)
	}
}

// Only a template with a destination writes a file, and a task holds its
// files only on the copy WithRendered makes.
func TestTask_Files(t *testing.T) {
	task := &Task{Templates: []Template{{Data: "A=1", Env: true}}}
	if task.WritesFiles() {
		t.Error("WritesFiles() is true for a task with only env templates")
	}

	task.Templates = append(task.Templates, Template{Data: "x", Destination: new("secrets/x")})
	if !task.WritesFiles() {
		t.Error("WritesFiles() is false for a task with a file template")
	}

	files := []RenderedFile{{Path: "secrets/x", Content: "x", Mode: 0o644}}
	if got := task.WithRendered(Rendered{Files: files}).Files(); !slices.Equal(got, files) || task.Files() != nil {
		t.Errorf("Files() = %v on the copy and %v on the task, want the files on the copy only", got, task.Files())
	}
}
