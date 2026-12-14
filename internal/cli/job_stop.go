// -------------------------------------------------------------------------------
// vagabond job stop
//
// Author: Alex Freidah
//
// Deregisters a job so it can no longer be dispatched. Its versions and
// executions are kept, and registering it again revives it.
// -------------------------------------------------------------------------------

package cli

import (
	"context"
	"flag"
	"fmt"

	"github.com/posener/complete"
)

// JobStopCommand implements `vagabond job stop`.
type JobStopCommand struct {
	*Meta
}

// Synopsis returns the one-line description shown in help listings.
func (c *JobStopCommand) Synopsis() string {
	return "Deregister a job so it can no longer be dispatched"
}

// Help returns the full usage text.
func (c *JobStopCommand) Help() string {
	text := `
Usage: vagabond job stop [options] <name>

  Deregisters a registered job. It can no longer be dispatched; its versions and
  executions are kept, and registering it again makes it dispatchable.

  Executions already running are not affected. A service's deployments are
  removed, and its hostnames stop answering.

Stop Options:

  -namespace <name>
    The namespace the job is registered in. Defaults to $VAGABOND_NAMESPACE,
    then "default".
`

	return clientHelp(text)
}

// Run stops the named job. Its executions already running are left alone.
func (c *JobStopCommand) Run(args []string) int {
	client, names := c.connect(c.flags(), args, oneArg("<name>"), c.Help())
	if client == nil {
		return ExitFailure
	}

	stopped, err := client.StopJob(context.Background(), c.namespace, names[0])
	if err != nil {
		return c.apiFailure(err)
	}

	c.Ui.Output(fmt.Sprintf("Job %q stopped in namespace %q.", stopped.Name, stopped.Namespace))

	return ExitSuccess
}

// flags registers what Run parses: -namespace and the client options.
func (c *JobStopCommand) flags() *flag.FlagSet {
	fs := c.FlagSet("job stop")
	c.namespaceFlag(fs)
	c.clientFlags(fs)

	return fs
}

// AutocompleteArgs completes the name of a job registered on the server.
func (c *JobStopCommand) AutocompleteArgs() complete.Predictor {
	return c.fromServer(c.flags, c.jobNames)
}

// AutocompleteFlags completes the flags Run parses.
func (c *JobStopCommand) AutocompleteFlags() complete.Flags {
	return completeFlags(c.flags(), nil)
}
