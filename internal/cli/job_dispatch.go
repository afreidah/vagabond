// -------------------------------------------------------------------------------
// vagabond job dispatch
//
// Author: Alex Freidah
//
// Runs a registered job's current version by name on the server, and waits for
// it, reporting as job run does. A job that is not parameterized takes no
// metadata or payload, and a parameterized one refuses keys it did not
// declare, requires the ones it marked required, and takes a payload as its
// parameterized block allows.
// -------------------------------------------------------------------------------

package cli

import (
	"flag"

	"github.com/posener/complete"

	"github.com/afreidah/vagabond/internal/api"
)

// JobDispatchCommand implements `vagabond job dispatch`.
type JobDispatchCommand struct {
	*Meta

	noLogs bool
}

// Synopsis returns the one-line description shown in help listings.
func (c *JobDispatchCommand) Synopsis() string {
	return "Run a registered job by name"
}

// Help returns the full usage text.
func (c *JobDispatchCommand) Help() string {
	text := `
Usage: vagabond job dispatch [options] <name>

  Runs the current version of a registered job and waits for it, exactly as
  job run does. Every execution records the job version and a dispatch ID
  shared by the run's tasks. A service is refused: it has no runs, only its
  deployments.

  A job without a parameterized block takes no metadata. A parameterized job
  refuses keys it does not declare in a meta block, and requires every key not
  marked optional. Each task receives VAGABOND_META_<KEY>; a key marked secret
  reads [redacted] in the dispatch record.

  A parameterized job takes a payload, which its templates read with
  {{ payload }}, unless its parameterized block sets payload = "forbidden",
  and requires one when it sets payload = "required". The payload is never
  stored.

  Exit codes are those of job run.

Dispatch Options:

  -meta <key>=<value>
    Supply job metadata, repeatable.

  -namespace <name>
    The namespace the job is registered in. Defaults to $VAGABOND_NAMESPACE,
    then "default".

  -no-logs
    Do not print the task's output. The exit status is still reported.

  -payload <path>
    Send the file's contents as the run's payload, at most 256 KiB. Reads
    from standard input for "-".
`

	return clientHelp(text)
}

// Run dispatches the named job's current version and follows the run to its
// end.
func (c *JobDispatchCommand) Run(args []string) int {
	client, names := c.connect(c.flags(), args, oneArg("<name>"), c.Help())
	if client == nil {
		return ExitFailure
	}

	in, err := c.input()
	if err != nil {
		return c.Errorf("%s", err)
	}

	ctx, stop := interruptible()
	defer stop()

	// Sent again while the server refuses it as busy
	started, err := c.retrying(client).Dispatch(ctx, c.namespace, names[0], api.DispatchRequest{Input: api.Input(in)})
	if err != nil {
		return c.apiFailure(err)
	}

	return c.follow(ctx, client, started, c.noLogs)
}

// flags registers what Run parses: -meta, -payload, -no-logs, -namespace and
// the client options.
func (c *JobDispatchCommand) flags() *flag.FlagSet {
	fs := c.FlagSet("job dispatch")
	c.metaFlag(fs)
	c.payloadFlag(fs)
	fs.BoolVar(&c.noLogs, "no-logs", false, "do not print the task's output")
	c.namespaceFlag(fs)
	c.clientFlags(fs)

	return fs
}

// AutocompleteArgs completes the name of a job registered on the server.
func (c *JobDispatchCommand) AutocompleteArgs() complete.Predictor {
	return c.fromServer(c.flags, c.jobNames)
}

// AutocompleteFlags completes the flags Run parses.
func (c *JobDispatchCommand) AutocompleteFlags() complete.Flags {
	return completeFlags(c.flags(), nil)
}
