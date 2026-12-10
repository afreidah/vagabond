// -------------------------------------------------------------------------------
// vagabond node status
//
// Author: Alex Freidah
//
// The agent nodes connected to a server now: their pool, what they may use,
// and how much of it their running workloads have taken.
// -------------------------------------------------------------------------------

package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/posener/complete"
)

// NodeStatusCommand implements `vagabond node status`.
type NodeStatusCommand struct {
	*Meta
}

// Synopsis returns the one-line description shown in help listings.
func (c *NodeStatusCommand) Synopsis() string {
	return "List the connected agent nodes"
}

// Help returns the full usage text.
func (c *NodeStatusCommand) Help() string {
	text := `
Usage: vagabond node status [options]

  Lists the agent nodes connected to the server now, by name, with what each
  may use and how much its running workloads have taken. A node that loses its
  connection leaves the list until it reconnects.
`

	return clientHelp(text)
}

// Run lists the connected nodes as a table, or says there are none.
func (c *NodeStatusCommand) Run(args []string) int {
	client, _ := c.connect(c.flags(), args, noArgs, c.Help())
	if client == nil {
		return ExitFailure
	}

	nodes, err := client.Nodes(context.Background())
	if err != nil {
		return c.apiFailure(err)
	}

	if len(nodes) == 0 {
		c.Ui.Output("No agent nodes are connected.")

		return ExitSuccess
	}

	c.Ui.Output(columns(func(w io.Writer) {
		_, _ = fmt.Fprintln(w, "NAME\tPOOL\tADDRESS\tARCH\tEXECUTORS\tCPU USED\tMEMORY USED\tWORKLOADS\tCONNECTED")

		// One row per node, its executors joined into one column.
		for i := range nodes {
			n := &nodes[i]
			_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%d/%dm\t%d/%dMiB\t%d\t%s\n",
				n.Name, n.Pool, n.Address, n.Architecture, strings.Join(n.Executors, ","),
				n.UsedCPU, n.CPU, n.UsedMemory, n.Memory, n.Executions, stamp(n.Connected))
		}
	}))

	return ExitSuccess
}

// flags registers what Run parses: the client options.
func (c *NodeStatusCommand) flags() *flag.FlagSet {
	fs := c.FlagSet("node status")
	c.clientFlags(fs)

	return fs
}

// AutocompleteArgs completes nothing, since the command takes no argument.
func (c *NodeStatusCommand) AutocompleteArgs() complete.Predictor {
	return complete.PredictNothing
}

// AutocompleteFlags completes the flags Run parses.
func (c *NodeStatusCommand) AutocompleteFlags() complete.Flags {
	return completeFlags(c.flags(), nil)
}
