// -------------------------------------------------------------------------------
// Template Rendering Tests
//
// Author: Alex Freidah
//
// Templates that read nothing from Vault, rendered with no Vault at all: how
// their lines become the environment or a file, what env and payload read, and
// that every failure says where it happened without quoting what was rendered.
// Identities are signed with a keyring over the memory store and handed over
// as variables and files, and plugin secrets are fetched from a job plugin
// served over real gRPC. Reading Vault is tested against a real one in the
// integration suite.
// -------------------------------------------------------------------------------

package render

import (
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/google/go-cmp/cmp"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/afreidah/vagabond/internal/config"
	"github.com/afreidah/vagabond/internal/identity"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/jobspec"
	"github.com/afreidah/vagabond/internal/state/memory"
	"github.com/afreidah/vagabond/internal/submission"
	"github.com/afreidah/vagabond/internal/submission/submissiontest"
	"github.com/afreidah/vagabond/internal/telemetry"
	jobpluginv1 "github.com/afreidah/vagabond/jobplugin/v1"
)

// -------------------------------------------------------------------------
// FIXTURES
// -------------------------------------------------------------------------

// noVault is a renderer on a server with no vault block.
var noVault = New(nil, nil, nil, nil)

// taskOf is the one task of the job file src, parsed as register would.
func taskOf(t *testing.T, src string) *job.Task {
	t.Helper()

	parsed, diags := jobspec.Parse(jobspec.Config{Filename: "test.vagabond.hcl", Source: []byte(src)})
	if diags.HasErrors() {
		t.Fatalf("Parse() = %s", diags.Error())
	}

	return &parsed.Spec.Jobs[0].Tasks[0]
}

// withPlugin is a renderer with no Vault whose secrets come from plugin,
// served as the job plugin named store.
func withPlugin(t *testing.T, plugin *submissiontest.Plugin) *Renderer {
	t.Helper()

	addr, _ := submissiontest.Serve(t, plugin)

	plugins, _, err := submission.New([]config.JobPluginBlock{{Name: "store", Address: addr}},
		telemetry.Of(slog.New(slog.DiscardHandler), nil))
	if err != nil {
		t.Fatalf("submission.New() = %v", err)
	}

	t.Cleanup(func() { _ = plugins.Close() })

	return New(nil, nil, plugins, telemetry.Of(slog.New(slog.DiscardHandler), nil))
}

// taskWith is a task with one env template per text, and a vault block when
// login is set.
func taskWith(login bool, texts ...string) *job.Task {
	task := &job.Task{Name: "compile"}

	for _, text := range texts {
		task.Templates = append(task.Templates, job.Template{Data: text, Env: true})
	}

	if login {
		task.Vault = &job.Vault{}
	}

	return task
}

// workload is who a test renders for.
var workload = identity.Workload{Namespace: "ci", Job: "build", Task: "compile", Execution: "e1"}

// signing is a renderer with no Vault whose keyring has read its first key.
func signing(t *testing.T) *Renderer {
	t.Helper()

	keys := identity.New(memory.NewSigningKeys(), "", time.Now)
	if err := keys.Refresh(t.Context()); err != nil {
		t.Fatalf("Refresh() = %v", err)
	}

	return New(nil, keys, nil, nil)
}

// claims are what token says, read without checking its signature, which the
// identity package's tests check.
func claims(t *testing.T, token string) jwt.Claims {
	t.Helper()

	parsed, err := jwt.ParseSigned(token, []jose.SignatureAlgorithm{identity.Algorithm})
	if err != nil {
		t.Fatalf("ParseSigned(%q) = %v", token, err)
	}

	var out jwt.Claims
	if err := parsed.UnsafeClaimsWithoutVerification(&out); err != nil {
		t.Fatalf("UnsafeClaimsWithoutVerification() = %v", err)
	}

	return out
}

// environment is the environment of the task Render returned.
func environment(t *testing.T, task *job.Task) map[string]string {
	t.Helper()

	env, diags := task.Environment()
	if diags.HasErrors() {
		t.Fatalf("Environment() = %v", diags)
	}

	return env
}

// -------------------------------------------------------------------------
// RENDERING
// -------------------------------------------------------------------------

