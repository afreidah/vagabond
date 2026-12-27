//go:build integration

// -------------------------------------------------------------------------------
// Template Rendering Against Vault
//
// Author: Alex Freidah
//
// A real Vault in dev mode, its JWT auth method trusting the keyring's key: a
// task logs in with its signed identity, the server's default or its own
// vault_default, reads the secret its policy allows through a template or a
// secret block, hands it to a plugin secret's env, is refused one it does not
// without the refusal quoting anything, and its token is revoked when the
// render ends, unless a read took out a lease, which Vault's nomad engine does
// against a stub Nomad.
// -------------------------------------------------------------------------------

package render

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/vault/api"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/afreidah/vagabond/internal/config"
	"github.com/afreidah/vagabond/internal/identity"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/state/memory"
	"github.com/afreidah/vagabond/internal/submission/submissiontest"
	"github.com/afreidah/vagabond/internal/vault"
	jobpluginv1 "github.com/afreidah/vagabond/jobplugin/v1"
)

// -------------------------------------------------------------------------
// FIXTURES
// -------------------------------------------------------------------------

// vaultImage is the Vault the suite runs against, in dev mode.
const vaultImage = "hashicorp/vault:2.2.2"

// rootToken is the dev server's root token, which configures it.
const rootToken = "root"

// registry is the path the task's policy lets it read.
const registry = "secret/data/vagabond-jobs/ci/build/registry"

// startVault runs a dev-mode Vault for the test, reaching the host's
// hostPorts at testcontainers.HostInternal, and returns its address and a
// client holding the root token.
func startVault(t *testing.T, hostPorts ...int) (string, *api.Client) {
	t.Helper()

	container, err := testcontainers.GenericContainer(t.Context(), testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:           vaultImage,
			ExposedPorts:    []string{"8200/tcp"},
			HostAccessPorts: hostPorts,
			Env: map[string]string{
				"VAULT_DEV_ROOT_TOKEN_ID":  rootToken,
				"VAULT_DEV_LISTEN_ADDRESS": "0.0.0.0:8200",
				"SKIP_SETCAP":              "true",
			},
			WaitingFor: wait.ForHTTP("/v1/sys/health").WithPort("8200/tcp").WithStartupTimeout(time.Minute),
		},
		Started: true,
	})
	if err != nil {
		t.Fatalf("starting Vault: %v", err)
	}

	t.Cleanup(func() { _ = container.Terminate(context.Background()) })

	host, _ := container.Host(t.Context())
	port, _ := container.MappedPort(t.Context(), "8200/tcp")
	address := fmt.Sprintf("http://%s:%s", host, port.Port())

	root, err := api.NewClient(&api.Config{Address: address})
	if err != nil {
		t.Fatalf("root client: %v", err)
	}

	root.SetToken(rootToken)

	return address, root
}

// write writes data at path as root, failing the test if Vault refuses.
func write(t *testing.T, root *api.Client, path string, data map[string]any) {
	t.Helper()

	if _, err := root.Logical().WriteWithContext(t.Context(), path, data); err != nil {
		t.Fatalf("writing %s: %v", path, err)
	}
}

// publicPEM is the keyring's one published key as PEM, which Vault's JWT
// auth method verifies tokens against.
func publicPEM(t *testing.T, keys *identity.Keyring) string {
	t.Helper()

	set, err := keys.JWKS()
	if err != nil {
		t.Fatalf("JWKS() = %v", err)
	}

	der, err := x509.MarshalPKIXPublicKey(set.Keys[0].Key)
	if err != nil {
		t.Fatalf("encoding the public key: %v", err)
	}

	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}

