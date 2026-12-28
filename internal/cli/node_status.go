// -------------------------------------------------------------------------------
// vagabond node status
//
// Author: Alex Freidah
//
// Lists the agent nodes connected now to the server asked or to the servers it
// joined. Each row shows the node's pool, the server it is connected to,
// whether it takes new work, what it may use, and how much of that its
// running workloads have taken.
// -------------------------------------------------------------------------------

package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/posener/complete"

	"github.com/afreidah/vagabond/internal/api"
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

  Lists the agent nodes connected now, by name, with what each may use and
  how much its running workloads have taken. It includes the nodes on other
  servers this server has joined, and SERVER names the server each node is
  connected to. A node that loses its connection leaves the list until it
  reconnects.

  STATUS is enabled for a node that takes new work, disabled for one an
  operator turned off with vagabond node disable or node drain, and draining
  while workloads that a drain will stop still run on it.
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

	c.Ui.Output(nodeTable(nodes))

	return ExitSuccess
}

// nodeTable renders one row per node, in the order the server lists them, its
// executors joined into one column, each the agent cannot reach marked
// unavailable. Below the table, one line per such executor says why.
func nodeTable(nodes []api.NodeListStub) string {
	var reasons []string

	table := columns(func(w io.Writer) {
		_, _ = fmt.Fprintln(w,
			"NAME\tPOOL\tSTATUS\tSERVER\tADDRESS\tARCH\tEXECUTORS\tCPU USED\tMEMORY USED\tWORKLOADS\tCONNECTED")

		for i := range nodes {
			n := &nodes[i]
			executors := slices.Clone(n.Executors)

			// Marked in the column, the reason kept for below the table.
			for j, name := range executors {
				if reason, ok := n.Unavailable[name]; ok {
					executors[j] += "(unavailable)"
					reasons = append(reasons, fmt.Sprintf("%s: %s is unavailable: %s", n.Name, name, reason))
				}
			}

			_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%d/%dm\t%d/%dMiB\t%d\t%s\n",
				n.Name, n.Pool, nodeState(n), n.Server, n.Address, n.Architecture, strings.Join(executors, ","),
				n.UsedCPU, n.CPU, n.UsedMemory, n.Memory, n.Executions, stamp(n.Connected))
		}
	})

	if len(reasons) == 0 {
		return table
	}

	return table + "\n\n" + strings.Join(reasons, "\n")
}

// nodeState is whether a node takes new work: enabled, disabled by an
// operator, or draining while workloads a drain will stop still run on it.
func nodeState(n *api.NodeListStub) string {
	switch {
	case n.Disabled == nil:
		return "enabled"
	case n.Disabled.Deadline != nil && n.Executions > 0:
		return "draining"
	default:
		return "disabled"
	}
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