// A task without templates comes back as it is; its lines become variables,
// and a later template wins over an earlier one.
func TestRender_Lines(t *testing.T) {
	t.Parallel()

	plain := &job.Task{}
	if got, err := noVault.Render(t.Context(), workload, plain); got != plain || err != nil {
		t.Errorf("Render() with no templates = %v, %v; want the task itself", got, err)
	}

	got, err := noVault.Render(t.Context(), workload, taskWith(false,
		"MODE=release\n# a comment\n\nREGION={{ \"us\" }}-east\n",
		"MODE=debug",
	))
	if err != nil {
		t.Fatalf("Render() = %v", err)
	}

	if env := environment(t, got); env["MODE"] != "debug" || env["REGION"] != "us-east" || len(env) != 2 {
		t.Errorf("Render() = %v, want MODE from the later template and REGION rendered", env)
	}
}

// A file template keeps what it renders whole, at its cleaned path and its
// permission bits, the default when it sets none, beside an env template. The
// task rendered from holds none of it.
func TestRender_Files(t *testing.T) {
	t.Parallel()

	task := taskWith(false, "MODE=debug")
	task.Templates = append(task.Templates,
		job.Template{Data: "not = KEY=value\n{{ \"ca\" }}\n", Destination: new("secrets/./ca.pem"), Perms: new("0600")},
		job.Template{Data: "plain", Destination: new("local/app.conf")},
	)

	got, err := noVault.Render(t.Context(), workload, task)
	if err != nil {
		t.Fatalf("Render() = %v", err)
	}

	want := []job.RenderedFile{
		{Path: "secrets/ca.pem", Content: "not = KEY=value\nca\n", Mode: 0o600},
		{Path: "local/app.conf", Content: "plain", Mode: 0o644},
	}

	if diff := cmp.Diff(want, got.Files()); diff != "" || environment(t, got)["MODE"] != "debug" {
		t.Errorf("Render() files (-want +got):\n%s\nenv %v", diff, environment(t, got))
	}

	if task.Files() != nil || environment(t, task)["MODE"] != "" {
		t.Error("the task rendered from holds what was rendered")
	}
}

// env reads the task's metadata, renders a name it lacks empty, never reads
// the server's own environment, and sees nothing an earlier template rendered.
func TestRender_Env(t *testing.T) {
	t.Parallel()

	task := taskWith(false, "A=one", `B={{ env "A" }}x{{ env "VAGABOND_META_REPO" }}x{{ env "MISSING" }}x{{ env "PATH" }}`)
	task.Meta = map[string]string{"repo": "munchbox"}

	got, err := noVault.Render(t.Context(), workload, task)
	if err != nil {
		t.Fatalf("Render() = %v", err)
	}

	if b := environment(t, got)["B"]; b != "xmunchboxxx" {
		t.Errorf("Render() B = %q, want only the metadata", b)
	}
}

// payload renders the bytes the run was sent exactly, binary and template
// syntax included, and renders empty when none was sent.
func TestRender_Payload(t *testing.T) {
	t.Parallel()

	sent := []byte("\x00\xff{{ not a template }}\n--- a\n+++ b\n")

	for name, payload := range map[string][]byte{"sent": sent, "none sent": {}} {
		task := &job.Task{Name: "apply", Payload: payload, Templates: []job.Template{
			{Data: "{{ payload }}", Destination: new("local/change.patch")},
		}}

		got, err := noVault.Render(t.Context(), workload, task)
		if err != nil {
			t.Fatalf("Render() with the payload %s = %v", name, err)
		}

		want := []job.RenderedFile{{Path: "local/change.patch", Content: string(payload), Mode: 0o644}}
		if diff := cmp.Diff(want, got.Files()); diff != "" {
			t.Errorf("Render() with the payload %s (-want +got):\n%s", name, diff)
		}
	}
}

// -------------------------------------------------------------------------
// IDENTITIES
// -------------------------------------------------------------------------

