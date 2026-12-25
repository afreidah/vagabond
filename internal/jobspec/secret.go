// -------------------------------------------------------------------------------
// Secret Validation
//
// Author: Alex Freidah
//
// Rules for a task's secret blocks, and what its config and env read them as
// before a submit fetches them: each reference stands as its own text, as
// metadata does before dispatch, and a reference to a secret the task never
// declared fails here.
// -------------------------------------------------------------------------------

package jobspec

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"

	"github.com/afreidah/vagabond/internal/job"
)

// secretName is what a secret may be called: a name HCL reads after a dot,
// as in ${secret.db.password}.
var secretName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

// -------------------------------------------------------------------------
// VALIDATION
// -------------------------------------------------------------------------

// validateSecrets checks each of the task's secret blocks, and that no two
// share a name.
func validateSecrets(jobName string, task *job.Task) hcl.Diagnostics {
	var diags hcl.Diagnostics

	seen := make(map[string]bool, len(task.Secrets))

	for i := range task.Secrets {
		s := &task.Secrets[i]

		if seen[s.Name] {
			diags = append(diags, taskError(jobName, task, "Duplicate secret name",
				fmt.Sprintf("Two secrets are named %q. A reference reads a secret by its name, so each must "+
					"differ.", s.Name)))
		}

		seen[s.Name] = true

		diags = append(diags, validateSecret(jobName, task, s)...)
	}

	return diags
}

// validateSecret checks one secret: a name a reference can read, the vault
// provider with a vault block to log in with, a path, and a KV version Vagabond
// knows.
func validateSecret(jobName string, task *job.Task, s *job.Secret) hcl.Diagnostics {
	var diags hcl.Diagnostics

	if !secretName.MatchString(s.Name) {
		diags = append(diags, taskError(jobName, task, "Invalid secret name",
			fmt.Sprintf("A secret is named %q. Use up to 128 letters, digits and underscores, not starting with "+
				"a digit, as db, since it is read as ${secret.<name>.<key>}.", s.Name)))
	}

	switch {
	case s.Provider != job.SecretProviderVault:
		diags = append(diags, taskError(jobName, task, "Unknown secret provider",
			fmt.Sprintf("Secret %q names provider %q. The one provider is %s.", s.Name, s.Provider,
				job.SecretProviderVault)))
	case task.Vault == nil:
		diags = append(diags, taskError(jobName, task, "Secret without a vault block",
			fmt.Sprintf("Secret %q reads Vault, which takes the task's own Vault login. Add a vault block to "+
				"the task.", s.Name)))
	}

	if strings.Trim(s.Path, "/") == "" {
		diags = append(diags, taskError(jobName, task, "Secret without a path",
			fmt.Sprintf("Secret %q sets path to nothing. Name where it is read, as kv/app/db.", s.Name)))
	}

	if s.Config != nil && s.Config.Engine != nil && *s.Config.Engine != job.EngineKV &&
		*s.Config.Engine != job.EngineKV2 {
		diags = append(diags, taskError(jobName, task, "Invalid secret engine",
			fmt.Sprintf("Secret %q sets engine to %q. Write %s for a KV version 1 mount or %s for version 2.",
				s.Name, *s.Config.Engine, job.EngineKV, job.EngineKV2)))
	}

	return diags
}

// -------------------------------------------------------------------------
// REFERENCES
// -------------------------------------------------------------------------

// secretReferences binds each key the task's config and env read to its own
// reference, so ${secret.db.password} reads as that text until a submit, and a
// job plugin sees and changes the reference rather than a value. A secret
// never read is an empty object, and one never declared is absent, so reading
// it fails.
func secretReferences(task *job.Task) map[string]cty.Value {
	keys := make(map[string]map[string]cty.Value, len(task.Secrets))
	for _, s := range task.Secrets {
		keys[s.Name] = map[string]cty.Value{}
	}

	for _, ref := range references(task) {
		name, key, ok := secretKey(ref)
		if read, declared := keys[name]; ok && declared {
			read[key] = cty.StringVal("${" + job.SecretVar + "." + name + accessor(key) + "}")
		}
	}

	values := make(map[string]cty.Value, len(keys))
	for name, read := range keys {
		values[name] = cty.ObjectVal(read)
	}

	return values
}

// references is every variable the task's config and env attributes read.
// Nested config blocks are reported by checkConfigBlocks.
func references(task *job.Task) []hcl.Traversal {
	var refs []hcl.Traversal

	for _, block := range []*job.RawBlock{task.Config, task.Env} {
		if block == nil || block.Body == nil {
			continue
		}

		attrs, _ := block.Body.JustAttributes()
		for _, attr := range attrs {
			refs = append(refs, attr.Expr.Variables()...)
		}
	}

	return refs
}

// secretKey is the secret and the key ref reads, as secret.db.password and
// secret.db["tls.crt"] do, and false for any other reference.
func secretKey(ref hcl.Traversal) (name, key string, ok bool) {
	if len(ref) < 3 || ref.RootName() != job.SecretVar {
		return "", "", false
	}

	if name, ok = step(ref[1]); !ok {
		return "", "", false
	}

	key, ok = step(ref[2])

	return name, key, ok
}

// step is the name one step of a reference reads: an attribute's, or an
// index's when it is a string.
func step(s hcl.Traverser) (string, bool) {
	switch s := s.(type) {
	case hcl.TraverseAttr:
		return s.Name, true
	case hcl.TraverseIndex:
		if s.Key.Type() == cty.String && s.Key.IsKnown() && !s.Key.IsNull() {
			return s.Key.AsString(), true
		}
	}

	return "", false
}

// accessor is how a reference reads key: .key for a name HCL reads after a
// dot, ["key"] for any other.
func accessor(key string) string {
	if hclsyntax.ValidIdentifier(key) {
		return "." + key
	}

	return "[" + strconv.Quote(key) + "]"
}
