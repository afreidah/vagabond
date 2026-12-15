// -------------------------------------------------------------------------------
// List Commands
//
// Author: Alex Freidah
//
// What execution list and dispatch list share: the -job, -state and -limit
// filters, the refusal of a limit that lists nothing, the message when nothing
// matches, the -state completer, and a table column only some callers show.
// -------------------------------------------------------------------------------

package cli

import (
	"context"
	"flag"

	"github.com/posener/complete"

	"github.com/afreidah/vagabond/internal/api"
)

// filterFlags registers -job, -state and -limit onto the fields of the filter
// a list command sends, noun naming what it lists.
func filterFlags(fs *flag.FlagSet, noun string, job, state *string, limit *int) {
	fs.StringVar(job, "job", "", "only the job's "+noun)
	fs.StringVar(state, "state", "", "only "+noun+" in the state")
	fs.IntVar(limit, "limit", 0, "how many to list")
}

// list runs a list command: it parses args into fs, which takes no arguments,
// refuses a -limit below 1, and prints the table of what fetch returns, or
// that no noun match.
func list[T any](m *Meta, fs *flag.FlagSet, args []string, help, noun string,
	fetch func(context.Context, *api.Client) ([]T, error), table func([]T) string,
) int {
	client, _ := m.connect(fs, args, noArgs, help)
	if client == nil {
		return ExitFailure
	}

	// A limit of 0 would ask the server for its default, not for none.
	if limit := fs.Lookup("limit").Value.(flag.Getter).Get().(int); flagSet(fs, "limit") && limit < 1 {
		return m.Errorf("Error: -limit %d lists nothing; give at least 1.", limit)
	}

	found, err := fetch(context.Background(), client)
	if err != nil {
		return m.apiFailure(err)
	}

	if len(found) == 0 {
		m.Ui.Output("No " + noun + " match.")

		return ExitSuccess
	}

	m.Ui.Output(table(found))

	return ExitSuccess
}

// states completes -state from the states a record can be in, in their
// order.
func states[T ~string](valid []T) complete.Predictor {
	names := make([]string, 0, len(valid))
	for _, s := range valid {
		names = append(names, string(s))
	}

	return complete.PredictSet(names...)
}

// column is a table cell followed by its tab when on is set, and nothing
// otherwise, for a column only some of a table's callers show.
func column(on bool, cell string) string {
	if !on {
		return ""
	}

	return cell + "\t"
}
