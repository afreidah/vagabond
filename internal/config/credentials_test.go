// -------------------------------------------------------------------------------
// Credential Tests
//
// Author: Alex Freidah
//
// Two properties matter here and the rest is plumbing. A block naming two
// sources is refused, because whichever won would silently decide what a
// provider authenticates with, and whitespace around a secret, such as a
// helper's trailing newline, never reaches the credential from any source.
// -------------------------------------------------------------------------------

package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/afreidah/vagabond/internal/ptr"
)

// -------------------------------------------------------------------------
// HELPERS
// -------------------------------------------------------------------------

// resolve is the common shape: resolve a block and fail on any error.
func resolve(t *testing.T, c *CredentialsBlock) string {
	t.Helper()

	secret, err := c.Resolve(t.Context())
	if err != nil {
		t.Fatalf("resolving failed: %s", err)
	}

	return string(secret)
}

// -------------------------------------------------------------------------
// SOURCES
// -------------------------------------------------------------------------

// A file source resolves to the file's contents.
func TestResolveFile(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "key.json")
	if err := os.WriteFile(path, []byte(`{"type":"service_account"}`), 0o600); err != nil {
		t.Fatalf("writing the key: %s", err)
	}

	got := resolve(t, &CredentialsBlock{File: new(path)})
	if got != `{"type":"service_account"}` {
		t.Errorf("secret = %q, want the file's contents", got)
	}
}

// An env source resolves to the variable's value.
func TestResolveEnv(t *testing.T) {
	t.Setenv("VAGABOND_TEST_SECRET", "a-secret")

	got := resolve(t, &CredentialsBlock{Env: new("VAGABOND_TEST_SECRET")})
	if got != "a-secret" {
		t.Errorf("secret = %q, want a-secret", got)
	}
}

// An exec source resolves to the command's standard output.
func TestResolveExec(t *testing.T) {
	t.Parallel()

	got := resolve(t, &CredentialsBlock{Exec: []string{"printf", "%s", "from-a-command"}})
	if got != "from-a-command" {
		t.Errorf("secret = %q, want from-a-command", got)
	}
}

// A nil block is not an error. Most providers need no credential and should
// not have to declare an empty block to say so.
func TestResolveNilBlock(t *testing.T) {
	t.Parallel()

	var c *CredentialsBlock

	secret, err := c.Resolve(t.Context())
	if err != nil {
		t.Fatalf("a nil block failed to resolve: %s", err)
	}

	if secret != nil {
		t.Errorf("secret = %q, want nothing", secret)
	}
}

// -------------------------------------------------------------------------
// THE NEWLINE
// -------------------------------------------------------------------------

// Whitespace around a secret goes from every source, since a newline left in
// an API key fails authentication as if the key were wrong. Whitespace inside
// one stays: a service account JSON is multi-line, and stripping inside it
// would corrupt the key.
func TestResolveTrimsAroundTheSecret(t *testing.T) {
	const written, want = "  line one\nline two\n\n", "line one\nline two"

	path := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(path, []byte(written), 0o600); err != nil {
		t.Fatalf("writing the key: %s", err)
	}

	t.Setenv("VAGABOND_TEST_SECRET", written)

	sources := map[string]*CredentialsBlock{
		"file": {File: new(path)},
		"env":  {Env: new("VAGABOND_TEST_SECRET")},
		"exec": {Exec: []string{"printf", "%s", written}},
	}

	for name, block := range sources {
		if got := resolve(t, block); got != want {
			t.Errorf("%s: secret = %q, want %q", name, got, want)
		}
	}
}

// -------------------------------------------------------------------------
// FAILURE
// -------------------------------------------------------------------------

// Every source's failure names the path, variable, or command that was tried.
func TestResolveFailures(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		block *CredentialsBlock
		want  string
	}{
		"missing file": {
			block: &CredentialsBlock{File: new("/nowhere/key.json")},
			want:  "/nowhere/key.json",
		},
		"unset variable": {
			block: &CredentialsBlock{Env: new("VAGABOND_DEFINITELY_UNSET")},
			want:  "VAGABOND_DEFINITELY_UNSET",
		},
		"command that fails": {
			block: &CredentialsBlock{Exec: []string{"false"}},
			want:  "false",
		},
		"command that does not exist": {
			block: &CredentialsBlock{Exec: []string{"vagabond-no-such-helper"}},
			want:  "vagabond-no-such-helper",
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := tc.block.Resolve(t.Context())
			if err == nil {
				t.Fatal("expected resolution to fail")
			}

			// The operator reading this is looking for a typo
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not mention %q", err, tc.want)
			}
		})
	}
}

