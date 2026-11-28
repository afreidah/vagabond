// -------------------------------------------------------------------------------
// job validate Tests
//
// Author: Alex Freidah
//
// Exercised through Run against a real file in a temporary directory, which is
// the only way to prove the command reads, parses, validates, and reports. The
// packages underneath have their own tests; these cover the wiring.
// -------------------------------------------------------------------------------

package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
)

// -------------------------------------------------------------------------
// HARNESS
// -------------------------------------------------------------------------

// validJob is the smallest specification that passes every rule.
const validJob = `
job "build" {
  type = "batch"

  task "compile" {
    driver = "container"

    config {
      image = "alpine:latest"
    }
  }
}
`

// writeJob puts a specification in a temporary file and returns its path.
func writeJob(t *testing.T, src string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "test.vagabond.hcl")

	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatalf("writing the job file: %v", err)
	}

	return path
}

// -------------------------------------------------------------------------
// THE HAPPY PATH
// -------------------------------------------------------------------------

// A valid file exits zero and says so.
func TestJobValidate_ValidFile(t *testing.T) {
	code, stdout, stderr := run("job", "validate", writeJob(t, validJob))

	if code != ExitSuccess {
		t.Errorf("exit code = %d, want %d\n%s", code, ExitSuccess, stderr)
	}

	if !strings.Contains(stdout, "is valid") {
		t.Errorf("stdout does not confirm validity:\n%s", stdout)
	}
}

// A file that does not exist fails with a read error, not a parse error.
func TestJobValidate_MissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "absent.hcl")

	code, _, stderr := run("job", "validate", path)

	if code != ExitFailure {
		t.Errorf("exit code = %d, want %d", code, ExitFailure)
	}

	if !strings.Contains(stderr, "reading "+path) {
		t.Errorf("stderr does not explain the read failure:\n%s", stderr)
	}
}

// -------------------------------------------------------------------------
// FAILURES
// -------------------------------------------------------------------------

// A syntax error fails and reports something.
func TestJobValidate_SyntaxError(t *testing.T) {
	code, _, stderr := run("job", "validate", writeJob(t, `job "broken" {`))

	if code != ExitFailure {
		t.Errorf("exit code = %d, want %d", code, ExitFailure)
	}

	if stderr == "" {
		t.Error("a syntax error produced no output")
	}
}

// A validation failure has to be distinguishable from a syntax error, because
// they call for different fixes.
func TestJobValidate_ValidationError(t *testing.T) {
	src := strings.Replace(validJob, `"container"`, `"oci-job"`, 1)

	code, _, stderr := run("job", "validate", writeJob(t, src))

	if code != ExitFailure {
		t.Errorf("exit code = %d, want %d", code, ExitFailure)
	}

	if !strings.Contains(stderr, "Unknown driver") {
		t.Errorf("stderr does not report the unknown driver:\n%s", stderr)
	}

	if !strings.Contains(stderr, "container, function, worker") {
		t.Errorf("stderr does not list the valid drivers:\n%s", stderr)
	}
}

// Every problem is reported, not just the first, so a file is fixed in one
// pass.
func TestJobValidate_ReportsEveryProblem(t *testing.T) {
	src := `
job "broken" {
  type = "service"

  task "one" {
    driver  = "oci-job"
    timeout = "0s"
  }
}
`

	_, _, stderr := run("job", "validate", writeJob(t, src))

	for _, want := range []string{"Unknown job type", "Unknown driver", "Invalid timeout"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr is missing %q:\n%s", want, stderr)
		}
	}
}

// -------------------------------------------------------------------------
// METADATA
// -------------------------------------------------------------------------

// parameterizedFile requires a version supplied with -meta.
const parameterizedFile = `
job "build" {
  type = "batch"

  parameterized {
    meta_required = ["version"]
  }

  task "compile" {
    driver = "container"

    config {
      image = "alpine:latest"
    }

    source {
      type       = "git"
      repository = "https://git.example.com/example/app.git"
      ref        = "${meta.version}"
    }
  }
}
`

// Required metadata supplied with -meta validates.
func TestJobValidate_MetaSupplied(t *testing.T) {
	path := writeJob(t, parameterizedFile)

	code, stdout, stderr := run("job", "validate", "-meta", "version=1.4.2", path)

	if code != ExitSuccess {
		t.Errorf("exit code = %d, want %d\n%s", code, ExitSuccess, stderr)
	}

	if !strings.Contains(stdout, "is valid") {
		t.Errorf("stdout does not confirm validity:\n%s", stdout)
	}
}

