// -------------------------------------------------------------------------------
// Vault Client
//
// Author: Alex Freidah
//
// One Vault, its CA, its JWT auth mount, and the default role and identity: a
// login with a task's signed identity, reads as that login, and its
// revocation. Errors name what was asked and Vault's status, never what Vault
// returned. Each call is a client span calling Vault.
// -------------------------------------------------------------------------------

package vault

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/hashicorp/go-cleanhttp"
	"github.com/hashicorp/vault/api"

	"github.com/afreidah/vagabond/internal/config"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/telemetry"
	"github.com/afreidah/vagabond/internal/tlsconfig"
)

// -------------------------------------------------------------------------
// CONSTANTS
// -------------------------------------------------------------------------

// requestTimeout bounds each call to Vault, retries included, since a submit
// has no deadline of its own.
const requestTimeout = 30 * time.Second

// maxRetries is how often a call Vault refused with a 5xx or 412 is tried
// again, by the library itself.
const maxRetries = 2

// -------------------------------------------------------------------------
// TYPES
// -------------------------------------------------------------------------

// Client logs tasks in to one Vault. Logins share one connection pool.
// identity is what a task that declares no vault_default logs in with.
type Client struct {
	address   string
	transport *http.Transport
	mount     string
	role      string
	identity  job.Identity
	tel       *telemetry.Telemetry
}

// Session is one task's login, which reads as the token Vault issued it until
// Revoke. leased is set once a read takes out a lease, which revoking the
// token would revoke too.
type Session struct {
	api    *api.Client
	tel    *telemetry.Telemetry
	leased bool
}

// New is a client for the Vault cfg names, verified against cfg's CA or the
// system's roots, tracing its calls through tel. Nothing is read from VAULT_*
// variables.
func New(cfg *config.VaultBlock, tel *telemetry.Telemetry) (*Client, error) {
	tlsCfg, _, err := tlsconfig.Client(cfg.CA, "", "", "")
	if err != nil {
		return nil, fmt.Errorf("vault ca: %w", err)
	}

	transport := cleanhttp.DefaultPooledTransport()
	transport.TLSClientConfig = tlsCfg

	c := &Client{
		address: cfg.Address, transport: transport, mount: cfg.AuthMount(), role: cfg.Role, identity: cfg.Identity(), tel: tel,
	}

	// Building one library client checks the address and VAULT_* now, not at a task's submit; nothing is sent
	if _, err := c.connect(""); err != nil {
		return nil, err
	}

	return c, nil
}

// -------------------------------------------------------------------------
// LOGIN AND READS
// -------------------------------------------------------------------------

// Identity is the identity a task logs in with when it declares no
// vault_default of its own, from the vault block's default_identity.
func (c *Client) Identity() job.Identity {
	return c.identity
}

// Login logs in at the JWT auth mount with jwt, the task's signed identity, as
// role, else the client's default role, else the auth method's own default,
// and returns a session reading as the token Vault issued.
func (c *Client) Login(ctx context.Context, jwt, role string) (*Session, error) {
	anonymous, err := c.connect("")
	if err != nil {
		return nil, err
	}

	data := map[string]any{"jwt": jwt}
	if role = cmp.Or(role, c.role); role != "" {
		data["role"] = role
	}

	path := "auth/" + c.mount + "/login"

	login, err := telemetry.Run(ctx, c.tel, call("vault.login"), func(ctx context.Context) (*api.Secret, error) {
		return anonymous.Logical().WriteWithContext(ctx, path, data)
	})
	if err != nil {
		return nil, failure("logging in at "+path, err)
	}

	if login == nil || login.Auth == nil || login.Auth.ClientToken == "" {
		return nil, fmt.Errorf("logging in at %s: Vault issued no token", path)
	}

	session, err := c.connect(login.Auth.ClientToken)
	if err != nil {
		return nil, err
	}

	return &Session{api: session, tel: c.tel}, nil
}

// Read returns the secret at path as Vault answers it. Nothing at the path is
// an error, so a template never renders an empty value by mistake.
func (s *Session) Read(ctx context.Context, path string) (*api.Secret, error) {
	secret, err := telemetry.Run(ctx, s.tel, call("vault.read"), func(ctx context.Context) (*api.Secret, error) {
		return s.api.Logical().ReadWithContext(ctx, path)
	})
	if err != nil {
		return nil, failure("reading "+path, err)
	}

	if secret == nil {
		return nil, fmt.Errorf("reading %s: Vault holds nothing there", path)
	}

	s.leased = s.leased || secret.LeaseID != ""

	return secret, nil
}

// Leased reports whether any read took out a lease, as a dynamic secret such
// as database credentials does, which lasts only as long as the token.
func (s *Session) Leased() bool {
	return s.leased
}

// Revoke revokes the session's token, so it is good for no longer than the
// render that needed it.
func (s *Session) Revoke(ctx context.Context) error {
	err := telemetry.RunErr(ctx, s.tel, call("vault.revoke"), func(ctx context.Context) error {
		return s.api.Auth().Token().RevokeSelfWithContext(ctx, "")
	})
	if err != nil {
		return failure("revoking the task's Vault token", err)
	}

	return nil
}

// call is the span of a call to Vault named name.
func call(name string) telemetry.Op {
	return telemetry.Op{Name: name, Peer: "vault"}
}

// -------------------------------------------------------------------------
// HELPERS
// -------------------------------------------------------------------------

// connect is a library client on the shared pool, reading as token, or as no
// one when it is empty. The library takes a token, a namespace and headers
// from VAULT_* whatever its config says, so each is replaced.
func (c *Client) connect(token string) (*api.Client, error) {
	client, err := api.NewClient(&api.Config{
		Address:    c.address,
		HttpClient: &http.Client{Transport: c.transport},
		Timeout:    requestTimeout,
		MaxRetries: maxRetries,
	})
	if err != nil {
		return nil, fmt.Errorf("vault client for %s: %w", c.address, err)
	}

	client.ClearNamespace()
	client.SetHeaders(http.Header{api.RequestHeaderName: {"true"}})
	client.SetToken(token)

	return client, nil
}

// failure says what was asked and how Vault answered: its status and its own
// messages, which name paths and roles but never a secret's value.
func failure(doing string, err error) error {
	if refused, ok := errors.AsType[*api.ResponseError](err); ok {
		return fmt.Errorf("%s: Vault answered %d: %s", doing, refused.StatusCode, strings.Join(refused.Errors, "; "))
	}

	return fmt.Errorf("%s: %w", doing, err)
}
