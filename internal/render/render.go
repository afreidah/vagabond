// -------------------------------------------------------------------------------
// Template Rendering
//
// Author: Alex Freidah
//
// Each template is parsed and executed with the functions the task may call,
// then read as KEY=value lines, later templates winning over earlier ones, or
// kept whole as a file. Vault is logged in to only for a task with a vault
// block, and logged out of however the render ends. Each identity the task is
// handed is signed last, into its environment or a file.
// -------------------------------------------------------------------------------

package render

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"strings"
	"text/template"
	"time"

	"github.com/hashicorp/go-envparse"
	"github.com/hashicorp/vault/api"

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

// Renderer renders tasks' templates and signs their identities. Vault is nil
// on a server with no vault block, which still renders templates that read
// nothing from it.
type Renderer struct {
	vault *vault.Client
	keys  *identity.Keyring
	tel   *telemetry.Telemetry
}

// New is a renderer logging in to v with identities keys signs, logging a
// token it could not revoke through tel under its own name.
func New(v *vault.Client, keys *identity.Keyring, tel *telemetry.Telemetry) *Renderer {
	return &Renderer{vault: v, keys: keys, tel: tel.Named("render")}
}

// -------------------------------------------------------------------------
// RENDERING
// -------------------------------------------------------------------------

// Render is the copy of task holding what is rendered for the workload w: what
// its templates render, and a token for each identity it is handed. It is task
// itself when nothing renders.
func (r *Renderer) Render(ctx context.Context, w identity.Workload, task *job.Task) (*job.Task, error) {
	if !task.Renders() {
		return task, nil
	}

	rendered, err := r.templates(ctx, w, task)
	if err != nil {
		return nil, err
	}

	// Tokens go in after the templates, so no template replaces one
	for i := range task.Identities {
		id := &task.Identities[i]
		if !id.Env && !id.File {
			continue
		}

		token, err := r.sign(w, id)
		if err != nil {
			return nil, err
		}

		if id.Env {
			rendered.Env[id.EnvName()] = token
		}

		if id.File {
			rendered.Files = append(rendered.Files, job.RenderedFile{Path: id.Path(), Content: token, Mode: job.IdentityMode})
		}
	}

	return task.WithRendered(rendered), nil
}

// templates renders the task's templates for the workload w. A task with a
// vault block reads Vault as a login made for w, revoked before templates
// returns. env reads the task's environment as it stands before any template
// renders.
func (r *Renderer) templates(ctx context.Context, w identity.Workload, task *job.Task) (job.Rendered, error) {
	rendered := job.Rendered{Env: make(map[string]string)}
	if len(task.Templates) == 0 {
		return rendered, nil
	}

	environ, diags := task.Environment()
	if diags.HasErrors() {
		return job.Rendered{}, diags
	}

	// What a failed read was asked, said without anything Vault answered
	var failed error

	funcs := template.FuncMap{job.EnvFunc: func(name string) string { return environ[name] }}

	// Registration refused a template calling secret in a task with no vault block
	if task.Vault != nil {
		session, err := r.login(ctx, w, task)
		if err != nil {
			return job.Rendered{}, err
		}

		defer r.revoke(ctx, session)

		funcs[job.SecretFunc] = func(path string) (*api.Secret, error) {
			secret, err := session.Read(ctx, path)
			if err != nil {
				failed = err
			}

			return secret, err
		}
	}

	for i := range task.Templates {
		tmpl, n := &task.Templates[i], i+1

		text, err := execute(tmpl, n, funcs, &failed)
		if err != nil {
			return job.Rendered{}, err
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
			return job.Rendered{}, err
		}

		maps.Copy(rendered.Env, vars)
	}

	return rendered, nil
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
// unrevoked token reads until it expires. A failure is logged, not returned:
// the render it served succeeded.
func (r *Renderer) revoke(ctx context.Context, session *vault.Session) {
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
