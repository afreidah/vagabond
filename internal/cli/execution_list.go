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

// Run lists the executions the flags pick, or says none match.
func (c *ExecutionListCommand) Run(args []string) int {
	fs := c.flags()

	client, _ := c.connect(fs, args, noArgs, c.Help())
	if client == nil {
		return ExitFailure
	}

	if flagSet(fs, "limit") && c.filter.Limit < 1 {
		return c.Errorf("Error: -limit %d lists nothing; give at least 1.", c.filter.Limit)
	}

	list, err := client.ListExecutions(context.Background(), c.namespace, c.filter)
	if err != nil {
		return c.apiFailure(err)
	}

	if len(list) == 0 {
		c.Ui.Output("No executions match.")

		return ExitSuccess
	}

	c.Ui.Output(executionTable(list, true))

	return ExitSuccess
}

// flags registers what Run parses: -namespace, the filter's -job, -state,
// -provider and -limit, and the client options.
func (c *ExecutionListCommand) flags() *flag.FlagSet {
	fs := c.FlagSet("execution list")
	c.namespaceFlag(fs)
	fs.StringVar(&c.filter.Job, "job", "", "only the job's executions")
	fs.StringVar(&c.filter.State, "state", "", "only executions in the state")
	fs.StringVar(&c.filter.Provider, "provider", "", "only executions on the provider")
	fs.IntVar(&c.filter.Limit, "limit", 0, "how many to list")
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
	var states []string
	for _, s := range execution.States() {
		states = append(states, s.String())
	}

	return completeFlags(c.flags(), complete.Flags{
		"-job":      c.fromServer(c.flags, c.jobNames),
		"-provider": c.fromServer(c.flags, c.providerList),
		"-state":    complete.PredictSet(states...),
	})
}
