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
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/afreidah/vagabond/internal/jobs"
	"github.com/afreidah/vagabond/internal/testkit"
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

// -------------------------------------------------------------------------
// THE HAPPY PATH
// -------------------------------------------------------------------------

// A valid file exits zero and says so.
func TestJobValidate_ValidFile(t *testing.T) {
	code, stdout, stderr := run("job", "validate", testkit.JobFile(t, validJob))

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
	code, _, stderr := run("job", "validate", testkit.JobFile(t, `job "broken" {`))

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

	code, _, stderr := run("job", "validate", testkit.JobFile(t, src))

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
  type = "system"

  task "one" {
    driver  = "oci-job"
    timeout = "0s"
  }
}
`

	_, _, stderr := run("job", "validate", testkit.JobFile(t, src))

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
    meta "version" {}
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
	path := testkit.JobFile(t, parameterizedFile)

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
	code, _, stderr := run("job", "validate", testkit.JobFile(t, parameterizedFile))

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

	_, _, stderr := run("job", "validate", testkit.JobFile(t, src))

	if !strings.Contains(stderr, `task "x" {`) {
		t.Errorf("stderr does not show the offending line:\n%s", stderr)
	}

	if !strings.Contains(stderr, "line 3") {
		t.Errorf("stderr does not name the line number:\n%s", stderr)
	}
}

// -------------------------------------------------------------------------
// JSON
// -------------------------------------------------------------------------

// -json prints the job as it loaded, with -meta filled in, in place of the
// confirmation.
func TestJobValidate_JSON(t *testing.T) {
	path := testkit.JobFile(t, parameterizedFile)

	code, stdout, stderr := run("job", "validate", "-json", "-meta", "version=1.4.2", path)
	if code != ExitSuccess {
		t.Fatalf("exit code = %d, want %d\n%s", code, ExitSuccess, stderr)
	}

	var d jobs.Document
	if err := json.Unmarshal([]byte(stdout), &d); err != nil {
		t.Fatalf("stdout is not a job document: %v\n%s", err, stdout)
	}

	if d.Name != "build" || len(d.Tasks) != 1 || *d.Tasks[0].Source.Ref != "1.4.2" {
		t.Errorf("document = %s, want job build with its source at ref 1.4.2", stdout)
	}
}

// An invalid job under -json prints its diagnostics and no document.
func TestJobValidate_JSONInvalid(t *testing.T) {
	src := strings.Replace(validJob, `"container"`, `"oci-job"`, 1)

	code, stdout, stderr := run("job", "validate", "-json", testkit.JobFile(t, src))

	if code != ExitFailure || stdout != "" {
		t.Errorf("exit code = %d, stdout = %q, want %d and nothing", code, stdout, ExitFailure)
	}

	if !strings.Contains(stderr, "Unknown driver") {
		t.Errorf("stderr does not report the unknown driver:\n%s", stderr)
	}
}