// configured is a renderer whose tasks log in to a dev Vault that holds a
// secret at registry, readable only through the vagabond-workloads role. The
// Vault reaches the host's hostPorts.
func configured(t *testing.T, hostPorts ...int) (*Renderer, *api.Client) {
	t.Helper()

	address, root := startVault(t, hostPorts...)

	keys := identity.New(memory.NewSigningKeys(), "", time.Now)
	if err := keys.Refresh(t.Context()); err != nil {
		t.Fatalf("Refresh() = %v", err)
	}

	write(t, root, registry, map[string]any{"data": map[string]any{"token": "s3cret"}})
	write(t, root, "secret/data/other", map[string]any{"data": map[string]any{"token": "s3cret"}})
	write(t, root, "sys/policies/acl/ci-build", map[string]any{
		"policy": `path "secret/data/vagabond-jobs/ci/build/*" { capabilities = ["read"] }`,
	})
	write(t, root, "sys/auth/"+config.DefaultVaultAuthPath, map[string]any{"type": "jwt"})
	write(t, root, "auth/"+config.DefaultVaultAuthPath+"/config", map[string]any{
		"jwt_validation_pubkeys": []string{publicPEM(t, keys)},
	})
	write(t, root, "auth/"+config.DefaultVaultAuthPath+"/role/vagabond-workloads", map[string]any{
		"role_type":       "jwt",
		"bound_audiences": []string{config.DefaultVaultAudience},
		"user_claim":      "sub",
		"token_policies":  []string{"ci-build"},
		"token_ttl":       "5m",
	})

	client, err := vault.New(&config.VaultBlock{Address: address, Role: "vagabond-workloads"}, nil)
	if err != nil {
		t.Fatalf("vault.New() = %v", err)
	}

	return New(client, keys, nil, nil), root
}

// tokens counts the tokens Vault holds, the root token among them.
func tokens(t *testing.T, root *api.Client) int {
	t.Helper()

	list, err := root.Logical().ListWithContext(t.Context(), "auth/token/accessors")
	if err != nil || list == nil {
		t.Fatalf("listing token accessors: %v", err)
	}

	keys, _ := list.Data["keys"].([]any)

	return len(keys)
}

// -------------------------------------------------------------------------
// READING VAULT
// -------------------------------------------------------------------------

// A task reads the secret its policy allows, into its environment and into a
// file at a path its metadata picks, and its token is gone once the render
// returns.
func TestRender_ReadsVault(t *testing.T) {
	r, root := configured(t)
	before := tokens(t, root)

	task := taskWith(true, `{{ with secret "`+registry+`" }}REGISTRY_TOKEN={{ .Data.data.token }}{{ end }}`)
	task.Meta = map[string]string{"secret": "registry"}
	task.Templates = append(task.Templates, job.Template{
		Data:        `{{ with secret (printf "secret/data/vagabond-jobs/ci/build/%s" (env "VAGABOND_META_SECRET")) }}{{ .Data.data.token }}{{ end }}`,
		Destination: new("secrets/token"),
	})

	got, err := r.Render(t.Context(), workload, task)
	if err != nil {
		t.Fatalf("Render() = %v", err)
	}

	if files := got.Files(); environment(t, got)["REGISTRY_TOKEN"] != "s3cret" || len(files) != 1 || files[0].Content != "s3cret" {
		t.Errorf("Render() = %v and %v, want the secret in the environment and the file", environment(t, got), files)
	}

	if after := tokens(t, root); after != before {
		t.Errorf("Vault holds %d tokens after the render, %d before; the task's was not revoked", after, before)
	}
}

// A path the policy does not allow fails the render, naming the path and
// Vault's answer and quoting nothing, and the token is still revoked.
func TestRender_RefusedRead(t *testing.T) {
	r, root := configured(t)
	before := tokens(t, root)

	_, err := r.Render(t.Context(), workload, taskWith(true,
		`{{ with secret "secret/data/other" }}TOKEN={{ .Data.data.token }}{{ end }}`))
	if err == nil || !strings.Contains(err.Error(), "reading secret/data/other: Vault answered 403") || strings.Contains(err.Error(), "s3cret") {
		t.Fatalf("Render() = %v, want the refused path and Vault's status, quoting nothing", err)
	}

	if after := tokens(t, root); after != before {
		t.Errorf("Vault holds %d tokens after a refused render, %d before", after, before)
	}
}

// A key the read secret lacks fails the render rather than rendering an empty
// value.
func TestRender_MissingKeyFails(t *testing.T) {
	r, _ := configured(t)

	_, err := r.Render(t.Context(), workload, taskWith(true,
		`{{ with secret "`+registry+`" }}TOKEN={{ .Data.data.password }}{{ end }}`))
	if err == nil || !strings.Contains(err.Error(), "template 1, line 1 could not be rendered") {
		t.Errorf("Render() = %v, want the render refused at the line", err)
	}
}

// An identity Vault does not trust, from a keyring it was never given, is
// refused at login.
func TestRender_UntrustedIdentity(t *testing.T) {
	r, _ := configured(t)

	stranger := identity.New(memory.NewSigningKeys(), "", time.Now)
	if err := stranger.Refresh(t.Context()); err != nil {
		t.Fatalf("Refresh() = %v", err)
	}

	r.keys = stranger

	if _, err := r.Render(t.Context(), workload, taskWith(true, "A=1")); err == nil || !strings.Contains(err.Error(), "logging in at auth/") {
		t.Errorf("Render() = %v, want the login refused", err)
	}
}