// An identity is signed for the workload with its audiences and lifetime and
// handed over as a variable, a file, or both, after the templates, so a
// template setting the same variable loses. One handed over nowhere is not
// signed, and a task with identities and no templates still renders.
func TestRender_Identities(t *testing.T) {
	t.Parallel()

	task := taskWith(false, "VAGABOND_TOKEN_aws=forged")
	task.Identities = []job.Identity{
		{Name: "aws", Aud: []string{"sts.amazonaws.com"}, TTL: new(job.Duration("1h")), Env: true, File: true},
		{Name: "gcp", Aud: []string{"gcp"}, File: true},
		{Name: job.VaultIdentity, Aud: []string{"vault.io"}},
	}

	got, err := signing(t).Render(t.Context(), workload, task)
	if err != nil {
		t.Fatalf("Render() = %v", err)
	}

	env := environment(t, got)
	files := got.Files()

	if len(files) != 2 || files[0].Path != "secrets/vagabond_aws.jwt" || files[1].Path != "secrets/vagabond_gcp.jwt" {
		t.Fatalf("Render() files = %+v, want one each for aws and gcp", files)
	}

	if env["VAGABOND_TOKEN_aws"] != files[0].Content || files[0].Mode != job.IdentityMode {
		t.Errorf("aws variable %q, file %q at %v; want the same token, at %v", env["VAGABOND_TOKEN_aws"], files[0].Content, files[0].Mode, job.IdentityMode)
	}

	if _, ok := env["VAGABOND_TOKEN_gcp"]; ok || env["VAGABOND_TOKEN_"+job.VaultIdentity] != "" {
		t.Errorf("Render() env = %v, want no variable for an identity handed over as a file or nowhere", env)
	}

	aws := claims(t, files[0].Content)
	if aws.Subject != "ci:build:compile" || !aws.Audience.Contains("sts.amazonaws.com") || aws.Expiry.Time().Sub(aws.IssuedAt.Time()) != time.Hour {
		t.Errorf("aws token = %+v, want the workload's subject, its audience and an hour", aws)
	}

	if gcp := claims(t, files[1].Content); gcp.Expiry.Time().Sub(gcp.IssuedAt.Time()) != job.DefaultIdentityTTL {
		t.Errorf("gcp token lives %s, want the default %s", gcp.Expiry.Time().Sub(gcp.IssuedAt.Time()), job.DefaultIdentityTTL)
	}

	only := &job.Task{Identities: task.Identities[:1]}
	if got, err := signing(t).Render(t.Context(), workload, only); err != nil || environment(t, got)["VAGABOND_TOKEN_aws"] == "" {
		t.Errorf("Render() of identities alone = %v, want the token", err)
	}
}

// A keyring that has read no key yet fails the render.
func TestRender_IdentityWithoutAKey(t *testing.T) {
	t.Parallel()

	r := New(nil, identity.New(memory.NewSigningKeys(), "", time.Now), nil, nil)
	task := &job.Task{Identities: []job.Identity{{Name: "aws", Aud: []string{"sts.amazonaws.com"}, Env: true}}}

	if _, err := r.Render(t.Context(), workload, task); !errors.Is(err, identity.ErrNoKey) {
		t.Errorf("Render() = %v, want ErrNoKey", err)
	}
}

// -------------------------------------------------------------------------
// PLUGIN SECRETS
// -------------------------------------------------------------------------

// pluginJob reads two secrets from the store plugin, the second sent the
// first's token, into its env, in a task with a vault block it never logs in
// with.
const pluginJob = `
job "build" {
  meta {
    region = "us-east"
  }

  task "compile" {
    driver = "container"
    vault {}

    config {
      image = "golang:1.27"
    }

    secret "registry" {
      provider = "store"
      path     = "ci/registry"

      env {
        REGION = "${meta.region}"
      }
    }

    secret "mirror" {
      provider = "store"
      path     = "ci/mirror"

      env {
        LOGIN = "${secret.registry.token}"
      }
    }

    env {
      PASS = "${secret.mirror.pass}"
    }
  }
}
`

