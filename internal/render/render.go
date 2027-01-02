// -------------------------------------------------------------------------------
// Template Rendering
//
// Author: Alex Freidah
//
// A task's secrets are fetched first, Vault's and then each job plugin's in
// task order, so its config and env read them and its templates see them
// through env. Each template is parsed and executed with the functions the
// task may call, then read as KEY=value lines, later templates winning over
// earlier ones, or kept whole as a file. Vault is logged in to only for a task
// with a vault block, and logged out of however the render ends unless a read
// took out a lease. Each identity the task is handed is signed last, into its
// environment or a file.
// -------------------------------------------------------------------------------

package render

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"text/template"
	"time"

	"github.com/hashicorp/go-envparse"
	"github.com/hashicorp/vault/api"
	"github.com/zclconf/go-cty/cty"
	ctyjson "github.com/zclconf/go-cty/cty/json"

	"github.com/afreidah/vagabond/internal/identity"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/ptr"
	"github.com/afreidah/vagabond/internal/telemetry"
	"github.com/afreidah/vagabond/internal/vault"
)

// -------------------------------------------------------------------------
// CONSTANTS
// -------------------------------------------------------------------------

// revokeTimeout bounds revoking a task's Vault token, which runs even after
// the submit's own context ends.
const revokeTimeout = 10 * time.Second

// ErrNoVault reports a task with a vault block on a server with none, which
// configuration validation makes rare: no provider takes such a task.
var ErrNoVault = errors.New("the server has no vault block, so nothing can log in to Vault")

// location finds a template error's line, which Go's template engine writes
// before anything that could quote a value.
var location = regexp.MustCompile(`^template: \d+:(\d+)`)

// envName is what an environment variable may be called on every platform.
var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// -------------------------------------------------------------------------
// TYPES
// -------------------------------------------------------------------------

// Plugins is the job plugins a secret names as its provider.
type Plugins interface {
	Fetch(ctx context.Context, plugin string, w identity.Workload, path string, env map[string]string) (
		map[string]string, error)
}

// Renderer fetches tasks' secrets, renders their templates and signs their
// identities. Vault is nil on a server with no vault block, which still
// renders templates that read nothing from it.
type Renderer struct {
	vault   *vault.Client
	keys    *identity.Keyring
	plugins Plugins
	tel     *telemetry.Telemetry
}

// New is a renderer logging in to v with identities keys signs and fetching
// plugin secrets from plugins, logging a token it could not revoke through tel
// under its own name.
func New(v *vault.Client, keys *identity.Keyring, plugins Plugins, tel *telemetry.Telemetry) *Renderer {
	return &Renderer{vault: v, keys: keys, plugins: plugins, tel: tel.Named("render")}
}

// -------------------------------------------------------------------------
// RENDERING
// -------------------------------------------------------------------------

// Render is the copy of task holding what is fetched and rendered for the
// workload w: its secrets, what its templates render, and a token for each
// identity it is handed. It is task itself when nothing renders.
func (r *Renderer) Render(ctx context.Context, w identity.Workload, task *job.Task) (*job.Task, error) {
	if !task.Renders() {
		return task, nil
	}

	rendered := job.Rendered{Secrets: make(map[string]cty.Value), Env: make(map[string]string)}

	// One login, made for w, serves the Vault secrets and the templates; nothing else needs one
	var session *vault.Session

	if task.Vault != nil && (len(task.Templates) > 0 || slices.ContainsFunc(task.Secrets, func(s job.Secret) bool {
		return s.Vault()
	})) {
		var err error
		if session, err = r.login(ctx, w, task); err != nil {
			return nil, err
		}

		defer r.revoke(ctx, session)
	}

	if err := r.fetch(ctx, session, w, task, rendered.Secrets); err != nil {
		return nil, err
	}

	// A key a secret lacks fails here, naming it, rather than leaving a config value unset
	filled := task.WithRendered(rendered)
	if diags := filled.CheckReferences(); diags.HasErrors() {
		return nil, diags
	}

	// Templates read the environment as the secrets fill it in
	if err := templates(ctx, session, filled, &rendered); err != nil {
		return nil, err
	}

	// Tokens go in after the templates, so no template replaces one
	if err := r.tokens(w, task, &rendered); err != nil {
		return nil, err
	}

	return task.WithRendered(rendered), nil
}

