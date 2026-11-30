// -------------------------------------------------------------------------------
// Template Tests
//
// Author: Alex Freidah
//
// Where a template's file may go is the one rule the server and the agent
// share, so the cases are the paths that try to leave the task directory or
// name no file. Perms and the order values are scrubbed in follow.
// -------------------------------------------------------------------------------

package job

import (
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
// RENDERED
// -------------------------------------------------------------------------

// Every value comes back, file contents included, longest first.
func TestRendered_Values(t *testing.T) {
	r := Rendered{
		Env:   map[string]string{"A": "s3cret", "B": "s3"},
		Files: []RenderedFile{{Path: "secrets/a", Content: "BEGIN s3cret END"}},
	}

	if got := r.Values(); !slices.Equal(got, []string{"BEGIN s3cret END", "s3cret", "s3"}) {
		t.Errorf("Values() = %q, want every value, longest first", got)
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
