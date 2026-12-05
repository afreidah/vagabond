// -------------------------------------------------------------------------------
// Vault Client Tests
//
// Author: Alex Freidah
//
// What fails before any Vault is reached: a CA that cannot be read, an address
// the library refuses, and a Vault that does not answer, whose failure names
// what was asked. Logging in and reading are tested against a real Vault in the
// render package's integration suite.
// -------------------------------------------------------------------------------

package vault

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/afreidah/vagabond/internal/config"
	"github.com/afreidah/vagabond/internal/testkit"
)

// A CA file that is not there, and an address the library cannot parse, stop
// the client being built.
func TestNew_Refuses(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		cfg  config.VaultBlock
		want string
	}{
		"unreadable ca": {cfg: config.VaultBlock{Address: "https://vault:8200", CA: filepath.Join(t.TempDir(), "absent.pem")}, want: "vault ca"},
		"bad address":   {cfg: config.VaultBlock{Address: "http://[::1"}, want: "vault client for"},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := New(&tt.cfg, nil); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("New() = %v, want an error mentioning %q", err, tt.want)
			}
		})
	}
}

// A Vault that does not answer fails the login, naming where it was asked.
func TestLogin_NoAnswer(t *testing.T) {
	t.Parallel()

	c, err := New(&config.VaultBlock{Address: "http://" + testkit.FreeAddress(t)}, nil)
	if err != nil {
		t.Fatalf("New() = %v", err)
	}

	if _, err := c.Login(t.Context(), "token", ""); err == nil || !strings.Contains(err.Error(), "logging in at auth/"+config.DefaultVaultAuthPath+"/login") {
		t.Errorf("Login() = %v, want the login path named", err)
	}
}
