// -------------------------------------------------------------------------------
// Vault
//
// Author: Alex Freidah
//
// Where the server logs in to Vault for a task that reads secrets: Vault's
// address and the CA its certificate chains to, the JWT auth method's mount,
// and the role to log in as when a task names none.
// -------------------------------------------------------------------------------

package config

import (
	"fmt"
	"strings"

	"github.com/hashicorp/hcl/v2"

	"github.com/afreidah/vagabond/internal/hclx"
	"github.com/afreidah/vagabond/internal/ptr"
	"github.com/afreidah/vagabond/internal/rest"
)

// DefaultVaultAuthPath is the JWT auth method's mount when auth_path is unset.
const DefaultVaultAuthPath = "jwt-vagabond"

// VaultBlock is where the server logs in to Vault. CA, when set, is the only
// CA Vault's certificate is verified against. An empty Role logs in as the
// auth method's own default role. DefaultIdentity is the token logged in with
// for a task that declares no vault_default identity.
type VaultBlock struct {
	Address         string         `hcl:"address"`
	CA              string         `hcl:"ca,optional"`
	AuthPath        *string        `hcl:"auth_path,optional"`
	Role            string         `hcl:"role,optional"`
	DefaultIdentity *IdentityBlock `hcl:"default_identity,block"`
}

// VaultConfig returns where the server logs in to Vault, nil when it has no
// vault block, so no task can read secrets.
func (s *ServerBlock) VaultConfig() *VaultBlock {
	if s == nil {
		return nil
	}

	return s.Vault
}

// AuthMount returns the JWT auth method's mount without slashes, the default
// when unset.
func (v *VaultBlock) AuthMount() string {
	return strings.Trim(ptr.DerefOr(v.AuthPath, DefaultVaultAuthPath), "/")
}

// validate reports a vault block the server could not log in with: an address
// that is not an http or https URL, a CA with nothing to verify, an empty auth
// mount, and a default identity whose token could not be signed.
func (v *VaultBlock) validate() hcl.Diagnostics {
	if v == nil {
		return nil
	}

	var diags hcl.Diagnostics

	u, ok := rest.HTTPURL(v.Address)

	switch {
	case !ok:
		diags = append(diags, hclx.Error("Invalid Vault address", fmt.Sprintf("The vault block sets "+
			"address to %q. Write Vault's URL, such as https://vault.example.com:8200.", v.Address)))
	case v.CA != "" && u.Scheme != "https":
		diags = append(diags, hclx.Error("Vault CA without TLS", "The vault block names a ca, but its "+
			"address is http://, so nothing is verified against it. Use an https:// address."))
	}

	if v.AuthPath != nil && v.AuthMount() == "" {
		diags = append(diags, hclx.Error("Empty Vault auth_path", "The vault block sets auth_path to "+
			"nothing. Name the JWT auth method's mount, or leave auth_path out for "+DefaultVaultAuthPath+"."))
	}

	return append(diags, v.validateIdentity()...)
}
