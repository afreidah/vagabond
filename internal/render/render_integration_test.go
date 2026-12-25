//go:build integration

// -------------------------------------------------------------------------------
// Template Rendering Against Vault
//
// Author: Alex Freidah
//
// A real Vault in dev mode, its JWT auth method trusting the keyring's key: a
// task logs in with its signed identity, the server's default or its own
// vault_default, reads the secret its policy allows, is refused one it does
// not without the refusal quoting anything, and its token is revoked when the
// render ends.
// -------------------------------------------------------------------------------

package render

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/vault/api"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/afreidah/vagabond/internal/config"
	"github.com/afreidah/vagabond/internal/identity"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/state/memory"
	"github.com/afreidah/vagabond/internal/vault"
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

// startVault runs a dev-mode Vault for the test and returns its address and
// a client holding the root token.
func startVault(t *testing.T) (string, *api.Client) {
	t.Helper()

	container, err := testcontainers.GenericContainer(t.Context(), testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        vaultImage,
			ExposedPorts: []string{"8200/tcp"},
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
// secret at registry, readable only through the vagabond-workloads role.
func configured(t *testing.T) (*Renderer, *api.Client) {
	t.Helper()

	address, root := startVault(t)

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

	return New(client, keys, nil), root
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
