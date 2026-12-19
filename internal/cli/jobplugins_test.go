// -------------------------------------------------------------------------------
// Job Plugin Warning Tests
//
// Author: Alex Freidah
//
// What a job plugin warned of reaches the person at the terminal, from every
// command that submits a job, against a server calling a real plugin.
// -------------------------------------------------------------------------------

package cli

import (
	"strings"
	"testing"

	"github.com/afreidah/vagabond/internal/config"
	"github.com/afreidah/vagabond/internal/server"
	"github.com/afreidah/vagabond/internal/submission"
	"github.com/afreidah/vagabond/internal/submission/submissiontest"
	"github.com/afreidah/vagabond/internal/testkit"
	jobpluginv1 "github.com/afreidah/vagabond/jobplugin/v1"
)

// Register, dispatch, run and plan each print what the plugin warned of.
func TestJobPlugins_WarningsShown(t *testing.T) {
	addr, _ := submissiontest.Serve(t, &submissiontest.Plugin{
		Hooks:    []jobpluginv1.Hook{jobpluginv1.Hook_HOOK_VALIDATE},
		Warnings: []string{"images come from the mirror from Monday"},
	})

	plugins, _, err := submission.New([]config.JobPluginBlock{{Name: "policy", Address: addr}}, nil)
	if err != nil {
		t.Fatalf("submission.New() = %v", err)
	}

	t.Cleanup(func() { _ = plugins.Close() })

	s := serve(t, functionConfig, server.WithPlugins(plugins))
	path := testkit.JobFile(t, functionJob)
	want := `Warning: Job plugin "policy": images come from the mirror from Monday`

	for _, args := range [][]string{{"job", "register", path}, {"job", "dispatch", "hello"}, {"job", "run", path}, {"job", "plan", path}} {
		if code, stdout, stderr := s.at(args[:2], args[2]); code != ExitSuccess || !strings.Contains(stderr, want) {
			t.Errorf("%s: exit %d\n%s%s\nwant the plugin's warning", strings.Join(args[:2], " "), code, stdout, stderr)
		}
	}
}
