// -------------------------------------------------------------------------------
// Shell Completion
//
// Author: Alex Freidah
//
// Completes each command's flags from the flag set it parses with, so the two
// cannot drift, and its names and IDs by asking the server the line names. A
// lookup that fails or runs long completes nothing, since a shell prompt has
// nowhere to show an error.
// -------------------------------------------------------------------------------

package cli

import (
	"context"
	"flag"
	"io"
	"os"
	"time"

	"github.com/posener/complete"

	"github.com/afreidah/vagabond/internal/api"
)

// -------------------------------------------------------------------------
// FLAGS AND FILES
// -------------------------------------------------------------------------

// jobFiles completes a job file argument.
var jobFiles = complete.PredictFiles("*.hcl")

// flagValues completes the values of flags several commands share, by name.
// Any other flag that takes a value completes nothing for it.
var flagValues = complete.Flags{
	"-config":     complete.PredictFiles("*"),
	"-containerd": complete.PredictFiles("*"),
	"-tls-ca":     complete.PredictFiles("*"),
	"-tls-cert":   complete.PredictFiles("*"),
	"-tls-key":    complete.PredictFiles("*"),
	"-data-dir":   complete.PredictDirs("*"),
	"-cni-path":   complete.PredictDirs("*"),
	"-log-level":  complete.PredictSet("debug", "info", "warn", "error"),
}

// completeFlags lists every flag fs parses. One that takes no value completes
// nothing after it, one in values or flagValues completes its values, and any
// other takes a value nothing can guess.
func completeFlags(fs *flag.FlagSet, values complete.Flags) complete.Flags {
	flags := complete.Flags{}

	fs.VisitAll(func(f *flag.Flag) {
		name := "-" + f.Name
		b, isBool := f.Value.(interface{ IsBoolFlag() bool })

		switch {
		case isBool && b.IsBoolFlag():
			flags[name] = complete.PredictNothing
		case values[name] != nil:
			flags[name] = values[name]
		case flagValues[name] != nil:
			flags[name] = flagValues[name]
		default:
			flags[name] = complete.PredictAnything
		}
	})

	return flags
}

// -------------------------------------------------------------------------
// SERVER LOOKUPS
// -------------------------------------------------------------------------

// lookupTimeout bounds a completion's request to the server, which the shell
// waits on with the prompt frozen.
const lookupTimeout = 2 * time.Second

// fromServer completes with what list returns from the server the line names.
// The words typed so far are parsed into flags, the command's own set, so
// -address, -namespace, the -tls options and their variables apply as they do
// when it runs.
func (m *Meta) fromServer(
	flags func() *flag.FlagSet, list func(context.Context, *api.Client) ([]string, error),
) complete.Predictor {
	return complete.PredictFunc(func(a complete.Args) []string {
		// A command without -namespace still lists in $VAGABOND_NAMESPACE
		m.namespace = os.Getenv(namespaceEnv)

		// A word the command would refuse leaves the flags before it parsed
		fs := flags()
		fs.SetOutput(io.Discard)
		_ = fs.Parse(a.Completed)

		client, err := m.client()
		if err != nil {
			return nil
		}

		ctx, cancel := context.WithTimeout(context.Background(), lookupTimeout)
		defer cancel()

		words, err := list(ctx, client)
		if err != nil {
			return nil
		}

		return words
	})
}

// jobNames lists the jobs registered in the namespace.
func (m *Meta) jobNames(ctx context.Context, client *api.Client) ([]string, error) {
	jobs, err := client.Jobs(ctx, m.namespace)

	return words(jobs, err, func(j *api.Job) string { return j.Name })
}

// providerList lists the configured providers by name.
func (m *Meta) providerList(ctx context.Context, client *api.Client) ([]string, error) {
	list, err := client.Providers(ctx)
	if err != nil {
		return nil, err
	}

	return providerNames(list.Providers), nil
}

// nodeNames lists the agent nodes connected to the server by name.
func (m *Meta) nodeNames(ctx context.Context, client *api.Client) ([]string, error) {
	nodes, err := client.Nodes(ctx)

	return words(nodes, err, func(n *api.NodeListStub) string { return n.Name })
}

// executionIDs lists the namespace's most recent executions, as many as the
// server lists by default.
func (m *Meta) executionIDs(ctx context.Context, client *api.Client) ([]string, error) {
	list, err := client.ListExecutions(ctx, m.namespace, api.ExecutionFilter{})

	return words(list, err, func(e *api.Execution) string { return e.ID })
}

// dispatchIDs lists the namespace's most recent dispatches, as many as the
// server lists by default.
func (m *Meta) dispatchIDs(ctx context.Context, client *api.Client) ([]string, error) {
	list, err := client.ListDispatches(ctx, m.namespace, api.DispatchFilter{})

	return words(list, err, func(d *api.Dispatch) string { return d.DispatchID })
}

// words maps the records a lookup returned to the words they complete as,
// passing its error through.
func words[T any](records []T, err error, word func(*T) string) ([]string, error) {
	if err != nil {
		return nil, err
	}

	out := make([]string, 0, len(records))
	for i := range records {
		out = append(out, word(&records[i]))
	}

	return out, nil
}