// A task's own vault_default replaces the server's default for the login: one
// for an audience the role binds logs in and is handed to the task too, and
// one for any other audience is refused.
func TestRender_TaskVaultIdentity(t *testing.T) {
	r, _ := configured(t)

	task := taskWith(true, `{{ with secret "`+registry+`" }}REGISTRY_TOKEN={{ .Data.data.token }}{{ end }}`)
	task.Identities = []job.Identity{{Name: job.VaultIdentity, Aud: []string{config.DefaultVaultAudience}, Env: true}}

	got, err := r.Render(t.Context(), workload, task)
	if err != nil {
		t.Fatalf("Render() = %v", err)
	}

	if env := environment(t, got); env["REGISTRY_TOKEN"] != "s3cret" || env["VAGABOND_TOKEN_"+job.VaultIdentity] == "" {
		t.Errorf("Render() env = %v, want the secret and the identity's token", env)
	}

	task.Identities[0].Aud = []string{"elsewhere"}

	if _, err := r.Render(t.Context(), workload, task); err == nil || !strings.Contains(err.Error(), "logging in at auth/") {
		t.Errorf("Render() with an audience the role does not bind = %v, want the login refused", err)
	}
}

// -------------------------------------------------------------------------
// SECRET BLOCKS
// -------------------------------------------------------------------------

// parsedTask is the one task of a job file whose task holds body and a vault
// block, parsed as register would.
func parsedTask(t *testing.T, body string) *job.Task {
	t.Helper()

	return taskOf(t, `job "build" {
  task "compile" {
    driver = "container"
    vault {}
`+body+`
  }
}`)
}

// stubNomad answers the two calls Vault's nomad secrets engine makes, creating
// and deleting an ACL token, and counts them. It returns the port it listens
// on.
func stubNomad(t *testing.T) (port int, created, deleted *atomic.Int32) {
	t.Helper()

	created, deleted = new(atomic.Int32), new(atomic.Int32)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/acl/token" && (r.Method == http.MethodPut || r.Method == http.MethodPost):
			created.Add(1)
			_, _ = w.Write([]byte(`{"AccessorID": "a1", "SecretID": "nomad-s3cret", "Type": "management"}`))
		case strings.HasPrefix(r.URL.Path, "/v1/acl/token/") && r.Method == http.MethodDelete:
			deleted.Add(1)
			_, _ = w.Write([]byte("true"))
		default:
			_, _ = w.Write([]byte("{}"))
		}
	}))
	t.Cleanup(srv.Close)

	return srv.Listener.Addr().(*net.TCPAddr).Port, created, deleted
}

// A secret block reads a KV version 2 path into the task's env, a template
// sees it through env, and the token is revoked once the render returns.
func TestRender_Secrets(t *testing.T) {
	r, root := configured(t)
	before := tokens(t, root)

	task := parsedTask(t, `
    secret "registry" {
      provider = "vault"
      path     = "secret/vagabond-jobs/ci/build/registry"
      config {
        engine = "kv_v2"
      }
    }
    env {
      REGISTRY_TOKEN = "${secret.registry.token}"
    }
    template {
      data        = "{{ env \"REGISTRY_TOKEN\" }}"
      destination = "secrets/token"
    }`)

	got, err := r.Render(t.Context(), workload, task)
	if err != nil {
		t.Fatalf("Render() = %v", err)
	}

	if files := got.Files(); environment(t, got)["REGISTRY_TOKEN"] != "s3cret" || len(files) != 1 || files[0].Content != "s3cret" {
		t.Errorf("Render() = %v and %v, want the secret in the environment and the template's file", environment(t, got), files)
	}

	if err := got.Scrub(errors.New("refused s3cret")); err.Error() != "refused "+job.Redacted {
		t.Errorf("Scrub() = %q, want the fetched value replaced", err)
	}

	if after := tokens(t, root); after != before {
		t.Errorf("Vault holds %d tokens after the render, %d before; the task's was not revoked", after, before)
	}
}

