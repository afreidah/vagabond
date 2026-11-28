// -------------------------------------------------------------------------------
// HCL Diagnostic Tests
//
// Author: Alex Freidah
//
// An error carries its words at error severity with no range, and a list joins
// a string type's values in order.
// -------------------------------------------------------------------------------

package hclx

import (
	"testing"

	"github.com/hashicorp/hcl/v2"
)

// Error is an error with the summary and detail given and no range.
func TestError(t *testing.T) {
	d := Error("Invalid driver", "Valid drivers are docker.")

	if d.Severity != hcl.DiagError || d.Summary != "Invalid driver" || d.Detail != "Valid drivers are docker." || d.Subject != nil {
		t.Errorf("Error() = %+v, want an error with those words and no range", d)
	}
}

// Join keeps the order given and writes nothing for an empty list.
func TestJoin(t *testing.T) {
	type mode string

	if got := Join([]mode{"strict", "weighted"}); got != "strict, weighted" {
		t.Errorf("Join(two) = %q, want %q", got, "strict, weighted")
	}

	if got := Join([]string(nil)); got != "" {
		t.Errorf("Join(nil) = %q, want empty", got)
	}
}
