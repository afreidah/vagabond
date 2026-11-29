// -------------------------------------------------------------------------------
// Template Rendering
//
// Author: Alex Freidah
//
// Each template is parsed, executed with the functions the task may call, and
// read as KEY=value lines; later templates win over earlier ones. Vault is
// logged in to only for a task with a vault block, and logged out of however
// the render ends.
// -------------------------------------------------------------------------------

package render

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"regexp"
	"text/template"
	"time"

	"github.com/hashicorp/go-envparse"
	"github.com/hashicorp/vault/api"

	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/identity"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/logging"
	"github.com/afreidah/vagabond/internal/ptr"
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

// Renderer renders tasks' templates. Vault and keys are nil on a server with
// no vault block, which still renders templates that read nothing from it.
type Renderer struct {
	vault  *vault.Client
	keys   *identity.Keyring
	logger *slog.Logger
}

// New is a renderer logging in to v with identities keys signs, logging a
// token it could not revoke to logger under its own name.
func New(v *vault.Client, keys *identity.Keyring, logger *slog.Logger) *Renderer {
	return &Renderer{vault: v, keys: keys, logger: logging.Named(logger, "render")}
}

// -------------------------------------------------------------------------
// RENDERING
// -------------------------------------------------------------------------

// Render returns what task's templates render for the execution rec records,
// nil when it has none. A task with a vault block reads Vault as a login made
// with an identity signed for rec, revoked before Render returns.
func (r *Renderer) Render(ctx context.Context, rec *execution.Record, task *job.Task) (map[string]string, error) {
	if len(task.Templates) == 0 {
		return nil, nil
	}

	// What a failed read was asked, said without anything Vault answered
	var failed error

	funcs := template.FuncMap{job.SecretFunc: func(string) (*api.Secret, error) { return nil, ErrNoVault }}

	if task.Vault != nil {
		session, err := r.login(ctx, rec, task.Vault)
		if err != nil {
			return nil, err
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

	env := make(map[string]string)

	for i := range task.Templates {
		vars, err := renderOne(&task.Templates[i], i+1, funcs, &failed)
		if err != nil {
			return nil, err
		}

		maps.Copy(env, vars)
	}

	return env, nil
}

// login signs an identity for rec and logs it in to Vault, as the role the
// task's vault block names or the server's default.
func (r *Renderer) login(ctx context.Context, rec *execution.Record, v *job.Vault) (*vault.Session, error) {
	if r.vault == nil || r.keys == nil {
		return nil, ErrNoVault
	}

	token, err := r.keys.Sign(identity.Claims{
		Namespace: rec.Namespace, Job: rec.Job, Task: rec.Task, Execution: rec.ID.String(),
	})
	if err != nil {
		return nil, err
	}

	return r.vault.Login(ctx, token, ptr.Deref(v.Role))
}

// revoke logs the task out of Vault even when ctx has ended, since an
// unrevoked token reads until it expires. A failure is logged, not returned:
// the render it served succeeded.
func (r *Renderer) revoke(ctx context.Context, session *vault.Session) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), revokeTimeout)
	defer cancel()

	if err := session.Revoke(ctx); err != nil {
		r.logger.WarnContext(ctx, "revoking a task's Vault token failed; it lasts until it expires", "error", err)
	}
}

// renderOne renders template number n and reads its output as KEY=value
// lines. A read that failed is reported as Vault was asked; every other error
// says only where.
func renderOne(t *job.Template, n int, funcs template.FuncMap, failed *error) (map[string]string, error) {
	tmpl, err := t.Parse(n, funcs)
	if err != nil {
		return nil, fmt.Errorf("template %d%s does not parse", n, at(err))
	}

	var out bytes.Buffer

	if err := tmpl.Execute(&out, nil); err != nil {
		if *failed != nil {
			return nil, fmt.Errorf("template %d%s: %w", n, at(err), *failed)
		}

		return nil, fmt.Errorf("template %d%s could not be rendered", n, at(err))
	}

	vars, err := envparse.Parse(&out)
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
