// -------------------------------------------------------------------------------
// CLI Tests
//
// Author: Alex Freidah
//
// Run takes its streams rather than reaching for os.Stdout precisely so these
// exist: the whole command surface is exercised in-process, with no binary
// built and no process spawned.
// -------------------------------------------------------------------------------

package cli

import (
	"bytes"
	"strings"
	"testing"
)

// -------------------------------------------------------------------------
// HARNESS
// -------------------------------------------------------------------------

// run executes the CLI against buffers and returns the exit code and what was
// written to each stream.
func run(args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer

	code = Run(args, strings.NewReader(""), &out, &errOut)

	return code, out.String(), errOut.String()
}

// -------------------------------------------------------------------------
// EXIT CODES
// -------------------------------------------------------------------------

// A usage error exits zero or one, never the 127 the library returns for an
// unmatched command, which a shell reads as a missing binary.
func TestRun_ExitCodesAreOnlyZeroOrOne(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "no command", args: nil},
		{name: "unknown command", args: []string{"nonsense"}},
		{name: "unknown subcommand", args: []string{"job", "nonsense"}},
		{name: "namespace alone", args: []string{"job"}},
		{name: "missing argument", args: []string{"job", "validate"}},
		{name: "unknown flag", args: []string{"job", "validate", "-nope"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, _, _ := run(tt.args...)

			if code != ExitSuccess && code != ExitFailure {
				t.Errorf("exit code = %d, want %d or %d", code, ExitSuccess, ExitFailure)
			}
		})
	}
}

// -version prints something and succeeds.
func TestRun_VersionSucceeds(t *testing.T) {
	code, stdout, _ := run("-version")

	if code != ExitSuccess {
		t.Errorf("exit code = %d, want %d", code, ExitSuccess)
	}

	if strings.TrimSpace(stdout) == "" {
		t.Error("-version printed nothing")
	}
}

// -------------------------------------------------------------------------
// HELP
// -------------------------------------------------------------------------

// The usage line uses single dashes. The library's own help function hardcodes
// double dashes, so this asserts ours is in use.
func TestRun_HelpUsesSingleDashFlags(t *testing.T) {
	_, stdout, stderr := run()
	output := stdout + stderr

	if !strings.Contains(output, "[-version]") {
		t.Errorf("usage line does not offer -version:\n%s", output)
	}

	if strings.Contains(output, "--version") {
		t.Errorf("usage line offers --version, breaking the single-dash convention:\n%s", output)
	}
}

// A namespace with no description tells a reader nothing, which is why the
// namespace is registered as a real command rather than left synthesised.
func TestRun_HelpListsNamespaceWithSynopsis(t *testing.T) {
	_, stdout, stderr := run()
	output := stdout + stderr

	if !strings.Contains(output, "job") {
		t.Errorf("help does not list the job namespace:\n%s", output)
	}

	if !strings.Contains(output, "Interact with jobs") {
		t.Errorf("help lists the job namespace without a synopsis:\n%s", output)
	}
}

// The job namespace's help lists its subcommands.
func TestRun_JobNamespaceListsSubcommands(t *testing.T) {
	_, stdout, stderr := run("job", "-help")
	output := stdout + stderr

	if !strings.Contains(output, "validate") {
		t.Errorf("job help does not mention validate:\n%s", output)
	}
}

// -------------------------------------------------------------------------
// ARGUMENTS
// -------------------------------------------------------------------------

// A command invoked wrongly must say what was expected, not just fail.
func TestJobValidate_MissingPathExplainsItself(t *testing.T) {
	code, stdout, stderr := run("job", "validate")
	output := stdout + stderr

	if code != ExitFailure {
		t.Errorf("exit code = %d, want %d", code, ExitFailure)
	}

	if !strings.Contains(output, "<path>") {
		t.Errorf("error does not name the missing argument:\n%s", output)
	}
}

// More than one path is a usage error.
func TestJobValidate_TooManyPaths(t *testing.T) {
	code, _, _ := run("job", "validate", "one.hcl", "two.hcl")

	if code != ExitFailure {
		t.Errorf("exit code = %d, want %d", code, ExitFailure)
	}
}

// Every client command says what it takes before it contacts anything.
func TestClientCommands_WrongArgumentsExplainThemselves(t *testing.T) {
	tests := []struct {
		args []string
		want string
	}{
		{args: []string{"job", "run"}, want: "one argument: <path>"},
		{args: []string{"job", "plan"}, want: "one argument: <path or name>"},
		{args: []string{"job", "register"}, want: "one argument: <path>"},
		{args: []string{"job", "dispatch"}, want: "one argument: <name>"},
		{args: []string{"job", "stop"}, want: "one argument: <name>"},
		{args: []string{"job", "status", "one", "two"}, want: "at most one argument: [name]"},
		{args: []string{"execution", "status"}, want: "one argument: <id>"},
		{args: []string{"execution", "logs"}, want: "one argument: <id>"},
		{args: []string{"dispatch", "status"}, want: "one argument: <id>"},
		{args: []string{"node", "status", "extra"}, want: "no arguments."},
		{args: []string{"node", "disable"}, want: "one argument: <name>"},
		{args: []string{"node", "enable"}, want: "one argument: <name>"},
		{args: []string{"node", "drain"}, want: "one argument: <name>"},
		{args: []string{"provider", "status", "one", "two"}, want: "at most one argument: [name]"},
	}

	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			code, stdout, stderr := run(tt.args...)

			if code != ExitFailure {
				t.Errorf("exit code = %d, want %d", code, ExitFailure)
			}

			if !strings.Contains(stdout+stderr, tt.want) {
				t.Errorf("output does not mention %q:\n%s%s", tt.want, stdout, stderr)
			}
		})
	}
}