// A helper's complaint is worth surfacing: "permission denied" from Vault is
// the whole diagnosis, and exit status 1 alone is not.
func TestResolveExecReportsStderr(t *testing.T) {
	t.Parallel()

	block := &CredentialsBlock{
		Exec: []string{"sh", "-c", "echo 'permission denied' >&2; exit 1"},
	}

	_, err := block.Resolve(t.Context())
	if err == nil {
		t.Fatal("expected the command to fail")
	}

	if !strings.Contains(err.Error(), "permission denied") {
		t.Errorf("error does not carry what the helper said: %s", err)
	}
}

// A warning on standard error must not end up inside the secret.
func TestResolveExecIgnoresStderrOnSuccess(t *testing.T) {
	t.Parallel()

	got := resolve(t, &CredentialsBlock{
		Exec: []string{"sh", "-c", "echo 'a warning' >&2; printf 'the-secret'"},
	})

	if got != "the-secret" {
		t.Errorf("secret = %q, want the-secret", got)
	}
}

// An empty block reaching Resolve is a bug, since validation refuses it first,
// so it is a sentinel rather than a diagnostic.
func TestResolveEmptyBlock(t *testing.T) {
	t.Parallel()

	_, err := (&CredentialsBlock{}).Resolve(t.Context())
	if !errors.Is(err, ErrNoCredentialSource) {
		t.Errorf("err = %v, want ErrNoCredentialSource", err)
	}
}

// -------------------------------------------------------------------------
// VALIDATION
// -------------------------------------------------------------------------

// Two sources is the dangerous case: whichever won would decide what the
// provider authenticates with, and the author would not know which.
func TestValidateRejectsAmbiguousSource(t *testing.T) {
	t.Parallel()

	got := loadErr(t, `
provider "gcp" {
  type = "cloud-run"

  credentials {
    file = "/etc/vagabond/key.json"
    env  = "GOOGLE_CREDENTIALS"
  }
}
`)

	if !strings.Contains(got, "Ambiguous credential source") {
		t.Errorf("unexpected diagnostics: %s", got)
	}

	// Naming both makes the fix obvious.
	for _, want := range []string{"file", "env"} {
		if !strings.Contains(got, want) {
			t.Errorf("diagnostics do not name %q: %s", want, got)
		}
	}
}

// A credentials block naming no source is refused.
func TestValidateRejectsEmptyCredentialsBlock(t *testing.T) {
	t.Parallel()

	got := loadErr(t, `
provider "gcp" {
  type = "cloud-run"
  credentials {}
}
`)

	if !strings.Contains(got, "Missing credential source") {
		t.Errorf("unexpected diagnostics: %s", got)
	}
}

// A provider with no credentials block loads cleanly.
func TestValidateAcceptsNoCredentialsBlock(t *testing.T) {
	t.Parallel()

	load(t, `provider "fake" { type = "fake-container" }`)
}

// -------------------------------------------------------------------------
// DECODING
// -------------------------------------------------------------------------

// Each of the three sources decodes into its field.
func TestCredentialsDecode(t *testing.T) {
	t.Parallel()

	file := load(t, `
provider "from-file" {
  type = "cloud-run"
  credentials { file = "/etc/vagabond/key.json" }
}

provider "from-env" {
  type = "cloud-run"
  credentials { env = "GOOGLE_CREDENTIALS" }
}

provider "from-exec" {
  type = "cloud-run"

  credentials {
    exec = ["vault", "kv", "get", "-field=credentials_json", "secret/vagabond/cloud-run"]
  }
}
`)

	if got := ptr.Deref(file.Providers[0].Credentials.File); got != "/etc/vagabond/key.json" {
		t.Errorf("file = %q", got)
	}

	if got := ptr.Deref(file.Providers[1].Credentials.Env); got != "GOOGLE_CREDENTIALS" {
		t.Errorf("env = %q", got)
	}

	if got := len(file.Providers[2].Credentials.Exec); got != 5 {
		t.Errorf("exec has %d words, want 5", got)
	}
}
