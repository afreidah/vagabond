// -------------------------------------------------------------------------------
// Shell Completion Tests
//
// Author: Alex Freidah
//
// Proves every command completes, its flags from the set it parses with, and
// that names and IDs come from the server the line names, in the namespace it
// names, with nothing completed when that server cannot answer.
// -------------------------------------------------------------------------------

package cli

import (
	"flag"
	"path/filepath"
	"slices"
	"testing"

	"github.com/hashicorp/cli"
	"github.com/posener/complete"

	"github.com/afreidah/vagabond/internal/api"
	"github.com/afreidah/vagabond/internal/testkit"
)

// -------------------------------------------------------------------------
// FIXTURES
// -------------------------------------------------------------------------

// completer builds the command words names, as the CLI does, for its
// completions.
func completer(t *testing.T, words string) cli.CommandAutocomplete {
	t.Helper()

	cmd, err := Commands(&Meta{Ui: cli.NewMockUi()})[words]()
	if err != nil {
		t.Fatalf("building %s: %v", words, err)
	}

	c, ok := cmd.(cli.CommandAutocomplete)
	if !ok {
		t.Fatalf("%s does not complete", words)
	}

	return c
}

// line is a command line typed so far, its words completed and none begun.
func line(words ...string) complete.Args {
	return complete.Args{All: words, Completed: words}
}

// -------------------------------------------------------------------------
// FLAGS
// -------------------------------------------------------------------------

// Every command but the groups completes, and only those that talk to a server
// complete the client options.
func TestCommands_Complete(t *testing.T) {
	local := map[string]bool{"job validate": true, "server": true, "agent": true}

	for words, factory := range Commands(&Meta{Ui: cli.NewMockUi()}) {
		cmd, _ := factory()
		if _, group := cmd.(*groupCommand); group {
			continue
		}

		c, ok := cmd.(cli.CommandAutocomplete)
		if !ok {
			t.Errorf("%s does not complete", words)

			continue
		}

		if _, client := c.AutocompleteFlags()["-address"]; client == local[words] {
			t.Errorf("%s completes -address: %t, want %t", words, client, !local[words])
		}
	}
}

// A flag that takes no value completes nothing after it, a shared one its
// values, one the command supplies its own, and any other nothing it can guess.
func TestCompleteFlags(t *testing.T) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.Bool("dev", false, "")
	fs.String("name", "", "")
	fs.String("log-level", "", "")
	fs.String("state", "", "")

	flags := completeFlags(fs, complete.Flags{"-state": complete.PredictSet("running")})

	if p, ok := flags["-dev"]; !ok || p != nil {
		t.Errorf("-dev: listed %t, takes a value %t", ok, p != nil)
	}

	tests := []struct {
		flag string
		want []string
	}{
		{"-name", nil},
		{"-log-level", []string{"debug", "info", "warn", "error"}},
		{"-state", []string{"running"}},
	}

	for _, tt := range tests {
		p := flags[tt.flag]
		if p == nil {
			t.Errorf("%s takes no value", tt.flag)

			continue
		}

		if got := p.Predict(line()); !slices.Equal(got, tt.want) {
			t.Errorf("%s completes %q, want %q", tt.flag, got, tt.want)
		}
	}
}

// -------------------------------------------------------------------------
// ARGUMENTS
// -------------------------------------------------------------------------

// A command taking no argument completes none, and one taking a job file
// completes the job files in the working directory.
func TestCompletion_LocalArguments(t *testing.T) {
	file := testkit.JobFile(t, functionJob)
	t.Chdir(filepath.Dir(file))

	for _, words := range []string{"server", "agent", "node status", "execution list", "dispatch list"} {
		if completer(t, words).AutocompleteArgs() != nil {
			t.Errorf("%s completes an argument", words)
		}
	}

	for _, words := range []string{"job validate", "job run", "job register"} {
		if got := completer(t, words).AutocompleteArgs().Predict(line()); !slices.Contains(got, filepath.Base(file)) {
			t.Errorf("%s completes %q, want %s among them", words, got, filepath.Base(file))
		}
	}
}

// -state completes the states each list narrows by, in the order a record
// reaches them, without asking a server.
func TestCompletion_States(t *testing.T) {
	tests := []struct {
		words string
		want  []string
	}{
		{"execution list", []string{"pending", "submitted", "accepted", "running", "succeeded", "failed", "cancelled", "lost"}},
		{"dispatch list", []string{"running", "succeeded", "failed", "unanswered"}},
	}

	for _, tt := range tests {
		if got := completer(t, tt.words).AutocompleteFlags()["-state"].Predict(line()); !slices.Equal(got, tt.want) {
			t.Errorf("%s -state completes %q, want %q", tt.words, got, tt.want)
		}
	}
}

// -------------------------------------------------------------------------
// SERVER LOOKUPS
// -------------------------------------------------------------------------

