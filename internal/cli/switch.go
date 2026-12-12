// -------------------------------------------------------------------------------
// vagabond provider disable / enable, vagabond node disable / enable
//
// Author: Alex Freidah
//
// Turns a provider or an agent node off and on through the API, for every
// server sharing the store. One command type serves all four: its kind holds
// what differs between a provider and a node, and enable picks the call and
// the help.
// -------------------------------------------------------------------------------

package cli

import (
	"context"
	"flag"
	"fmt"

	"github.com/posener/complete"

	"github.com/afreidah/vagabond/internal/api"
)

// -------------------------------------------------------------------------
// HELP
// -------------------------------------------------------------------------

const (
	providerDisableHelp = `
Usage: vagabond provider disable [options] <name>

  Stops new work going to a provider, on every server sharing the store.
  Executions already running on it are left to finish. A plan rejects it as
  provider-disabled, saying when it was disabled and by whom: the name of
  your token or, on a server without tokens, the common name on your client
  certificate. Needs a management token on a server that declares tokens.

  The provider stays disabled across restarts until it is enabled again.
  Disabling it again keeps the first time and name. Servers other than the
  one asked see the change within 5 seconds.
`

	providerEnableHelp = `
Usage: vagabond provider enable [options] <name>

  Lets new work go to a provider that vagabond provider disable turned off, on
  every server sharing the store.

  A provider turned off with enabled = false in the configuration file is
  refused, since only the file can turn it back on. Needs a management token
  on a server that declares tokens.
`

	nodeDisableHelp = `
Usage: vagabond node disable [options] <name>

  Stops new work going to an agent node connected to the server asked, on
  every server sharing the store. Workloads already running on it are left to
  finish. A plan rejects it as node-disabled, saying when it was disabled and
  by whom: the name of your token or, on a server without tokens, the common
  name on your client certificate. Needs a management token on a server that
  declares tokens.

  The node stays disabled across its reconnects and the server's restarts
  until it is enabled again. Disabling it again keeps the first time and name,
  and any drain. Servers other than the one asked see the change within 5
  seconds.
`

	nodeEnableHelp = `
Usage: vagabond node enable [options] <name>

  Lets new work go to an agent node that vagabond node disable or vagabond
  node drain turned off, on every server sharing the store, and ends its
  drain. The node must be connected to the server asked. Needs a management
  token on a server that declares tokens.
`
)

// -------------------------------------------------------------------------
// KINDS
// -------------------------------------------------------------------------

// switchable is what differs between turning a provider and a node off and
// on: what it is called, the help of each command, the names completion
// offers, and the call, which answers with the state it is left in.
type switchable struct {
	noun        string
	label       string
	disableHelp string
	enableHelp  string
	names       func(m *Meta, ctx context.Context, client *api.Client) ([]string, error)
	turn        func(ctx context.Context, client *api.Client, name string, enable bool) (string, error)
}

// providers turns a configured provider off and on.
var providers = &switchable{
	noun:        "provider",
	label:       "Provider",
	disableHelp: providerDisableHelp,
	enableHelp:  providerEnableHelp,
	names:       (*Meta).providerList,
	turn: func(ctx context.Context, client *api.Client, name string, enable bool) (string, error) {
		turn := client.DisableProvider
		if enable {
			turn = client.EnableProvider
		}

		p, err := turn(ctx, name)
		if err != nil {
			return "", err
		}

		return providerState(p), nil
	},
}

// agentNodes turns a connected agent node off and on.
var agentNodes = &switchable{
	noun:        "node",
	label:       "Node",
	disableHelp: nodeDisableHelp,
	enableHelp:  nodeEnableHelp,
	names:       (*Meta).nodeNames,
	turn: func(ctx context.Context, client *api.Client, name string, enable bool) (string, error) {
		turn := client.DisableNode
		if enable {
			turn = client.EnableNode
		}

		n, err := turn(ctx, name)
		if err != nil {
			return "", err
		}

		return nodeState(n), nil
	},
}

// -------------------------------------------------------------------------
// COMMAND
// -------------------------------------------------------------------------

// SwitchCommand implements `vagabond provider disable` and `vagabond node
// disable` and, with enable set, their enable counterparts, for its kind.
type SwitchCommand struct {
	*Meta
	kind   *switchable
	enable bool
}

// Synopsis returns the one-line description shown in help listings, for
// whichever of the four this command is.
func (c *SwitchCommand) Synopsis() string {
	if c.enable {
		return "Let new work go to a disabled " + c.kind.noun
	}

	return "Stop new work going to a " + c.kind.noun
}

// Help returns the full usage text, for whichever of the four this command
// is.
func (c *SwitchCommand) Help() string {
	if c.enable {
		return clientHelp(c.kind.enableHelp)
	}

	return clientHelp(c.kind.disableHelp)
}

// Run turns the named provider or node off, or on when enable is set, and
// says how it stands afterwards.
func (c *SwitchCommand) Run(args []string) int {
	client, names := c.connect(c.flags(), args, oneArg("<name>"), c.Help())
	if client == nil {
		return ExitFailure
	}

	state, err := c.kind.turn(context.Background(), client, names[0], c.enable)
	if err != nil {
		return c.apiFailure(err)
	}

	c.Ui.Output(fmt.Sprintf("%s %q is now %s.", c.kind.label, names[0], state))

	return ExitSuccess
}

// flags registers what Run parses: the client options.
func (c *SwitchCommand) flags() *flag.FlagSet {
	verb := " disable"
	if c.enable {
		verb = " enable"
	}

	fs := c.FlagSet(c.kind.noun + verb)
	c.clientFlags(fs)

	return fs
}

// AutocompleteArgs completes the name of a provider the server configures or
// a node connected to it.
func (c *SwitchCommand) AutocompleteArgs() complete.Predictor {
	return c.fromServer(c.flags, func(ctx context.Context, client *api.Client) ([]string, error) {
		return c.kind.names(c.Meta, ctx, client)
	})
}

// AutocompleteFlags completes the flags Run parses.
func (c *SwitchCommand) AutocompleteFlags() complete.Flags {
	return completeFlags(c.flags(), nil)
}
