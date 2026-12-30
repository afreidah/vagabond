// -------------------------------------------------------------------------------
// System GC Tests
//
// Author: Alex Freidah
//
// The command against a server with every store in memory. What a collection
// deletes is covered by the store contracts and the server's own test.
// -------------------------------------------------------------------------------

package cli

import (
	"strings"
	"testing"
)

// On a server with nothing old enough, system gc prints that it deleted none
// of each.
func TestSystemGC_PrintsWhatItDeleted(t *testing.T) {
	s := serve(t, meteredConfig)

	code, stdout, stderr := s.at([]string{"system", "gc"})
	if code != ExitSuccess {
		t.Fatalf("system gc: exit %d\n%s%s", code, stdout, stderr)
	}

	for _, want := range []string{
		"Output deleted     = 0", "Dispatches deleted = 0", "Executions deleted = 0", "Events deleted     = 0",
		"Caches deleted     = 0",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout = %q, want %q", stdout, want)
		}
	}
}

// A server that cannot be reached is a failure that says why.
func TestSystemGC_Unreachable(t *testing.T) {
	if code, _, stderr := run("system", "gc", "-address", "127.0.0.1:1"); code != ExitFailure || stderr == "" {
		t.Errorf("system gc: exit %d, want a failure with its reason\n%s", code, stderr)
	}
}

// An argument is refused before the server is asked.
func TestSystemGC_TakesNoArguments(t *testing.T) {
	s := serve(t, meteredConfig)

	if code, _, stderr := s.at([]string{"system", "gc"}, "now"); code != ExitFailure ||
		!strings.Contains(stderr, "no arguments") {
		t.Errorf("system gc now: exit %d, want no arguments taken\n%s", code, stderr)
	}
}
