// -------------------------------------------------------------------------------
// Diagnostic Rendering
//
// Author: Alex Freidah
//
// Renders every diagnostic, local or sent by the server, through HCL's own
// writer: severity and summary, where it points with the line quoted when the
// source is at hand, then the detail. One without a range, as a validation
// rule's is, prints no position.
// -------------------------------------------------------------------------------

package cli

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/hashicorp/cli"
	"github.com/hashicorp/hcl/v2"

	"github.com/afreidah/vagabond/internal/api"
)

// -------------------------------------------------------------------------
// CONSTANTS
// -------------------------------------------------------------------------

// defaultWidth is where the writer wraps detail text. Fixed rather than read
// from the terminal, since the output lands in CI logs as often as on screens.
const defaultWidth = 78

// -------------------------------------------------------------------------
// RENDERING
// -------------------------------------------------------------------------

// renderDiagnostics writes every problem found, where hcl.Diagnostics.Error
// summarises the rest as a count, so a file can be fixed in one pass. Each is
// its own message, so a prefixing UI can mark each.
func renderDiagnostics(ui cli.Ui, files map[string]*hcl.File, diags hcl.Diagnostics, color bool) {
	for _, d := range diags {
		var b strings.Builder

		// Only a nil diagnostic fails, and none is
		_ = hcl.NewDiagnosticTextWriter(&b, files, defaultWidth, color).WriteDiagnostic(d)

		ui.Error(strings.TrimRight(b.String(), "\n"))
	}
}

// fromAPI is a diagnostic the server sent, with its range read back from the
// file:line,column text hcl wrote, so it renders as a local one does. A range
// that does not read is left off.
func fromAPI(d api.Diagnostic) *hcl.Diagnostic {
	out := &hcl.Diagnostic{Severity: hcl.DiagError, Summary: d.Summary, Detail: d.Detail}
	if d.Severity == "warning" {
		out.Severity = hcl.DiagWarning
	}

	var at hcl.Pos

	if i := strings.LastIndex(d.Range, ":"); i > 0 {
		if _, err := fmt.Sscanf(d.Range[i+1:], "%d,%d", &at.Line, &at.Column); err == nil {
			out.Subject = &hcl.Range{Filename: d.Range[:i], Start: at, End: at}
		}
	}

	return out
}

// -------------------------------------------------------------------------
// COLOUR
// -------------------------------------------------------------------------

// useColor reports whether output to w should carry escape sequences: never
// with NO_COLOR set, and otherwise only to a terminal.
func useColor(w io.Writer) bool {
	if _, set := os.LookupEnv("NO_COLOR"); set {
		return false
	}

	return isTerminal(w)
}

// isTerminal reports whether w is a character device. Stdlib rather than a
// library, to keep a dependency out of a tool that runs other people's code.
func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}

	info, err := f.Stat()
	if err != nil {
		return false
	}

	return info.Mode()&os.ModeCharDevice != 0
}