// fetch reads the task's Vault secrets through session, then each secret a job
// plugin provides for the workload w, one at a time in task order, into
// values, so each plugin secret's env reads the secrets declared before it.
// Registration refused a provider no plugin is, and a vault secret in a task
// with no vault block.
func (r *Renderer) fetch(
	ctx context.Context, session *vault.Session, w identity.Workload, task *job.Task, values map[string]cty.Value,
) error {
	for i := range task.Secrets {
		if s := &task.Secrets[i]; s.Vault() {
			value, err := readVault(ctx, session, s)
			if err != nil {
				return err
			}

			values[s.Name] = value
		}
	}

	for i := range task.Secrets {
		if s := &task.Secrets[i]; !s.Vault() {
			value, err := r.readPlugin(ctx, w, task, s, values)
			if err != nil {
				return err
			}

			values[s.Name] = value
		}
	}

	return nil
}

// readVault reads the vault secret s through session, its answer as one HCL
// object, so a number stays a number.
func readVault(ctx context.Context, session *vault.Session, s *job.Secret) (cty.Value, error) {
	answer, err := session.Read(ctx, s.VaultPath())
	if err != nil {
		return cty.NilVal, fmt.Errorf("secret %q: %w", s.Name, err)
	}

	data := answer.Data

	// A KV version 2 answer holds the secret under data, beside its metadata
	if s.KV2() {
		data, _ = data["data"].(map[string]any)
	}

	if data == nil {
		return cty.NilVal, fmt.Errorf("secret %q: Vault holds no values at %s", s.Name, s.VaultPath())
	}

	value, err := valueOf(data)
	if err != nil {
		return cty.NilVal, fmt.Errorf("secret %q: Vault's answer at %s could not be read as values", s.Name,
			s.VaultPath())
	}

	return value, nil
}

// readPlugin asks the job plugin s names for it, for the workload w, sending
// s's env as it reads with fetched, the secrets read so far. The answer is an
// HCL object of strings.
func (r *Renderer) readPlugin(
	ctx context.Context, w identity.Workload, task *job.Task, s *job.Secret, fetched map[string]cty.Value,
) (cty.Value, error) {
	env, diags := s.Env.Attributes(job.SecretContext(task.Vars, fetched))
	if diags.HasErrors() {
		return cty.NilVal, diags
	}

	answer, err := r.plugins.Fetch(ctx, s.Provider, w, s.Path, env)
	if err != nil {
		return cty.NilVal, fmt.Errorf("secret %q: %w", s.Name, err)
	}

	values := make(map[string]cty.Value, len(answer))
	for key, value := range answer {
		values[key] = cty.StringVal(value)
	}

	return cty.ObjectVal(values), nil
}

// valueOf is data, the JSON Vault answered, as the HCL value the same JSON
// reads as.
func valueOf(data map[string]any) (cty.Value, error) {
	text, err := json.Marshal(data)
	if err != nil {
		return cty.NilVal, err
	}

	typ, err := ctyjson.ImpliedType(text)
	if err != nil {
		return cty.NilVal, err
	}

	return ctyjson.Unmarshal(text, typ)
}

// templates renders the task's templates into rendered, reading Vault through
// session, which is nil for a task with no vault block. env reads the task's
// environment as it stands before any template renders.
func templates(ctx context.Context, session *vault.Session, task *job.Task, rendered *job.Rendered) error {
	if len(task.Templates) == 0 {
		return nil
	}

	environ, diags := task.Environment()
	if diags.HasErrors() {
		return diags
	}

	// What a failed read was asked, said without anything Vault answered
	var failed error

	every := template.FuncMap{
		job.EnvFunc: func(name string) string { return environ[name] },
		job.SecretFunc: func(path string) (*api.Secret, error) {
			secret, err := session.Read(ctx, path)
			if err != nil {
				failed = err
			}

			return secret, err
		},
		job.PayloadFunc: func() string { return string(task.Payload) },
	}

	// Registration refused a template calling one its task lacks, such as secret without a vault block
	funcs := make(template.FuncMap)
	for _, name := range task.TemplateFuncs() {
		funcs[name] = every[name]
	}

	for i := range task.Templates {
		tmpl, n := &task.Templates[i], i+1

		text, err := execute(tmpl, n, funcs, &failed)
		if err != nil {
			return err
		}

		// A file template's path and mode were checked when the job was read
		if !tmpl.Env {
			file, _ := tmpl.Path()
			mode, _ := tmpl.Mode()
			rendered.Files = append(rendered.Files, job.RenderedFile{Path: file, Content: text, Mode: mode})

			continue
		}

		vars, err := parseEnv(text, n)
		if err != nil {
			return err
		}

		maps.Copy(rendered.Env, vars)
	}

	return nil
}

