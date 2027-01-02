// -------------------------------------------------------------------------------
// Reading a Job Specification
//
// Author: Alex Freidah
//
// Every command that takes a job file reads and validates it the same way,
// including from a pipe, so its mistakes are reported against the source. A
// job file sent to a server is validated there again.
// -------------------------------------------------------------------------------

package cli

import (
	"fmt"
	"io"
	"os"

	"github.com/hashicorp/hcl/v2"

	"github.com/afreidah/vagabond/internal/jobs"
	"github.com/afreidah/vagabond/internal/jobspec"
)

// -------------------------------------------------------------------------
// CONSTANTS
// -------------------------------------------------------------------------

// stdinPath is the argument that means "read the specification, or the
// payload, from a pipe".
const stdinPath = "-"

// -------------------------------------------------------------------------
// READING
// -------------------------------------------------------------------------

// readSource reads a job file's or a payload's bytes as written, or standard
// input for "-", for commands that send them rather than only parse them.
func (m *Meta) readSource(path string) ([]byte, error) {
	if path == stdinPath {
		src, err := io.ReadAll(m.Stdin)
		if err != nil {
			return nil, fmt.Errorf("reading standard input: %w", err)
		}

		return src, nil
	}

	src, err := os.ReadFile(path) //nolint:gosec // the operator named this file
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}

	return src, nil
}

// input is what a run is started with: -meta, and the contents of the file
// -payload names, read as readSource reads a job file.
func (m *Meta) input() (jobspec.Input, error) {
	in := jobspec.Input{Meta: m.jobMeta}
	if m.payload == "" {
		return in, nil
	}

	payload, err := m.readSource(m.payload)
	if err != nil {
		return in, err
	}

	in.Payload = payload

	return in, nil
}

// -------------------------------------------------------------------------
// CHECKING BEFORE SENDING
// -------------------------------------------------------------------------

// checkJob reads a job file and validates it with in, as it would run, and
// returns its source to send and the job as it loaded.
func (m *Meta) checkJob(path string, in jobspec.Input) ([]byte, *jobspec.Parsed, int) {
	src, err := m.readSource(path)
	if err != nil {
		return nil, nil, m.Errorf("%s", err)
	}

	parsed, diags := jobs.Load(filename(path), src, in)
	src, code := m.checked(src, parsed, diags)

	return src, parsed, code
}

// checkRegister reads a job file and validates it as register does, with its
// declared metadata standing as written, and returns its source to send.
func (m *Meta) checkRegister(path string) ([]byte, int) {
	src, err := m.readSource(path)
	if err != nil {
		return nil, m.Errorf("%s", err)
	}

	parsed, diags := jobs.ForRegister(filename(path), src)

	return m.checked(src, parsed, diags)
}

// checked renders what validating reported and hands the source back when
// nothing was wrong.
func (m *Meta) checked(src []byte, parsed *jobspec.Parsed, diags hcl.Diagnostics) ([]byte, int) {
	if !diags.HasErrors() {
		return src, ExitSuccess
	}

	renderDiagnostics(m.Ui, parsed.Files(), diags, m.color())

	return nil, ExitFailure
}

// filename is what diagnostics call the input: the path, or nothing for
// standard input.
func filename(path string) string {
	if path == stdinPath {
		return ""
	}

	return path
}
