// -------------------------------------------------------------------------------
// Secrets - values a task reads into its config and env
//
// Author: Alex Freidah
//
// A secret block names a value the server fetches at submit, read in the
// task's config and env as ${secret.<name>.<key>}. Until a submit fetches it,
// each reference stands as its own text, as metadata does before dispatch, and
// the values reach only that submission's copy of the task.
// -------------------------------------------------------------------------------

package job

import (
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/zclconf/go-cty/cty"

	"github.com/afreidah/vagabond/internal/ptr"
)

// SecretVar is the variable a task's config and env read its secrets through,
// as ${secret.<name>.<key>}.
const SecretVar = "secret"

// SecretProviderVault is the provider that reads Vault with the task's own
// login, and the only one there is.
const SecretProviderVault = "vault"

// EngineKV and EngineKV2 are the Vault KV versions a vault secret's path can
// be on. A secret that names neither reads version 1.
const (
	EngineKV  = "kv"
	EngineKV2 = "kv_v2"
)

// Secret is one secret block: the provider that fetches it, the path it
// reads, and the provider's settings.
type Secret struct {
	Name     string        `hcl:"name,label" json:"name"`
	Provider string        `hcl:"provider" json:"provider"`
	Path     string        `hcl:"path" json:"path"`
	Config   *SecretConfig `hcl:"config,block" json:"config,omitempty"`
}

// SecretConfig is a vault secret's settings: the KV version its path is on,
// EngineKV or EngineKV2.
type SecretConfig struct {
	Engine *string `hcl:"engine,optional" json:"engine,omitempty"`
}

// KV2 reports whether the secret reads a KV version 2 mount, whose answer
// holds the secret under data, beside its metadata.
func (s *Secret) KV2() bool {
	return s.Config != nil && ptr.Deref(s.Config.Engine) == EngineKV2
}

// VaultPath is where Vault is read: the path as written, with data/ after the
// mount on a KV version 2 mount unless the path holds it already.
func (s *Secret) VaultPath() string {
	mount, rest, _ := strings.Cut(s.Path, "/")
	if !s.KV2() || strings.HasPrefix(rest, "data/") {
		return s.Path
	}

	return mount + "/data/" + rest
}

// SecretContext is parent with the secret variable holding values, each
// secret's name to what it reads as: references to itself until a submit,
// then what was fetched.
func SecretContext(parent *hcl.EvalContext, values map[string]cty.Value) *hcl.EvalContext {
	child := parent.NewChild()
	child.Variables = map[string]cty.Value{SecretVar: cty.ObjectVal(values)}

	return child
}
