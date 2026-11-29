// -------------------------------------------------------------------------------
// Vault and Templates
//
// Author: Alex Freidah
//
// How a task reads secrets: a vault block asks for a Vault login, and each
// template renders text into the task's environment as KEY=value lines,
// reading Vault through its secret function. Templates render at submit, so
// the values never pass through a job file, a store or a plan.
// -------------------------------------------------------------------------------

package job

import (
	"strconv"
	"text/template"
)

// -------------------------------------------------------------------------
// CONSTANTS
// -------------------------------------------------------------------------

// SecretFunc is the template function that reads a path from Vault, which a
// template may call only in a task with a vault block.
const SecretFunc = "secret"

// -------------------------------------------------------------------------
// TYPES
// -------------------------------------------------------------------------

// Vault asks for a Vault login for the task when it is submitted. Role, when
// set, is the Vault role logged in as in place of the server's default.
type Vault struct {
	Role *string `hcl:"role,optional"`
}

// Template is text rendered at submit into the task's environment, read as
// KEY=value lines. Env must be true: a template writes no file.
type Template struct {
	Data string `hcl:"data"`
	Env  bool   `hcl:"env,optional"`
}

// -------------------------------------------------------------------------
// PARSING
// -------------------------------------------------------------------------

// Parse parses the text as the task's template number n, its name in errors,
// with funcs naming every function it may call: one it calls that funcs lacks
// fails the parse. A missing map key fails the render rather than writing
// "<no value>" into the environment.
func (t *Template) Parse(n int, funcs template.FuncMap) (*template.Template, error) {
	return template.New(strconv.Itoa(n)).Funcs(funcs).Option("missingkey=error").Parse(t.Data)
}
