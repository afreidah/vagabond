// -------------------------------------------------------------------------------
// Top-level Help
//
// Author: Alex Freidah
//
// Renders the top-level command listing with each command's synopsis. The
// library's BasicHelpFunc hardcodes double-dash flags in its usage line, which
// contradicts this CLI's single-dash convention.
// -------------------------------------------------------------------------------

package cli

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hashicorp/cli"
)

// helpFunc renders the top-level command listing, sorted. The library passes
// only the top level, with "job validate" collapsed into "job".
func helpFunc(commands map[string]cli.CommandFactory) string {
	var b strings.Builder

	fmt.Fprintf(&b, "Usage: %s [-version] [-help] <command> [<args>]\n\n", binaryName)
	b.WriteString("Available commands are:\n")

	for _, name := range slices.Sorted(maps.Keys(commands)) {
		// A help listing is not the place to fail, so one that cannot be built has no synopsis
		var synopsis string
		if command, err := commands[name](); err == nil {
			synopsis = command.Synopsis()
		}

		fmt.Fprintf(&b, "    %-16s %s\n", name, synopsis)
	}

	return b.String()
}
