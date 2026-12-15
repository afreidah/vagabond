// -------------------------------------------------------------------------------
// vagabond dispatch list
//
// Author: Alex Freidah
//
// A namespace's most recent runs across every job, newest first, narrowed by
// job and state: how a run is found without its ID.
// -------------------------------------------------------------------------------

package cli

import (
	"context"
	"flag"

	"github.com/posener/complete"

	"github.com/afreidah/vagabond/internal/api"
	"github.com/afreidah/vagabond/internal/execution"
)

// DispatchListCommand implements `vagabond dispatch list`.
type DispatchListCommand struct {
	*Meta

	filter api.DispatchFilter
}

// Synopsis returns the one-line description shown in help listings.
func (c *DispatchListCommand) Synopsis() string {
	return "List recent dispatches"
}

// Help returns the full usage text.
func (c *DispatchListCommand) Help() string {
	text := `
Usage: vagabond dispatch list [options]

  Lists the namespace's most recent dispatches, newest first, across every
  job, registered or run from a file. Each ID reads with dispatch status.

List Options:

  -namespace <name>
    Defaults to $VAGABOND_NAMESPACE, then "default".

  -job <name>
    Only the job's dispatches.

  -state <state>
    Only dispatches in the state: running, succeeded, failed or unanswered.

  -limit <n>
    How many to list, at least 1. Defaults to 20; the server lists at most
    1000.
`

	return clientHelp(text)
}

// Run lists the dispatches the flags pick, each with its job, or says none
// match.
func (c *DispatchListCommand) Run(args []string) int {
	return list(c.Meta, c.flags(), args, c.Help(), "dispatches",
		func(ctx context.Context, client *api.Client) ([]api.Dispatch, error) {
			return client.ListDispatches(ctx, c.namespace, c.filter)
		},
		func(found []api.Dispatch) string { return dispatchTable(found, true) })
}

// flags registers what Run parses: -namespace, the filter's -job, -state and
// -limit, and the client options.
func (c *DispatchListCommand) flags() *flag.FlagSet {
	fs := c.FlagSet("dispatch list")
	c.namespaceFlag(fs)
	filterFlags(fs, "dispatches", &c.filter.Job, &c.filter.State, &c.filter.Limit)
	c.clientFlags(fs)

	return fs
}

// AutocompleteArgs completes nothing, since the command takes no argument.
func (c *DispatchListCommand) AutocompleteArgs() complete.Predictor {
	return complete.PredictNothing
}

// AutocompleteFlags completes the flags Run parses, with -job from the server
// and -state from the states a run can be in.
func (c *DispatchListCommand) AutocompleteFlags() complete.Flags {
	return completeFlags(c.flags(), complete.Flags{
		"-job":   c.fromServer(c.flags, c.jobNames),
		"-state": states(execution.DispatchStates()),
	})
}
