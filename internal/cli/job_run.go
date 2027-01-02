// -------------------------------------------------------------------------------
// vagabond job run
//
// Author: Alex Freidah
//
// Runs a job file on the server and waits for it. The selection is the same one
// job plan prints, because the server calls the same admission and ranking for
// both. Nothing is registered; job register and job dispatch are the path for a
// job that runs again by name.
// -------------------------------------------------------------------------------

package cli

import (
	"flag"

	"github.com/posener/complete"

	"github.com/afreidah/vagabond/internal/api"
)

// JobRunCommand implements `vagabond job run`.
type JobRunCommand struct {
	*Meta

	noLogs bool
}

// Synopsis returns the one-line description shown in help listings.
func (c *JobRunCommand) Synopsis() string {
	return "Run a job on the best available provider"
}

// Help returns the full usage text.
func (c *JobRunCommand) Help() string {
	text := `
Usage: vagabond job run [options] <path>

  Sends a job to the server, which dispatches it to the best provider, and
  waits for it to finish. The job is not registered. A job with a periodic
  block is refused: register it with vagabond job register, and its schedule
  launches it. So is a service, which is deployed once registered.

  Tasks run in the order they are declared, and the job stops at the first one
  that fails. A provider that fails to give an answer is abandoned and the next
  eligible one is tried, as far as the task's retry block allows. A task that
  ran and exited non-zero is an answer, not an outage, and is never retried
  elsewhere.

  Each task's output streams to stdout while it runs, on providers that can
  stream it (Cloud Run and agent pools); on others it is printed when the task
  finishes. Progress goes to stderr, so redirecting stdout captures the build
  alone.

  Interrupting the command stops the execution on the provider before exiting.

  Reads from standard input when the path is "-".

  Run will return one of the following exit codes:
    * 0: Every task ran and exited zero.
    * 1: A task ran and failed, or the job could not be sent.
    * 2: The work never ran or did not finish: nothing was eligible, every
         provider failed, or the run was interrupted.

Run Options:

  -meta <key>=<value>
    Supply job metadata, repeatable. Values are substituted into the job before
    it is dispatched, and each task receives VAGABOND_META_<KEY>.

  -namespace <name>
    The namespace to run in, for a job that names none. Defaults to
    $VAGABOND_NAMESPACE, then "default". A job naming a different one is an
    error.

  -no-logs
    Do not print the task's output. The exit status is still reported.

  -payload <path>
    Send the file's contents as the run's payload, which its templates read
    with {{ payload }}, at most 256 KiB. Reads from standard input for "-",
    when the job file is not read from there too.
`

	return clientHelp(text)
}

// Run validates the job file, sends it, and follows the run to its end.
func (c *JobRunCommand) Run(args []string) int {
	client, paths := c.connect(c.flags(), args, oneArg("<path>"), c.Help())
	if client == nil {
		return ExitFailure
	}

	if paths[0] == stdinPath && c.payload == stdinPath {
		return c.Errorf("the job file and -payload cannot both be read from standard input")
	}

	in, err := c.input()
	if err != nil {
		return c.Errorf("%s", err)
	}

	src, _, code := c.checkJob(paths[0], in)
	if src == nil {
		return code
	}

	// Interrupt stops the execution too, so no container is left billing
	ctx, stop := interruptible()
	defer stop()

	// Sent again while the server refuses it as busy
	started, err := c.retrying(client).Run(ctx, c.namespace, api.RunRequest{Source: string(src), Input: api.Input(in)})
	if err != nil {
		return c.apiFailure(err)
	}

	return c.follow(ctx, client, started, c.noLogs)
}

// flags registers what Run parses: -meta, -payload, -no-logs, -namespace and
// the client options.
func (c *JobRunCommand) flags() *flag.FlagSet {
	fs := c.FlagSet("job run")
	c.metaFlag(fs)
	c.payloadFlag(fs)
	fs.BoolVar(&c.noLogs, "no-logs", false, "do not print the task's output")
	c.namespaceFlag(fs)
	c.clientFlags(fs)

	return fs
}

// AutocompleteArgs completes a job file.
func (c *JobRunCommand) AutocompleteArgs() complete.Predictor {
	return jobFiles
}

// AutocompleteFlags completes the flags Run parses.
func (c *JobRunCommand) AutocompleteFlags() complete.Flags {
	return completeFlags(c.flags(), nil)
}
