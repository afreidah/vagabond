// -------------------------------------------------------------------------------
// Workload Identity
//
// Author: Alex Freidah
//
// What the server's identity tokens name: the issuer, when oidc_issuer is set,
// and the identity it logs in to Vault with for a task that declares no
// vault_default identity of its own, from the vault block's default_identity.
// -------------------------------------------------------------------------------

package config

import (
	"fmt"
	"strings"

	"github.com/hashicorp/hcl/v2"

	"github.com/afreidah/vagabond/internal/hclx"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/rest"
)

// DefaultVaultAudience is who the Vault login's token is for when
// default_identity names no aud. Vault's JWT role must bind it.
const DefaultVaultAudience = "vault.io"

// IdentityBlock is the identity the server logs in to Vault with when a task
// declares none: the audiences its token names, and how long it lives.
type IdentityBlock struct {
	Aud []string      `hcl:"aud,optional"`
	TTL *job.Duration `hcl:"ttl,optional"`
}

// Identity is the identity the server logs in to Vault with for a task that
// declares no vault_default: default_identity's, with DefaultVaultAudience and
// job.DefaultIdentityTTL for whatever it leaves out.
func (v *VaultBlock) Identity() job.Identity {
	id := job.Identity{Name: job.VaultIdentity, Aud: []string{DefaultVaultAudience}}

	if d := v.DefaultIdentity; d != nil {
		if len(d.Aud) > 0 {
			id.Aud = d.Aud
		}

		id.TTL = d.TTL
	}

	return id
}

// Issuer is the issuer the server's tokens name, without a trailing slash,
// and empty when oidc_issuer is unset.
func (s *ServerBlock) Issuer() string {
	if s == nil || s.OIDCIssuer == nil {
		return ""
	}

	return strings.TrimSuffix(*s.OIDCIssuer, "/")
}

// validateIssuer reports an oidc_issuer that is more than a scheme and a host.
// The server answers discovery at its root, so the issuer can carry no path.
func (s *ServerBlock) validateIssuer() hcl.Diagnostics {
	if s.OIDCIssuer == nil {
		return nil
	}

	u, ok := rest.HTTPURL(*s.OIDCIssuer)
	if ok && strings.Trim(u.Path, "/") == "" && u.RawQuery == "" && u.Fragment == "" {
		return nil
	}

	return hcl.Diagnostics{hclx.Error("Invalid oidc_issuer", fmt.Sprintf("The server block sets oidc_issuer "+
		"to %q. Write the URL the server's API is reached at, scheme and host only, as "+
		"https://vagabond.example.com, since discovery is answered at /.well-known/openid-configuration "+
		"under it.", *s.OIDCIssuer))}
}

// validateIdentity reports a default_identity whose ttl does not parse, is not
// above zero, or is longer than job.MaxIdentityTTL.
func (v *VaultBlock) validateIdentity() hcl.Diagnostics {
	id := v.Identity()
	if _, ok := id.Lifetime(); ok {
		return nil
	}

	return hcl.Diagnostics{hclx.Error("Invalid default_identity ttl", fmt.Sprintf("The vault block's "+
		"default_identity sets ttl to %q. Write a duration above zero and at most %s, as 15m.",
		*v.DefaultIdentity.TTL, job.FromDuration(job.MaxIdentityTTL)))}
}
