// -------------------------------------------------------------------------------
// vagabond dispatch status
//
// Author: Alex Freidah
//
// One run's record: its job, the state it reached and why when it got no
// answer, the metadata it was given, and every execution it created.
// -------------------------------------------------------------------------------

package cli

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/posener/complete"

	"github.com/afreidah/vagabond/internal/api"
)

// -------------------------------------------------------------------------
// COMMAND
// -------------------------------------------------------------------------

// DispatchStatusCommand implements `vagabond dispatch status`.
type DispatchStatusCommand struct {
	*Meta
}

// Synopsis returns the one-line description shown in help listings.
func (c *DispatchStatusCommand) Synopsis() string {
	return "Show one dispatch and its executions"
}

// Help returns the full usage text.
func (c *DispatchStatusCommand) Help() string {
	text := `
Usage: vagabond dispatch status [options] <id>

  Shows one dispatch, the run of a job that job run and job dispatch start and
  name first: its job and version, the state it reached and why when it got
  no answer, the metadata it was given, and every execution it created,
  oldest first.
`

	return clientHelp(text)
}

// Run reads the dispatch and prints its record and executions.
func (c *DispatchStatusCommand) Run(args []string) int {
	client, ids := c.connect(c.flags(), args, oneArg("<id>"), c.Help())
	if client == nil {
		return ExitFailure
	}

	d, err := client.DispatchStatus(context.Background(), ids[0])
	if err != nil {
		return c.apiFailure(err)
	}

	c.Ui.Output(dispatchRecord(d))

	return ExitSuccess
}

// flags registers what Run parses: the client options.
func (c *DispatchStatusCommand) flags() *flag.FlagSet {
	fs := c.FlagSet("dispatch status")
	c.clientFlags(fs)

	return fs
}

// AutocompleteArgs completes the ID of one of the namespace's recent
// dispatches.
func (c *DispatchStatusCommand) AutocompleteArgs() complete.Predictor {
	return c.fromServer(c.flags, c.dispatchIDs)
}

// AutocompleteFlags completes the flags Run parses.
func (c *DispatchStatusCommand) AutocompleteFlags() complete.Flags {
	return completeFlags(c.flags(), nil)
}

// -------------------------------------------------------------------------
// RENDERING
// -------------------------------------------------------------------------

// dispatchRecord renders a dispatch as aligned fields, then any metadata it
// was given, sorted by key, then its executions.
func dispatchRecord(d *api.Dispatch) string {
	var b strings.Builder

	b.WriteString(fields([][2]string{
		{"ID", d.DispatchID},
		{"Namespace", d.Namespace},
		{"Job", fmt.Sprintf("%s (version %d)", d.Job, d.JobVersion)},
		{"State", d.State},
		{"Error", d.Error},
		{"Created", stamp(d.Created)},
		{"Ended", optionalStamp(d.Ended)},
	}))

	if len(d.Meta) > 0 {
		meta := make([][2]string, 0, len(d.Meta))
		for _, key := range slices.Sorted(maps.Keys(d.Meta)) {
			meta = append(meta, [2]string{key, d.Meta[key]})
		}

		b.WriteString("\n\nMetadata\n")
		b.WriteString(fields(meta))
	}

	b.WriteString("\n\nExecutions\n")
	b.WriteString(executionTable(d.Executions, false))

	return b.String()
}

// dispatchTable renders dispatches one per row, in their order, or says there
// are none. One still running has no end.
func dispatchTable(dispatches []api.Dispatch) string {
	if len(dispatches) == 0 {
		return "None."
	}

	return columns(func(w io.Writer) {
		_, _ = fmt.Fprintln(w, "ID\tVERSION\tSTATE\tCREATED\tENDED")

		for i := range dispatches {
			d := &dispatches[i]
			_, _ = fmt.Fprintf(w, "%s\t%d\t%s\t%s\t%s\n",
				d.DispatchID, d.JobVersion, d.State, stamp(d.Created), cmp.Or(optionalStamp(d.Ended), "-"))
		}
	})
}