// Plugin secrets are fetched in order for the workload, each sent its env as
// it reads with the metadata and the secrets before it, and their values
// reach the task's env and its scrubbing. Vault is not logged in to, since no
// secret or template reads it.
func TestRender_PluginSecrets(t *testing.T) {
	t.Parallel()

	plugin := &submissiontest.Plugin{
		Hooks: []jobpluginv1.Hook{jobpluginv1.Hook_HOOK_FETCH},
		Secrets: map[string]map[string]string{
			"ci/registry": {"token": "t0ken"},
			"ci/mirror":   {"pass": "p4ssword"},
		},
	}

	got, err := withPlugin(t, plugin).Render(t.Context(), workload, taskOf(t, pluginJob))
	if err != nil {
		t.Fatalf("Render() = %v", err)
	}

	if pass := environment(t, got)["PASS"]; pass != "p4ssword" {
		t.Errorf("Render() PASS = %q, want the mirror's password", pass)
	}

	sent := plugin.Fetched()
	if len(sent) != 2 || sent[0].GetPath() != "ci/registry" || sent[0].GetEnv()["REGION"] != "us-east" ||
		sent[0].GetExecution() != "e1" || sent[1].GetEnv()["LOGIN"] != "t0ken" {
		t.Errorf("Fetched() = %v, want the registry sent the region, then the mirror sent its token", sent)
	}

	if err := got.Scrub(errors.New("t0ken p4ssword")); err.Error() != job.Redacted+" "+job.Redacted {
		t.Errorf("Scrub() = %q, want both values replaced", err)
	}
}

// A plugin's failed fetch fails the render, naming the secret.
func TestRender_PluginSecretFails(t *testing.T) {
	t.Parallel()

	plugin := &submissiontest.Plugin{
		Hooks: []jobpluginv1.Hook{jobpluginv1.Hook_HOOK_FETCH},
		Err:   status.Error(codes.NotFound, "nothing at ci/registry"),
	}

	_, err := withPlugin(t, plugin).Render(t.Context(), workload, taskOf(t, pluginJob))
	if err == nil || !strings.Contains(err.Error(), `secret "registry"`) || !strings.Contains(err.Error(), "nothing at ci/registry") {
		t.Errorf("Render() = %v, want the registry secret's failure", err)
	}
}

// -------------------------------------------------------------------------
// FAILURES
// -------------------------------------------------------------------------

// Each failure names the template and, where there is one, the line, and
// never the text: here every rendered value is "s3cret".
func TestRender_FailuresQuoteNothing(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		task *job.Task
		want string
	}{
		"not KEY=value": {
			task: taskWith(false, "A=1\ns3cret"),
			want: "template 1 renders line 2, which is not KEY=value",
		},
		"bad escape in a value": {
			task: taskWith(false, `A="s3cret\q"`),
			want: "template 1 renders line 1, which is not KEY=value",
		},
		"key is not a variable name": {
			task: taskWith(false, "s3cret.key=1"),
			want: "template 1 renders a key that is not an environment variable name",
		},
		"unknown function": {
			task: taskWith(false, "A=1", `{{ $m := dict }}`),
			want: "template 2, line 1 does not parse",
		},
		"value the template cannot use": {
			task: taskWith(false, `{{ range "s3cret" }}{{ end }}`),
			want: "template 1, line 1 could not be rendered",
		},
		"secret without a vault block": {
			task: taskWith(false, `{{ with secret "secret/data/x" }}A=1{{ end }}`),
			want: "template 1, line 1 does not parse",
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := noVault.Render(t.Context(), workload, tt.task)

			if err == nil || !strings.Contains(err.Error(), tt.want) || strings.Contains(err.Error(), "s3cret") {
				t.Errorf("Render() = %v, want %q and no value", err, tt.want)
			}
		})
	}
}

// A task with a vault block on a server with none is refused before anything
// renders, whether it reads Vault through a template or a secret block.
func TestRender_VaultBlockWithoutVault(t *testing.T) {
	t.Parallel()

	if _, err := noVault.Render(t.Context(), workload, taskWith(true, "A=1")); !errors.Is(err, ErrNoVault) {
		t.Errorf("Render() = %v, want ErrNoVault", err)
	}

	secret := taskWith(true)
	secret.Secrets = []job.Secret{{Name: "db", Provider: job.SecretProviderVault, Path: "kv/db"}}

	if _, err := noVault.Render(t.Context(), workload, secret); !errors.Is(err, ErrNoVault) {
		t.Errorf("Render() of a secret = %v, want ErrNoVault", err)
	}
}
