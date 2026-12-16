// -------------------------------------------------------------------------------
// vagabond job stop
//
// Author: Alex Freidah
//
// Deregisters a job so it can no longer be dispatched. Its versions and
// executions are kept, and registering it again revives it. With -purge the
// job and its versions are deleted, and its executions kept.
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

	purge bool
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

  -purge
    Delete the job and every version of it instead of keeping them, so it no
    longer appears in job status and registering it again starts at version 1.
    Its dispatches and executions are kept until they are collected.
`

	return clientHelp(text)
}

// Run stops the named job. Its executions already running are left alone.
func (c *JobStopCommand) Run(args []string) int {
	client, names := c.connect(c.flags(), args, oneArg("<name>"), c.Help())
	if client == nil {
		return ExitFailure
	}

	stopped, err := client.StopJob(context.Background(), c.namespace, names[0], c.purge)
	if err != nil {
		return c.apiFailure(err)
	}

	if c.purge {
		c.Ui.Output(fmt.Sprintf("Job %q purged from namespace %q.", stopped.Name, stopped.Namespace))
	} else {
		c.Ui.Output(fmt.Sprintf("Job %q stopped in namespace %q.", stopped.Name, stopped.Namespace))
	}

	return ExitSuccess
}

// flags registers what Run parses: -namespace, -purge and the client
// options.
func (c *JobStopCommand) flags() *flag.FlagSet {
	fs := c.FlagSet("job stop")
	c.namespaceFlag(fs)
	fs.BoolVar(&c.purge, "purge", false, "delete the job and every version of it")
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
