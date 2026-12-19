// -------------------------------------------------------------------------------
// vagabond job register
//
// Author: Alex Freidah
//
// Stores a job on the server so it can be dispatched by name. Nothing runs
// now; a periodic job launches on its schedule, and its next launch is
// printed, and a service is deployed. A new version is made only when the job
// changed.
//
// Validated in full before sending, with each declared ${meta.key} standing as
// its own text: the values arrive at dispatch, and a reference to an undeclared
// key is caught here rather than then.
// -------------------------------------------------------------------------------

package cli

import (
	"context"
	"flag"
	"fmt"
	"time"

	"github.com/posener/complete"

	"github.com/afreidah/vagabond/internal/api"
)

// JobRegisterCommand implements `vagabond job register`.
type JobRegisterCommand struct {
	*Meta
}

// Synopsis returns the one-line description shown in help listings.
func (c *JobRegisterCommand) Synopsis() string {
	return "Store a job so it can be dispatched by name"
}

// Help returns the full usage text.
func (c *JobRegisterCommand) Help() string {
	text := `
Usage: vagabond job register [options] <path>

  Stores the job in the file on the server so it can be dispatched by name.
  Nothing runs now.

  A job with a periodic block launches on its schedule from then on, and the
  time of its next launch is printed. Its first launch is the first time a
  cron matches after it is registered, never one that has already passed.

  A service is deployed to every provider job plan lists for it, and each
  newer version replaces the last. vagabond job status shows its deployments.
  It answers at its hostnames once a deployment is ready.

  A new version is made only when the job changed. Registering a stopped job
  makes a new version and makes it dispatchable again.

  The job is validated in full. Its declared metadata stands as written, since
  the values are supplied at dispatch.

  Reads from standard input when the path is "-".

Register Options:

  -namespace <name>
    The namespace to register in, for a job that names none. Defaults to
    $VAGABOND_NAMESPACE, then "default".
`

	return clientHelp(text)
}

// Run validates the job file and registers it, reporting whether it made a new
// version.
func (c *JobRegisterCommand) Run(args []string) int {
	client, paths := c.connect(c.flags(), args, oneArg("<path>"), c.Help())
	if client == nil {
		return ExitFailure
	}

	src, code := c.checkRegister(paths[0])
	if src == nil {
		return code
	}

	return c.register(context.Background(), client, string(src))
}

// register stores src as a job's new version when it changed, and reports
// what the job plugins warned of, the version it is at and, for a periodic
// job, when it next launches.
func (m *Meta) register(ctx context.Context, client *api.Client, src string) int {
	registered, err := client.Register(ctx, m.namespace, src)
	if err != nil {
		return m.apiFailure(err)
	}

	m.warnAll(registered.Warnings)

	if registered.Changed {
		m.Ui.Output(fmt.Sprintf("Job %q registered as version %d in namespace %q.",
			registered.Name, registered.Version, registered.Namespace))
	} else {
		m.Ui.Output(fmt.Sprintf("Job %q is unchanged at version %d in namespace %q.",
			registered.Name, registered.Version, registered.Namespace))
	}

	if registered.NextLaunch != nil {
		m.Ui.Output(fmt.Sprintf("Next launch: %s.", when(*registered.NextLaunch, time.Now())))
	}

	return ExitSuccess
}

// flags registers what Run parses: -namespace and the client options.
func (c *JobRegisterCommand) flags() *flag.FlagSet {
	fs := c.FlagSet("job register")
	c.namespaceFlag(fs)
	c.clientFlags(fs)

	return fs
}

// AutocompleteArgs completes a job file.
func (c *JobRegisterCommand) AutocompleteArgs() complete.Predictor {
	return jobFiles
}

// AutocompleteFlags completes the flags Run parses.
func (c *JobRegisterCommand) AutocompleteFlags() complete.Flags {
	return completeFlags(c.flags(), nil)
}
