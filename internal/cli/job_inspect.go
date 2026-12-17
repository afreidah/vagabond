// -------------------------------------------------------------------------------
// vagabond job inspect
//
// Author: Alex Freidah
//
// Prints one registered version of a job's source exactly as it was stored,
// the current version by default, so two versions can be compared with diff.
// -------------------------------------------------------------------------------

package cli

import (
	"context"
	"flag"
	"io"

	"github.com/posener/complete"
)

// JobInspectCommand implements `vagabond job inspect`.
type JobInspectCommand struct {
	*Meta

	version int64
}

// Synopsis returns the one-line description shown in help listings.
func (c *JobInspectCommand) Synopsis() string {
	return "Print the source of a registered job version"
}

// Help returns the full usage text.
func (c *JobInspectCommand) Help() string {
	text := `
Usage: vagabond job inspect [options] <name>

  Prints the source of one version of a registered job exactly as it was
  registered, the current version by default. vagabond job status lists the
  versions. A stopped job's versions can still be read.

  Comparing two versions:

    $ diff <(vagabond job inspect -version 3 build) <(vagabond job inspect build)

Inspect Options:

  -version <n>
    The version to print. Defaults to the current version.

  -namespace <name>
    Defaults to $VAGABOND_NAMESPACE, then "default".
`

	return clientHelp(text)
}

// Run prints the version's source to standard output as it was registered.
func (c *JobInspectCommand) Run(args []string) int {
	client, names := c.connect(c.flags(), args, oneArg("<name>"), c.Help())
	if client == nil {
		return ExitFailure
	}

	v, err := client.JobSource(context.Background(), c.namespace, names[0], c.version)
	if err != nil {
		return c.apiFailure(err)
	}

	if _, err := io.WriteString(c.Stdout, v.Source); err != nil {
		return c.Errorf("Error: %s", err)
	}

	return ExitSuccess
}

// flags registers what Run parses: -version, -namespace and the client
// options.
func (c *JobInspectCommand) flags() *flag.FlagSet {
	fs := c.FlagSet("job inspect")
	fs.Int64Var(&c.version, "version", 0, "the version to print")
	c.namespaceFlag(fs)
	c.clientFlags(fs)

	return fs
}

// AutocompleteArgs completes the name of a job registered on the server.
func (c *JobInspectCommand) AutocompleteArgs() complete.Predictor {
	return c.fromServer(c.flags, c.jobNames)
}

// AutocompleteFlags completes the flags Run parses.
func (c *JobInspectCommand) AutocompleteFlags() complete.Flags {
	return completeFlags(c.flags(), nil)
}