// A config value reading a key the fetched secret lacks fails the render,
// naming the key, rather than reaching the provider unset.
func TestRender_SecretMissingKey(t *testing.T) {
	r, _ := configured(t)

	_, err := r.Render(t.Context(), workload, parsedTask(t, `
    secret "registry" {
      provider = "vault"
      path     = "secret/vagabond-jobs/ci/build/registry"
      config {
        engine = "kv_v2"
      }
    }
    config {
      args = ["--password", "${secret.registry.password}"]
    }`))
	if err == nil || !strings.Contains(err.Error(), `does not have an attribute named "password"`) || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("Render() = %v, want the missing key named, quoting nothing", err)
	}
}

// A secret the policy does not allow fails the render, naming the secret, the
// path and Vault's answer and quoting nothing, and the token is still revoked.
func TestRender_RefusedSecret(t *testing.T) {
	r, root := configured(t)
	before := tokens(t, root)

	_, err := r.Render(t.Context(), workload, parsedTask(t, `
    secret "other" {
      provider = "vault"
      path     = "secret/data/other"
    }`))
	if err == nil || !strings.Contains(err.Error(), `secret "other": reading secret/data/other: Vault answered 403`) ||
		strings.Contains(err.Error(), "s3cret") {
		t.Fatalf("Render() = %v, want the refused secret and Vault's status, quoting nothing", err)
	}

	if after := tokens(t, root); after != before {
		t.Errorf("Vault holds %d tokens after a refused render, %d before", after, before)
	}
}

// A plugin secret declared after a vault secret is sent the Vault value in its
// env, and the token is still revoked once the render returns.
func TestRender_VaultSecretFeedsPlugin(t *testing.T) {
	r, root := configured(t)
	before := tokens(t, root)

	plugin := &submissiontest.Plugin{
		Hooks:   []jobpluginv1.Hook{jobpluginv1.Hook_HOOK_FETCH},
		Secrets: map[string]map[string]string{"ci/mirror": {"pass": "p4ssword"}},
	}
	r.plugins = withPlugin(t, plugin).plugins

	got, err := r.Render(t.Context(), workload, parsedTask(t, `
    secret "registry" {
      provider = "vault"
      path     = "secret/vagabond-jobs/ci/build/registry"
      config {
        engine = "kv_v2"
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
    }`))
	if err != nil {
		t.Fatalf("Render() = %v", err)
	}

	if sent := plugin.Fetched(); len(sent) != 1 || sent[0].GetEnv()["LOGIN"] != "s3cret" || environment(t, got)["PASS"] != "p4ssword" {
		t.Errorf("Fetched() = %v, env %v; want the plugin sent the Vault token and its answer in the env", sent, environment(t, got))
	}

	if after := tokens(t, root); after != before {
		t.Errorf("Vault holds %d tokens after the render, %d before; the task's was not revoked", after, before)
	}
}

// A read that takes out a lease leaves the token to expire instead of
// revoking it, so the credentials the task is given still work: the lease is
// not revoked, and the token is still in Vault.
func TestRender_LeasedSecretKeepsToken(t *testing.T) {
	port, created, deleted := stubNomad(t)
	r, root := configured(t, port)

	write(t, root, "sys/mounts/nomad", map[string]any{"type": "nomad"})
	write(t, root, "nomad/config/access", map[string]any{
		"address": fmt.Sprintf("http://%s:%d", testcontainers.HostInternal, port), "token": "root",
	})
	write(t, root, "nomad/role/deploy", map[string]any{"type": "management"})
	write(t, root, "sys/policies/acl/ci-build", map[string]any{"policy": `path "nomad/creds/deploy" { capabilities = ["read"] }`})

	before := tokens(t, root)

	got, err := r.Render(t.Context(), workload, parsedTask(t, `
    secret "nomad" {
      provider = "vault"
      path     = "nomad/creds/deploy"
    }
    env {
      NOMAD_TOKEN = "${secret.nomad.secret_id}"
    }`))
	if err != nil {
		t.Fatalf("Render() = %v", err)
	}

	if env := environment(t, got); env["NOMAD_TOKEN"] != "nomad-s3cret" {
		t.Errorf("NOMAD_TOKEN = %q, want the leased credentials", env["NOMAD_TOKEN"])
	}

	if created.Load() != 1 || deleted.Load() != 0 {
		t.Errorf("Nomad tokens created %d, deleted %d; want one created and none deleted", created.Load(), deleted.Load())
	}

	if after := tokens(t, root); after != before+1 {
		t.Errorf("Vault holds %d tokens after the render, %d before; want the task's kept", after, before)
	}
}