// An address that cannot be a URL is the operator's mistake, reported as such
// rather than as a failed connection.
func TestClientCommands_BadAddressIsReported(t *testing.T) {
	code, stdout, stderr := run("job", "status", "-address", "http://[bad")

	if code != ExitFailure {
		t.Errorf("exit code = %d, want %d", code, ExitFailure)
	}

	if !strings.Contains(stdout+stderr, "server address") {
		t.Errorf("output does not name the address:\n%s%s", stdout, stderr)
	}
}

// An unknown flag fails rather than being ignored.
func TestClientCommands_UnknownFlagFails(t *testing.T) {
	code, _, _ := run("job", "status", "-nope")

	if code != ExitFailure {
		t.Errorf("exit code = %d, want %d", code, ExitFailure)
	}
}

// A group on its own is not an instruction, so it says what it groups.
func TestRun_GroupsExplainThemselves(t *testing.T) {
	tests := []struct{ group, want string }{
		{group: "job", want: "vagabond job validate"},
		{group: "node", want: "vagabond node status"},
		{group: "provider", want: "vagabond provider status"},
		{group: "execution", want: "vagabond execution list"},
		{group: "dispatch", want: "vagabond dispatch status"},
	}

	for _, tt := range tests {
		t.Run(tt.group, func(t *testing.T) {
			code, stdout, stderr := run(tt.group)

			if code != ExitFailure {
				t.Errorf("exit code = %d, want %d", code, ExitFailure)
			}

			if !strings.Contains(stdout+stderr, tt.want) {
				t.Errorf("output does not mention %q:\n%s%s", tt.want, stdout, stderr)
			}
		})
	}
}

// -------------------------------------------------------------------------
// THE -meta FLAG
// -------------------------------------------------------------------------

// A key=value pair is recorded under its key.
func TestMetaFlags_Set(t *testing.T) {
	var m metaFlags

	if err := m.Set("version=abc123"); err != nil {
		t.Fatalf("Set returned unexpected error: %v", err)
	}

	if got := m["version"]; got != "abc123" {
		t.Errorf("m[version] = %q, want abc123", got)
	}
}

// An empty value is legitimate: a caller may want to pass a key explicitly set
// to nothing rather than omit it.
func TestMetaFlags_EmptyValueIsAllowed(t *testing.T) {
	var m metaFlags

	if err := m.Set("key="); err != nil {
		t.Fatalf("Set returned unexpected error: %v", err)
	}

	if _, ok := m["key"]; !ok {
		t.Error("an explicitly empty value was dropped")
	}
}

// A pair with no separator or no key is refused.
func TestMetaFlags_Invalid(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{name: "no separator", input: "version"},
		{name: "empty key", input: "=abc123"},
		{name: "whitespace key", input: "   =abc123"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var m metaFlags

			if err := m.Set(tt.input); err == nil {
				t.Errorf("Set(%q) returned no error", tt.input)
			}
		})
	}
}

// A repeated key is refused, since quietly taking the last one hides which
// value the submission ran with.
func TestMetaFlags_RepeatedKeyIsRejected(t *testing.T) {
	var m metaFlags

	if err := m.Set("version=abc"); err != nil {
		t.Fatalf("Set returned unexpected error: %v", err)
	}

	err := m.Set("version=def")
	if err == nil {
		t.Fatal("a repeated key was accepted")
	}

	if !strings.Contains(err.Error(), "version") {
		t.Errorf("error does not name the repeated key: %v", err)
	}

	if m["version"] != "abc" {
		t.Errorf("the original value was overwritten: %q", m["version"])
	}
}

// String renders nothing when empty and every pair otherwise.
func TestMetaFlags_String(t *testing.T) {
	var empty metaFlags
	if empty.String() != "" {
		t.Errorf("empty metaFlags rendered as %q", empty.String())
	}

	m := metaFlags{"version": "abc"}
	if !strings.Contains(m.String(), "version=abc") {
		t.Errorf("String() = %q, want it to contain version=abc", m.String())
	}
}

// The flag reaches the command and is accepted, which is what makes a
// parameterized job submittable from the CLI at all.
func TestJobValidate_AcceptsMetaFlag(t *testing.T) {
	_, stdout, stderr := run("job", "validate", "-meta", "version=abc123", "some.hcl")
	output := stdout + stderr

	if strings.Contains(output, "flag provided but not defined") {
		t.Errorf("-meta was not accepted:\n%s", output)
	}
}