// A job requiring metadata nobody supplied is refused rather than validating
// and then interpolating nothing at submission.
func TestJobValidate_MetaMissing(t *testing.T) {
	code, _, stderr := run("job", "validate", writeJob(t, parameterizedFile))

	if code != ExitFailure {
		t.Errorf("exit code = %d, want %d", code, ExitFailure)
	}

	if !strings.Contains(stderr, "version") {
		t.Errorf("stderr does not name the missing key:\n%s", stderr)
	}

	if !strings.Contains(stderr, "-meta") {
		t.Errorf("stderr does not say how to supply it:\n%s", stderr)
	}
}

// -------------------------------------------------------------------------
// RENDERING
// -------------------------------------------------------------------------

// A diagnostic with a position shows it; one without must not print "<nil>".
func TestFormatDiagnostic(t *testing.T) {
	positioned := &hcl.Diagnostic{
		Severity: hcl.DiagError,
		Summary:  "Something is wrong",
		Detail:   "Here is why.",
		Subject: &hcl.Range{
			Filename: "test.vagabond.hcl",
			Start:    hcl.Pos{Line: 4, Column: 2},
			End:      hcl.Pos{Line: 4, Column: 9},
		},
	}

	rendered := formatDiagnostic(positioned)

	if !strings.Contains(rendered, "test.vagabond.hcl") {
		t.Errorf("a positioned diagnostic omits its file:\n%s", rendered)
	}

	if !strings.Contains(rendered, "Here is why.") {
		t.Errorf("the detail was dropped:\n%s", rendered)
	}

	unpositioned := &hcl.Diagnostic{
		Severity: hcl.DiagError,
		Summary:  "Something is wrong",
		Detail:   "Here is why.",
	}

	rendered = formatDiagnostic(unpositioned)

	if strings.Contains(rendered, "nil") {
		t.Errorf("an unpositioned diagnostic printed a nil range:\n%s", rendered)
	}
}

// A diagnostic with no detail renders its summary and nothing else.
func TestFormatDiagnostic_SummaryOnly(t *testing.T) {
	rendered := formatDiagnostic(&hcl.Diagnostic{
		Severity: hcl.DiagError,
		Summary:  "Terse",
	})

	if strings.TrimSpace(rendered) != "Terse" {
		t.Errorf("rendered = %q, want just the summary", rendered)
	}
}

// -------------------------------------------------------------------------
// STANDARD INPUT
// -------------------------------------------------------------------------

// runStdin executes the CLI with src piped to standard input and returns the
// exit code and what was written to each stream.
func runStdin(src string, args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer

	code = Run(args, strings.NewReader(src), &out, &errOut)

	return code, out.String(), errOut.String()
}

// A specification piped to "-" is validated like a file.
func TestJobValidate_ReadsStdin(t *testing.T) {
	code, stdout, stderr := runStdin(validJob, "job", "validate", "-")

	if code != ExitSuccess {
		t.Errorf("exit code = %d, want %d\n%s", code, ExitSuccess, stderr)
	}

	if !strings.Contains(stdout, "is valid") {
		t.Errorf("stdout does not confirm validity:\n%s", stdout)
	}
}

// A pipe has no filename, and a diagnostic naming the empty string reads as a
// bug rather than as standard input.
func TestJobValidate_StdinDiagnosticsNameTheInput(t *testing.T) {
	code, _, stderr := runStdin(`job "x" {`, "job", "validate", "-")

	if code != ExitFailure {
		t.Errorf("exit code = %d, want %d", code, ExitFailure)
	}

	if !strings.Contains(stderr, "<stdin>") {
		t.Errorf("stderr does not name the input:\n%s", stderr)
	}
}

// -meta applies to a piped specification as it does to a file.
func TestJobValidate_StdinWithMeta(t *testing.T) {
	code, _, stderr := runStdin(parameterizedFile,
		"job", "validate", "-meta", "version=1.4.2", "-")

	if code != ExitSuccess {
		t.Errorf("exit code = %d, want %d\n%s", code, ExitSuccess, stderr)
	}
}

// A syntax error in a file shows the offending line, which is the whole point
// of carrying source ranges through parsing.
func TestJobValidate_SyntaxErrorShowsTheLine(t *testing.T) {
	src := `job "broken" {
  type = "batch"
  task "x" {
`

	_, _, stderr := run("job", "validate", writeJob(t, src))

	if !strings.Contains(stderr, `task "x" {`) {
		t.Errorf("stderr does not show the offending line:\n%s", stderr)
	}

	if !strings.Contains(stderr, "line 3") {
		t.Errorf("stderr does not name the line number:\n%s", stderr)
	}
}
