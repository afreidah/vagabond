// -------------------------------------------------------------------------------
// vagabond job revert
//
// Author: Alex Freidah
//
// Registers an earlier version of a job's source again, as a new version, so
// history only moves forward. The source is checked as on any register.
// -------------------------------------------------------------------------------

package cli

import (
	"context"
	"flag"

	"github.com/posener/complete"
)

// JobRevertCommand implements `vagabond job revert`.
type JobRevertCommand struct {
	*Meta

	version int64
}

// Synopsis returns the one-line description shown in help listings.
func (c *JobRevertCommand) Synopsis() string {
	return "Register an earlier version of a job again"
}

// Help returns the full usage text.
func (c *JobRevertCommand) Help() string {
	text := `
Usage: vagabond job revert [options] -version <n> <name>

  Registers the source of an earlier version of a job again, as job register
  would the same file: it becomes a new version, and the job is unchanged when
  that source is already current. A stopped job is registered again, a service
  is redeployed and a periodic job launches on that version's schedule.

  vagabond job status lists the versions, and vagabond job inspect prints one.

Revert Options:

  -version <n>
    The version to register again. Required.

  -namespace <name>
    Defaults to $VAGABOND_NAMESPACE, then "default".
`

	return clientHelp(text)
}

// Run reads the version's source and registers it, reporting the version the
// job is at.
func (c *JobRevertCommand) Run(args []string) int {
	client, names := c.connect(c.flags(), args, oneArg("<name>"), c.Help())
	if client == nil {
		return ExitFailure
	}

	if c.version < 1 {
		return c.Errorf("Error: -version must name the version to register again\n\n%s", c.Help())
	}

	ctx := context.Background()

	v, err := client.JobSource(ctx, c.namespace, names[0], c.version)
	if err != nil {
		return c.apiFailure(err)
	}

	return c.register(ctx, client, v.Source)
}

// flags registers what Run parses: -version, -namespace and the client
// options.
func (c *JobRevertCommand) flags() *flag.FlagSet {
	fs := c.FlagSet("job revert")
	fs.Int64Var(&c.version, "version", 0, "the version to register again")
	c.namespaceFlag(fs)
	c.clientFlags(fs)

	return fs
}

// AutocompleteArgs completes the name of a job registered on the server.
func (c *JobRevertCommand) AutocompleteArgs() complete.Predictor {
	return c.fromServer(c.flags, c.jobNames)
}

// AutocompleteFlags completes the flags Run parses.
func (c *JobRevertCommand) AutocompleteFlags() complete.Flags {
	return completeFlags(c.flags(), nil)
}