// Job, provider and node names and recent execution and dispatch IDs complete
// from the server -address names.
func TestCompletion_FromServer(t *testing.T) {
	clearClientEnv(t)

	s := serve(t, functionConfig)
	s.join(t, "box1")

	for _, words := range [][]string{{"job", "register", testkit.JobFile(t, functionJob)}, {"job", "dispatch", "hello"}} {
		if code, _, stderr := s.at(words[:2], words[2:]...); code != ExitSuccess {
			t.Fatalf("%v: exit %d\n%s", words, code, stderr)
		}
	}

	client, err := api.NewClient(s.address, nil, "")
	if err != nil {
		t.Fatal(err)
	}

	executions, err := client.ListExecutions(t.Context(), "", api.ExecutionFilter{})
	if err != nil || len(executions) != 1 {
		t.Fatalf("executions %v, err %v", executions, err)
	}

	dispatches, err := client.ListDispatches(t.Context(), "", api.DispatchFilter{})
	if err != nil || len(dispatches) != 1 {
		t.Fatalf("dispatches %v, err %v", dispatches, err)
	}

	at := line("-address", s.address)
	tests := []struct {
		words string
		got   complete.Predictor
		want  []string
	}{
		{"job status", completer(t, "job status").AutocompleteArgs(), []string{"hello"}},
		{"job dispatch", completer(t, "job dispatch").AutocompleteArgs(), []string{"hello"}},
		{"job stop", completer(t, "job stop").AutocompleteArgs(), []string{"hello"}},
		{"provider status", completer(t, "provider status").AutocompleteArgs(), []string{"fn"}},
		{"provider disable", completer(t, "provider disable").AutocompleteArgs(), []string{"fn"}},
		{"provider enable", completer(t, "provider enable").AutocompleteArgs(), []string{"fn"}},
		{"node disable", completer(t, "node disable").AutocompleteArgs(), []string{"box1"}},
		{"node enable", completer(t, "node enable").AutocompleteArgs(), []string{"box1"}},
		{"node drain", completer(t, "node drain").AutocompleteArgs(), []string{"box1"}},
		{"execution status", completer(t, "execution status").AutocompleteArgs(), []string{executions[0].ID}},
		{"execution logs", completer(t, "execution logs").AutocompleteArgs(), []string{executions[0].ID}},
		{"dispatch status", completer(t, "dispatch status").AutocompleteArgs(), []string{dispatches[0].DispatchID}},
		{"execution list -job", completer(t, "execution list").AutocompleteFlags()["-job"], []string{"hello"}},
		{"execution list -provider", completer(t, "execution list").AutocompleteFlags()["-provider"], []string{"fn"}},
		{"dispatch list -job", completer(t, "dispatch list").AutocompleteFlags()["-job"], []string{"hello"}},
	}

	for _, tt := range tests {
		if got := tt.got.Predict(at); !slices.Equal(got, tt.want) {
			t.Errorf("%s completes %q, want %q", tt.words, got, tt.want)
		}
	}
}

// job plan completes a job file in the working directory or a registered job's
// name.
func TestCompletion_PlanFileOrName(t *testing.T) {
	clearClientEnv(t)

	s := serve(t, functionConfig)
	if code, _, stderr := s.at([]string{"job", "register"}, testkit.JobFile(t, functionJob)); code != ExitSuccess {
		t.Fatalf("register: exit %d\n%s", code, stderr)
	}

	file := testkit.JobFile(t, functionJob)
	t.Chdir(filepath.Dir(file))

	got := completer(t, "job plan").AutocompleteArgs().Predict(line("-address", s.address))

	for _, want := range []string{filepath.Base(file), "hello"} {
		if !slices.Contains(got, want) {
			t.Errorf("job plan completes %q, want %q among them", got, want)
		}
	}
}

// A lookup lists in the namespace -namespace names, and a command without it
// in $VAGABOND_NAMESPACE.
func TestCompletion_Namespace(t *testing.T) {
	clearClientEnv(t)

	s := serve(t, functionConfig+"\nnamespace \"ci\" {}\n")
	if code, _, stderr := s.at([]string{"job", "register"}, "-namespace", "ci", testkit.JobFile(t, functionJob)); code != ExitSuccess {
		t.Fatalf("register: exit %d\n%s", code, stderr)
	}

	if code, _, stderr := s.at([]string{"job", "dispatch"}, "-namespace", "ci", "hello"); code != ExitSuccess {
		t.Fatalf("dispatch: exit %d\n%s", code, stderr)
	}

	executions := completer(t, "execution status").AutocompleteArgs()
	jobs := completer(t, "execution list").AutocompleteFlags()["-job"]

	if got := executions.Predict(line("-address", s.address)); len(got) != 0 {
		t.Errorf("default namespace completes %q, want nothing", got)
	}

	if got := jobs.Predict(line("-address", s.address, "-namespace", "ci", "-job")); !slices.Equal(got, []string{"hello"}) {
		t.Errorf("-namespace ci completes jobs %q, want hello", got)
	}

	t.Setenv(namespaceEnv, "ci")

	if got := executions.Predict(line("-address", s.address)); len(got) != 1 {
		t.Errorf("$%s=ci completes %q, want the one execution", namespaceEnv, got)
	}
}

// A server that cannot be reached, or a client that cannot be built, completes
// nothing rather than an error.
func TestCompletion_FromServerFails(t *testing.T) {
	clearClientEnv(t)

	lines := map[string]complete.Args{
		"unreachable": line("-address", "http://127.0.0.1:1"),
		"bad TLS":     line("-address", "https://127.0.0.1:1", "-tls-cert", "missing.pem"),
	}

	for name, at := range lines {
		for _, words := range []string{"job status", "provider status", "execution status", "dispatch status"} {
			if got := completer(t, words).AutocompleteArgs().Predict(at); got != nil {
				t.Errorf("%s, %s completes %q, want nothing", name, words, got)
			}
		}
	}
}
