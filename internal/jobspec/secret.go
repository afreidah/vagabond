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

// validateSecrets checks each of the task's secret blocks, that no two share a
// name, and that each one's env reads only the secrets declared before it,
// since they are fetched in order.
func validateSecrets(jobName string, task *job.Task) hcl.Diagnostics {
	var diags hcl.Diagnostics

	seen := make(map[string]bool, len(task.Secrets))

	for i := range task.Secrets {
		s := &task.Secrets[i]

		diags = append(diags, validateSecret(jobName, task, s)...)
		diags = append(diags, laterSecrets(jobName, task, s, seen)...)

		if seen[s.Name] {
			diags = append(diags, taskError(jobName, task, "Duplicate secret name",
				fmt.Sprintf("Two secrets are named %q. A reference reads a secret by its name, so each must "+
					"differ.", s.Name)))
		}

		seen[s.Name] = true
	}

	return diags
}

// validateSecret checks one secret: a name a reference can read, a provider,
// a path, and the settings its provider takes: a vault block to log in with
// and a KV version Vagabond knows for Vault, an env block for a plugin.
func validateSecret(jobName string, task *job.Task, s *job.Secret) hcl.Diagnostics {
	var diags hcl.Diagnostics

	if !secretName.MatchString(s.Name) {
		diags = append(diags, taskError(jobName, task, "Invalid secret name",
			fmt.Sprintf("A secret is named %q. Use up to 128 letters, digits and underscores, not starting with "+
				"a digit, as db, since it is read as ${secret.<name>.<key>}.", s.Name)))
	}

	switch {
	case s.Provider == "":
		diags = append(diags, taskError(jobName, task, "Secret without a provider",
			fmt.Sprintf("Secret %q sets provider to nothing. Name %s, or a job plugin that fetches secrets.",
				s.Name, job.SecretProviderVault)))
	case s.Vault() && task.Vault == nil:
		diags = append(diags, taskError(jobName, task, "Secret without a vault block",
			fmt.Sprintf("Secret %q reads Vault, which takes the task's own Vault login. Add a vault block to "+
				"the task.", s.Name)))
	case s.Vault() && s.Env != nil:
		diags = append(diags, taskError(jobName, task, "Env block on a vault secret",
			fmt.Sprintf("Secret %q reads Vault, which takes no env block. Only a secret a job plugin fetches "+
				"sends one.", s.Name)))
	case !s.Vault() && s.Config != nil:
		diags = append(diags, taskError(jobName, task, "Config block on a plugin secret",
			fmt.Sprintf("Secret %q is fetched by job plugin %q, which takes no config block. Send it what it "+
				"needs in an env block.", s.Name, s.Provider)))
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

// laterSecrets refuses each secret s's env reads that is not among earlier,
// the secrets declared before it.
func laterSecrets(jobName string, task *job.Task, s *job.Secret, earlier map[string]bool) hcl.Diagnostics {
	var diags hcl.Diagnostics

	for _, ref := range blockReferences(s.Env) {
		if name, _, ok := secretKey(ref); ok && !earlier[name] {
			diags = append(diags, taskError(jobName, task, "Secret reads a later secret",
				fmt.Sprintf("Secret %q reads secret %q in its env block. Secrets are fetched in the order they "+
					"are declared, so a secret's env reads only the secrets above it.", s.Name, name)))
		}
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

// references is every variable the task's config and env attributes read, and
// its secrets' env attributes. Nested config blocks are reported by
// checkConfigBlocks.
func references(task *job.Task) []hcl.Traversal {
	refs := blockReferences(task.Config)
	refs = append(refs, blockReferences(task.Env)...)

	for i := range task.Secrets {
		refs = append(refs, blockReferences(task.Secrets[i].Env)...)
	}

	return refs
}

// blockReferences is every variable block's attributes read, none for a nil
// block.
func blockReferences(block *job.RawBlock) []hcl.Traversal {
	if block == nil || block.Body == nil {
		return nil
	}

	var refs []hcl.Traversal

	attrs, _ := block.Body.JustAttributes()
	for _, attr := range attrs {
		refs = append(refs, attr.Expr.Variables()...)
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
