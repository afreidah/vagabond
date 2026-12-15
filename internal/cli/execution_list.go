// -------------------------------------------------------------------------------
// vagabond execution list
//
// Author: Alex Freidah
//
// A namespace's most recent executions across every job, newest first,
// narrowed by job, state and provider: how a run is found without its ID.
// -------------------------------------------------------------------------------

package cli

import (
	"context"
	"flag"

	"github.com/posener/complete"

	"github.com/afreidah/vagabond/internal/api"
	"github.com/afreidah/vagabond/internal/execution"
)

// ExecutionListCommand implements `vagabond execution list`.
type ExecutionListCommand struct {
	*Meta

	filter api.ExecutionFilter
}

// Synopsis returns the one-line description shown in help listings.
func (c *ExecutionListCommand) Synopsis() string {
	return "List recent executions"
}

// Help returns the full usage text.
func (c *ExecutionListCommand) Help() string {
	text := `
Usage: vagabond execution list [options]

  Lists the namespace's most recent executions, newest first, across every
  job, registered or run from a file. Each ID reads with execution status and
  execution logs.

List Options:

  -namespace <name>
    Defaults to $VAGABOND_NAMESPACE, then "default".

  -job <name>
    Only the job's executions.

  -state <state>
    Only executions in the state: pending, submitted, accepted, running,
    succeeded, failed, cancelled or lost.

  -provider <name>
    Only executions on the provider.

  -limit <n>
    How many to list, at least 1. Defaults to 20; the server lists at most
    1000.
`

	return clientHelp(text)
}

// Run lists the executions the flags pick, each with its job, or says none
// match.
func (c *ExecutionListCommand) Run(args []string) int {
	return list(c.Meta, c.flags(), args, c.Help(), "executions",
		func(ctx context.Context, client *api.Client) ([]api.Execution, error) {
			return client.ListExecutions(ctx, c.namespace, c.filter)
		},
		func(found []api.Execution) string { return executionTable(found, true) })
}

// flags registers what Run parses: -namespace, the filter's -job, -state,
// -limit and -provider, and the client options.
func (c *ExecutionListCommand) flags() *flag.FlagSet {
	fs := c.FlagSet("execution list")
	c.namespaceFlag(fs)
	filterFlags(fs, "executions", &c.filter.Job, &c.filter.State, &c.filter.Limit)
	fs.StringVar(&c.filter.Provider, "provider", "", "only executions on the provider")
	c.clientFlags(fs)

	return fs
}

// AutocompleteArgs completes nothing, since the command takes no argument.
func (c *ExecutionListCommand) AutocompleteArgs() complete.Predictor {
	return complete.PredictNothing
}

// AutocompleteFlags completes the flags Run parses, with -job and -provider
// from the server and -state from the states an execution can be in.
func (c *ExecutionListCommand) AutocompleteFlags() complete.Flags {
	return completeFlags(c.flags(), complete.Flags{
		"-job":      c.fromServer(c.flags, c.jobNames),
		"-provider": c.fromServer(c.flags, c.providerList),
		"-state":    states(execution.States()),
	})
}
