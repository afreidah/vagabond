// -------------------------------------------------------------------------------
// Workload Identity
//
// Author: Alex Freidah
//
// Tokens the server signs for a task, saying which namespace, job and task it
// is. Each identity block asks for one token, for the audiences it names, and
// hands it to the task in its environment or as a file under secrets/. The
// identity named vault_default is the one the server logs in to Vault with:
// the server's own default, unless the task declares its own.
// -------------------------------------------------------------------------------

package job

import (
	"io/fs"
	"time"
)

// VaultIdentity names the identity the server logs in to Vault with.
const VaultIdentity = "vault_default"

// How long an identity's token lives: DefaultIdentityTTL when its block sets
// no ttl, and never longer than MaxIdentityTTL.
const (
	DefaultIdentityTTL = 15 * time.Minute
	MaxIdentityTTL     = 12 * time.Hour
)

// IdentityMode is an identity file's permission bits. The file belongs to the
// workload's root, so any user the workload runs as can read it.
const IdentityMode fs.FileMode = 0o644

// Identity asks the server to sign a token for the task, for the audiences in
// Aud, living TTL. Env hands it over in the environment, and File as a file.
type Identity struct {
	Name string    `hcl:"name" json:"name"`
	Aud  []string  `hcl:"aud" json:"aud"`
	TTL  *Duration `hcl:"ttl,optional" json:"ttl,omitempty"`
	Env  bool      `hcl:"env,optional" json:"env,omitempty"`
	File bool      `hcl:"file,optional" json:"file,omitempty"`
}

// EnvName is the environment variable the token is handed over in when Env is
// set: VAGABOND_TOKEN_ and the identity's name.
func (i *Identity) EnvName() string {
	return "VAGABOND_TOKEN_" + i.Name
}

// Path is the file under the task directory the token is written to when File
// is set, which the task sees at /secrets/vagabond_<name>.jwt.
func (i *Identity) Path() string {
	return "secrets/vagabond_" + i.Name + ".jwt"
}

// Lifetime is how long the token lives, DefaultIdentityTTL when TTL is unset,
// and whether that is above zero and within MaxIdentityTTL.
func (i *Identity) Lifetime() (time.Duration, bool) {
	if i.TTL == nil {
		return DefaultIdentityTTL, true
	}

	ttl, err := i.TTL.Std()

	return ttl, err == nil && ttl > 0 && ttl <= MaxIdentityTTL
}
