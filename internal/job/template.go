// -------------------------------------------------------------------------------
// Vault and Templates
//
// Author: Alex Freidah
//
// How a task reads secrets: a vault block asks for a Vault login, and each
// template renders text either into the task's environment as KEY=value lines
// or into a file under its task directory, reading Vault through its secret
// function. Templates render at submit, so the values never pass through a job
// file, a store or a plan.
// -------------------------------------------------------------------------------

package job

import (
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"
	"text/template"

	"github.com/zclconf/go-cty/cty"

	"github.com/afreidah/vagabond/internal/ptr"
)

// -------------------------------------------------------------------------
// CONSTANTS
// -------------------------------------------------------------------------

// SecretFunc is the template function that reads a path from Vault. It reads
// only in a task with a vault block, and fails the render in one without.
const SecretFunc = "secret"

// EnvFunc is the template function that reads one of the task's environment
// variables as it stands before rendering, empty for one it lacks.
const EnvFunc = "env"

// PayloadFunc is the template function that returns the payload the task's
// run was sent, empty when none was. It exists only in a job that takes one.
const PayloadFunc = "payload"

// DefaultPerms is a rendered file's permission bits when its template sets
// none.
const DefaultPerms = "0644"

// TaskDirs are the parts of the task directory a template writes into, which
// the task sees at /local and /secrets.
var TaskDirs = []string{"local", "secrets"}

// -------------------------------------------------------------------------
// TYPES
// -------------------------------------------------------------------------

// Vault asks for a Vault login for the task when it is submitted. Role, when
// set, is the Vault role logged in as in place of the server's default.
type Vault struct {
	Role *string `hcl:"role,optional" json:"role,omitempty"`
}

// Template is text rendered at submit, either into the task's environment,
// read as KEY=value lines, when Env is true, or into a file at Destination
// under the task directory with Perms, an octal string.
type Template struct {
	Data        string  `hcl:"data" json:"data"`
	Env         bool    `hcl:"env,optional" json:"env,omitempty"`
	Destination *string `hcl:"destination,optional" json:"destination,omitempty"`
	Perms       *string `hcl:"perms,optional" json:"perms,omitempty"`
}

// Rendered is what was fetched and rendered for one submission of a task: its
// secrets by name, the environment variables its templates and identities set,
// and the files they wrote.
type Rendered struct {
	Secrets map[string]cty.Value
	Env     map[string]string
	Files   []RenderedFile
}

// RenderedFile is one template's or identity's file: its path under the task
// directory, its contents, and its permission bits.
type RenderedFile struct {
	Path    string
	Content string
	Mode    fs.FileMode
}

// -------------------------------------------------------------------------
// FILES
// -------------------------------------------------------------------------

// Path is the template's destination cleaned, and whether it names a file
// under the task directory, as TaskPath judges it.
func (t *Template) Path() (string, bool) {
	if t.Destination == nil {
		return "", false
	}

	return TaskPath(*t.Destination)
}

// TaskPath is p cleaned, and whether it names a file under local/ or
// secrets/. Cleaning resolves every "..", so a path that still starts with
// either directory cannot leave it.
func TaskPath(p string) (string, bool) {
	clean := path.Clean(p)
	dir, name, _ := strings.Cut(clean, "/")

	return clean, name != "" && slices.Contains(TaskDirs, dir)
}

// Mode is the template's file permission bits, DefaultPerms when it sets
// none, and whether perms is octal and within 0777.
func (t *Template) Mode() (fs.FileMode, bool) {
	bits, err := strconv.ParseUint(ptr.DerefOr(t.Perms, DefaultPerms), 8, 32)
	if err != nil || bits > 0o777 {
		return 0, false
	}

	return fs.FileMode(bits), true
}

// -------------------------------------------------------------------------
// PARSING
// -------------------------------------------------------------------------

// TemplateFuncs names the functions the task's templates may call: env
// always, secret with a vault block to read Vault through, and payload when
// its job takes one.
func (t *Task) TemplateFuncs() []string {
	funcs := []string{EnvFunc}

	if t.Vault != nil {
		funcs = append(funcs, SecretFunc)
	}

	if t.Payload != nil {
		funcs = append(funcs, PayloadFunc)
	}

	return funcs
}

// Parse parses the text as the task's template number n, its name in errors,
// with funcs naming every function it may call: one it calls that funcs lacks
// fails the parse. A missing map key fails the render rather than writing
// "<no value>" into the environment.
func (t *Template) Parse(n int, funcs template.FuncMap) (*template.Template, error) {
	return template.New(strconv.Itoa(n)).Funcs(funcs).Option("missingkey=error").Parse(t.Data)
}
