// -------------------------------------------------------------------------------
// vagabond dispatch cancel
//
// Author: Alex Freidah
//
// Cancels one run by its dispatch ID, wherever it stands, so a run found with
// dispatch list can be stopped without the terminal that started it.
// -------------------------------------------------------------------------------

package cli

import (
	"context"
	"flag"
	"fmt"

	"github.com/posener/complete"
)

// DispatchCancelCommand implements `vagabond dispatch cancel`.
type DispatchCancelCommand struct {
	*Meta
}

// Synopsis returns the one-line description shown in help listings.
func (c *DispatchCancelCommand) Synopsis() string {
	return "Cancel a running dispatch"
}

// Help returns the full usage text.
func (c *DispatchCancelCommand) Help() string {
	text := `
Usage: vagabond dispatch cancel [options] <id>

  Cancels a dispatch, the run of a job that job run and job dispatch start and
  name first, as Ctrl-C on job run does: its tasks are stopped and it ends
  unanswered. A dispatch that already ended is left as it is.

  The server holding the run stops it, at once when that is the server asked
  or one it has joined, and otherwise within 20 seconds; dispatch status shows
  when it has ended.
`

	return clientHelp(text)
}

// Run cancels the dispatch and says whether it has ended or is stopping.
func (c *DispatchCancelCommand) Run(args []string) int {
	client, ids := c.connect(c.flags(), args, oneArg("<id>"), c.Help())
	if client == nil {
		return ExitFailure
	}

	d, err := client.CancelDispatch(context.Background(), ids[0])
	if err != nil {
		return c.apiFailure(err)
	}

	if d.Ended != nil {
		c.Ui.Output(fmt.Sprintf("Dispatch %s ended %s.", d.DispatchID, d.State))
	} else {
		c.Ui.Output(fmt.Sprintf("Cancel of dispatch %s requested; the server holding it stops it within 20 seconds. "+
			"Follow it with vagabond dispatch status %s.", d.DispatchID, d.DispatchID))
	}

	return ExitSuccess
}

// flags registers what Run parses: the client options.
func (c *DispatchCancelCommand) flags() *flag.FlagSet {
	fs := c.FlagSet("dispatch cancel")
	c.clientFlags(fs)

	return fs
}

// AutocompleteArgs completes the ID of one of the namespace's recent
// dispatches.
func (c *DispatchCancelCommand) AutocompleteArgs() complete.Predictor {
	return c.fromServer(c.flags, c.dispatchIDs)
}

// AutocompleteFlags completes the flags Run parses.
func (c *DispatchCancelCommand) AutocompleteFlags() complete.Flags {
	return completeFlags(c.flags(), nil)
}
