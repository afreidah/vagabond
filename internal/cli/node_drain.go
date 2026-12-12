// -------------------------------------------------------------------------------
// vagabond node drain
//
// Author: Alex Freidah
//
// Takes an agent node out of service: no new work goes to it, and the
// workloads still running on it once the deadline passes are stopped, so
// their jobs can run elsewhere.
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

// NodeDrainCommand implements `vagabond node drain`.
type NodeDrainCommand struct {
	*Meta

	deadline time.Duration
}

// Synopsis returns the one-line description shown in help listings.
func (c *NodeDrainCommand) Synopsis() string {
	return "Take a node out of service, stopping its workloads after a deadline"
}

// Help returns the full usage text.
func (c *NodeDrainCommand) Help() string {
	text := `
Usage: vagabond node drain [options] <name>

  Stops new work going to an agent node connected to the server asked, as
  vagabond node disable does, and stops the workloads still running on it
  once -deadline has passed. Each one stopped ends cancelled, and its job runs
  on another node or provider where its retry block allows a reroute. A
  workload that ends before the deadline keeps its outcome. Needs a
  management token on a server that declares tokens.

  The node stays disabled once its workloads are gone, until vagabond node
  enable turns it back on and ends the drain. Draining it again replaces the
  deadline. vagabond node status shows it draining while workloads the drain
  will stop still run on it.

Drain Options:

  -deadline=<duration>
    How long the node's workloads have to finish, such as 30m or 2h; 0 stops
    them at once. Defaults to 1h.
`

	return clientHelp(text)
}

// Run drains the named node and says when what still runs on it is stopped.
func (c *NodeDrainCommand) Run(args []string) int {
	client, names := c.connect(c.flags(), args, oneArg("<name>"), c.Help())
	if client == nil {
		return ExitFailure
	}

	if c.deadline < 0 {
		return c.Errorf("Invalid -deadline %s: use a duration of 0 or more.", c.deadline)
	}

	n, err := client.DrainNode(context.Background(), names[0], c.deadline)
	if err != nil {
		return c.apiFailure(err)
	}

	c.Ui.Output(fmt.Sprintf("Node %q is draining: workloads still running at %s will be stopped.",
		n.Name, when(*n.Disabled.Deadline, time.Now())))

	return ExitSuccess
}

// flags registers what Run parses: -deadline and the client options.
func (c *NodeDrainCommand) flags() *flag.FlagSet {
	fs := c.FlagSet("node drain")
	fs.DurationVar(&c.deadline, "deadline", api.DefaultDrainDeadline, "how long the node's workloads have to finish")
	c.clientFlags(fs)

	return fs
}

// AutocompleteArgs completes the name of a node connected to the server.
func (c *NodeDrainCommand) AutocompleteArgs() complete.Predictor {
	return c.fromServer(c.flags, c.nodeNames)
}

// AutocompleteFlags completes the flags Run parses.
func (c *NodeDrainCommand) AutocompleteFlags() complete.Flags {
	return completeFlags(c.flags(), nil)
}
