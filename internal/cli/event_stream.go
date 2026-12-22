// -------------------------------------------------------------------------------
// vagabond event stream
//
// Author: Alex Freidah
//
// Prints a namespace's events as the server writes them, one line each, until
// interrupted: jobs registered and stopped, runs started and ended,
// executions and deployments changing state. -index resumes from the last
// index a reader saw.
// -------------------------------------------------------------------------------

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/posener/complete"

	"github.com/afreidah/vagabond/internal/api"
	"github.com/afreidah/vagabond/internal/events"
)

// EventStreamCommand implements `vagabond event stream`.
type EventStreamCommand struct {
	*Meta

	topics string
	filter api.EventFilter
	json   bool
}

// Synopsis returns the one-line description shown in help listings.
func (c *EventStreamCommand) Synopsis() string {
	return "Print events as they happen"
}

// Help returns the full usage text.
func (c *EventStreamCommand) Help() string {
	text := `
Usage: vagabond event stream [options]

  Prints the namespace's events as they happen, one line each, until
  interrupted: the index, time, topic, job, key and state and, for a
  failure, why. The key is the dispatch, execution or deployment ID, or the
  job's name. An execution's state follows its task and is followed by the
  provider, or provider/node, it runs on; a deployment's is followed by its
  provider; a run's start is followed by its metadata as key=value pairs.
  Events from every server sharing the store arrive in one order.

  Resuming after the last index seen:

    $ vagabond event stream -index 4182

Stream Options:

  -namespace <name>
    Defaults to $VAGABOND_NAMESPACE, then "default".

  -topic <topics>
    Only events of the topics, comma-separated: job, dispatch, execution
    and deployment.

  -job <name>
    Only the job's events.

  -index <n>
    Start after index n; 0 prints every event still kept. Without it, only
    events written from now on. Events older than the server's
    event_retention are gone, and resuming from before them is refused.

  -json
    Print each event as a JSON object.
`

	return clientHelp(text)
}

// Run prints each event the flags pick until interrupted or the server shuts
// down.
func (c *EventStreamCommand) Run(args []string) int {
	client, _ := c.connect(c.flags(), args, noArgs, c.Help())
	if client == nil {
		return ExitFailure
	}

	if c.topics != "" {
		c.filter.Topics = strings.Split(c.topics, ",")
	}

	ctx, stop := interruptible()
	defer stop()

	err := c.print(ctx, client)

	switch {
	case errors.Is(err, context.Canceled):
		return ExitSuccess
	case err != nil:
		return c.apiFailure(err)
	}

	return ExitSuccess
}

// print opens the event stream and writes each event to stdout, as JSON with
// -json or else as a line, until the server ends the stream or ctx ends.
func (c *EventStreamCommand) print(ctx context.Context, client *api.Client) error {
	stream, err := client.OpenEvents(ctx, c.namespace, c.filter)
	if err != nil {
		return err
	}

	defer func() { _ = stream.Close() }()

	enc := json.NewEncoder(c.Stdout)

	for {
		e, err := stream.Next()

		switch {
		case errors.Is(err, io.EOF):
			return nil
		case err != nil:
			return err
		case c.json:
			err = enc.Encode(e)
		default:
			_, err = fmt.Fprintln(c.Stdout, eventLine(e))
		}

		if err != nil {
			return err
		}
	}
}

// eventLine renders an event as its index, time, topic, job and key, then the
// state, after an execution's task and before where it runs, then a run's
// metadata and the detail when there are any.
func eventLine(e *api.Event) string {
	state := strings.TrimSpace(e.Task + " " + e.State)
	if e.Provider != "" {
		state += " on " + where(e.Provider, e.Node)
	}

	line := fmt.Sprintf("%d  %s  %s  %s  %s  %s", e.Index, stamp(e.Time), e.Topic, e.Job, e.Key, state)

	meta := metaFlags(e.Meta)
	for _, extra := range []string{meta.String(), e.Detail} {
		if extra != "" {
			line += "  " + extra
		}
	}

	return line
}

// flags registers what Run parses: -namespace, -topic, -job, -index, -json
// and the client options.
func (c *EventStreamCommand) flags() *flag.FlagSet {
	fs := c.FlagSet("event stream")
	c.namespaceFlag(fs)
	fs.StringVar(&c.topics, "topic", "", "only events of the topics, comma-separated")
	fs.StringVar(&c.filter.Job, "job", "", "only the job's events")
	fs.Int64Var(&c.filter.Index, "index", -1, "start after the index")
	fs.BoolVar(&c.json, "json", false, "print each event as a JSON object")
	c.clientFlags(fs)

	return fs
}

// AutocompleteArgs completes nothing, since the command takes no argument.
func (c *EventStreamCommand) AutocompleteArgs() complete.Predictor {
	return complete.PredictNothing
}

// AutocompleteFlags completes the flags Run parses, with -job from the server
// and -topic from the topics.
func (c *EventStreamCommand) AutocompleteFlags() complete.Flags {
	return completeFlags(c.flags(), complete.Flags{
		"-job":   c.fromServer(c.flags, c.jobNames),
		"-topic": states(events.Topics()),
	})
}