// tokens signs a token for the workload w for each identity the task hands
// over, into rendered's environment, its files, or both.
func (r *Renderer) tokens(w identity.Workload, task *job.Task, rendered *job.Rendered) error {
	for i := range task.Identities {
		id := &task.Identities[i]
		if !id.Env && !id.File {
			continue
		}

		token, err := r.sign(w, id)
		if err != nil {
			return err
		}

		if id.Env {
			rendered.Env[id.EnvName()] = token
		}

		if id.File {
			rendered.Files = append(rendered.Files, job.RenderedFile{Path: id.Path(), Content: token, Mode: job.IdentityMode})
		}
	}

	return nil
}

// login signs the task's vault_default identity for the workload w, or the
// server's default when it declares none, and logs in to Vault with it as the
// role the task's vault block names or the server's default.
func (r *Renderer) login(ctx context.Context, w identity.Workload, task *job.Task) (*vault.Session, error) {
	if r.vault == nil {
		return nil, ErrNoVault
	}

	id, ok := task.Identity(job.VaultIdentity)
	if !ok {
		fallback := r.vault.Identity()
		id = &fallback
	}

	token, err := r.sign(w, id)
	if err != nil {
		return nil, err
	}

	return r.vault.Login(ctx, token, ptr.Deref(task.Vault.Role))
}

// sign returns a token for the workload w with id's audiences and lifetime,
// which were checked when the job or the configuration was read.
func (r *Renderer) sign(w identity.Workload, id *job.Identity) (string, error) {
	ttl, _ := id.Lifetime()

	return r.keys.Sign(w, id.Aud, ttl)
}

// revoke logs the task out of Vault even when ctx has ended, since an
// unrevoked token reads until it expires. A token whose reads took out a lease
// is left to expire at its TTL instead, since revoking it would revoke the
// credentials the task was just given. A failure is logged, not returned: the
// render it served succeeded.
func (r *Renderer) revoke(ctx context.Context, session *vault.Session) {
	if session.Leased() {
		return
	}

	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), revokeTimeout)
	defer cancel()

	if err := session.Revoke(ctx); err != nil {
		r.tel.WarnContext(ctx, "revoking a task's Vault token failed; it lasts until it expires", "error", err)
	}
}

// execute renders template number n. A read that failed is reported as Vault
// was asked; every other error says only where, since its text could quote a
// value.
func execute(t *job.Template, n int, funcs template.FuncMap, failed *error) (string, error) {
	tmpl, err := t.Parse(n, funcs)
	if err != nil {
		return "", fmt.Errorf("template %d%s does not parse", n, at(err))
	}

	var out strings.Builder

	if err := tmpl.Execute(&out, nil); err != nil {
		if *failed != nil {
			return "", fmt.Errorf("template %d%s: %w", n, at(err), *failed)
		}

		return "", fmt.Errorf("template %d%s could not be rendered", n, at(err))
	}

	return out.String(), nil
}

// parseEnv reads what template number n rendered as KEY=value lines, each key
// a valid environment variable name.
func parseEnv(text string, n int) (map[string]string, error) {
	vars, err := envparse.Parse(strings.NewReader(text))
	if err != nil {
		if parse, ok := errors.AsType[*envparse.ParseError](err); ok {
			return nil, fmt.Errorf("template %d renders line %d, which is not KEY=value", n, parse.Line)
		}

		return nil, fmt.Errorf("template %d renders something that is not KEY=value lines", n)
	}

	for key := range vars {
		if !envName.MatchString(key) {
			return nil, fmt.Errorf("template %d renders a key that is not an environment variable name, "+
				"which is letters, digits and underscores, not starting with a digit", n)
		}
	}

	return vars, nil
}

// at is ", line N" for a template error that names its line, else nothing.
func at(err error) string {
	if m := location.FindStringSubmatch(err.Error()); m != nil {
		return ", line " + m[1]
	}

	return ""
}
