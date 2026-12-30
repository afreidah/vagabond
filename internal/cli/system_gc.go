// -------------------------------------------------------------------------------
// vagabond system gc
//
// Author: Alex Freidah
//
// Has the server delete what finished runs left behind past its retention at
// once, rather than at its next hourly pass, and says how much went.
// -------------------------------------------------------------------------------

package cli

import (
	"context"
	"flag"
	"strconv"

	"github.com/posener/complete"
)

// SystemGCCommand implements `vagabond system gc`.
type SystemGCCommand struct {
	*Meta
}

// Synopsis returns the one-line description shown in help listings.
func (c *SystemGCCommand) Synopsis() string {
	return "Delete old executions now"
}

// Help returns the full usage text.
func (c *SystemGCCommand) Help() string {
	text := `
Usage: vagabond system gc [options]

  Deletes what finished runs left behind past the server's retention, in
  every namespace, as the server does every hour: the output of executions
  that ended more than log_retention ago (7 days by default), dispatches
  done more than execution_retention ago (30 days by default) with their
  executions, events written more than event_retention ago (7 days by
  default), and, on a server with a cache block, caches saved more than its
  max_age ago (7 days by default). Prints how many of each it deleted. Needs
  a management token on a server that declares tokens.
`

	return clientHelp(text)
}

// Run has the server collect, and prints how many executions lost their
// output and how many dispatches, executions, events and caches were deleted.
func (c *SystemGCCommand) Run(args []string) int {
	client, _ := c.connect(c.flags(), args, noArgs, c.Help())
	if client == nil {
		return ExitFailure
	}

	got, err := client.CollectGarbage(context.Background())
	if err != nil {
		return c.apiFailure(err)
	}

	c.Ui.Output(fields([][2]string{
		{"Output deleted", strconv.Itoa(got.Logs)},
		{"Dispatches deleted", strconv.Itoa(got.Dispatches)},
		{"Executions deleted", strconv.Itoa(got.Executions)},
		{"Events deleted", strconv.Itoa(got.Events)},
		{"Caches deleted", strconv.Itoa(got.Caches)},
	}))

	return ExitSuccess
}

// flags registers what Run parses: the client options.
func (c *SystemGCCommand) flags() *flag.FlagSet {
	fs := c.FlagSet("system gc")
	c.clientFlags(fs)

	return fs
}

// AutocompleteArgs completes nothing, since the command takes no argument.
func (c *SystemGCCommand) AutocompleteArgs() complete.Predictor {
	return complete.PredictNothing
}

// AutocompleteFlags completes the flags Run parses.
func (c *SystemGCCommand) AutocompleteFlags() complete.Flags {
	return completeFlags(c.flags(), nil)
}
