// -------------------------------------------------------------------------------
// HCL Diagnostics
//
// Author: Alex Freidah
//
// The diagnostic job files and configuration report a decoded value with, and
// the list of values a field would have accepted instead.
// -------------------------------------------------------------------------------

package hclx

import (
	"strings"

	"github.com/hashicorp/hcl/v2"
)

// Error is an error diagnostic about a value that decoded but means nothing,
// found after the source is gone, so it points at no range.
func Error(summary, detail string) *hcl.Diagnostic {
	return &hcl.Diagnostic{Severity: hcl.DiagError, Summary: summary, Detail: detail}
}

// Join lists values comma-separated for a diagnostic's detail, such as the
// drivers a task may name.
func Join[T ~string](values []T) string {
	names := make([]string, len(values))
	for i, v := range values {
		names[i] = string(v)
	}

	return strings.Join(names, ", ")
}
