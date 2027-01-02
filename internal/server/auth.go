// -------------------------------------------------------------------------------
// API Authentication
//
// Author: Alex Freidah
//
// Who may call the API. With client CAs configured, every request but health
// and the signing keys presents a verified certificate. With tokens
// configured, every request but those two carries one, and each route says
// what it needs: any token, read or write in the namespace the request acts
// in, or a management token. Each request is audited once answered.
// -------------------------------------------------------------------------------

package server

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/afreidah/vagabond/internal/api"
	"github.com/afreidah/vagabond/internal/telemetry"
	"github.com/afreidah/vagabond/internal/tlsconfig"
)

// -------------------------------------------------------------------------
// TYPES
// -------------------------------------------------------------------------

// The routes a client may ask without a certificate or a token: the two health
// checks, which load balancers and supervisors probe, and the public signing
// keys and discovery, which whoever trusts the tokens fetches presenting
// neither.
const (
	healthPath    = "/v1/health"
	livePath      = "/v1/health/live"
	jwksPath      = "/.well-known/jwks.json"
	discoveryPath = "/.well-known/openid-configuration"
)

// Access is what a route needs. Authenticated takes any token; Read and Write
// take that policy, or write for read, in the namespace the request acts in;
// Management takes a management token.
type Access int

const (
	Authenticated Access = iota
	Read
	Write
	Management
)

// String names the access, as a refusal shows it.
func (a Access) String() string {
	return [...]string{"any", "read", "write", "management"}[a]
}

// Token is an API token the server accepts: the name logs and records show for
// its requests, its secret, and its access in each namespace, Read or Write. A
// management token has every access everywhere.
type Token struct {
	Name       string
	Secret     string
	Management bool
	Namespaces map[string]Access
}

// token is a Token with the SHA-256 digest of its secret, which a request's
// secret is compared against.
type token struct {
	Token
	digest [sha256.Size]byte
}

// call is one request to a route as authentication and the audit log see it:
// the access its route needs and the token it authenticated with, then the
// namespace it acted in, the job its body named, what it answered and why it
// was refused or failed.
type call struct {
	need      Access
	token     *token
	namespace string
	job       string
	answer    any
	err       string
}

// callKey is the context key a call is kept under.
type callKey struct{}

// callOf returns the call r is serving, or nil for a route that takes no
// authentication.
func callOf(r *http.Request) *call {
	c, _ := r.Context().Value(callKey{}).(*call)

	return c
}

// -------------------------------------------------------------------------
// TOKENS
// -------------------------------------------------------------------------

// route serves h to requests holding need, checked by authenticate and
// encoded by wrap.
func (s *Server) route(need Access, h handler) http.HandlerFunc {
	return s.authenticate(need, s.wrap(h))
}

// authenticate serves next to requests holding need, with the request's call
// on its context, and audits the request once it is answered.
func (s *Server) authenticate(need Access, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, started := &call{need: need}, time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		r = r.WithContext(context.WithValue(r.Context(), callKey{}, c))

		s.admit(rec, r, c, next)
		s.audit(r, c, rec.status, time.Since(started))
	}
}

// admit answers 401 to a request carrying none of the server's tokens, and
// 403 to one without the management token its route needs. The rest go on
// with their token on c, and each line they log names it. Without tokens
// configured, every request goes on.
func (s *Server) admit(w http.ResponseWriter, r *http.Request, c *call, next http.HandlerFunc) {
	if len(s.tokens) == 0 {
		next(w, r)

		return
	}

	secret := presented(r)
	c.token = s.match(secret)

	switch {
	case c.token == nil:
		c.err = "this server requires an API token"
		if secret != "" {
			c.err = "this server does not accept the API token sent"
		}

		w.Header().Set("WWW-Authenticate", "Bearer")
		write(w, http.StatusUnauthorized, api.Error{Error: c.err})

	case c.need == Management && !c.token.Management:
		c.err = fmt.Sprintf("token %q is not a management token", c.token.Name)
		write(w, http.StatusForbidden, api.Error{Error: c.err})

	default:
		next(w, r.WithContext(telemetry.With(r.Context(), "token", c.token.Name)))
	}
}

// permit records namespace as the one the request acts in, and refuses with a
// 403 a request whose token lacks its route's access there. Without tokens
// configured, every request is permitted.
func (s *Server) permit(r *http.Request, namespace string) error {
	c := callOf(r)
	if c != nil {
		c.namespace = namespace
	}

	if len(s.tokens) == 0 {
		return nil
	}

	if c == nil || c.token == nil {
		return refuse(http.StatusForbidden, errors.New("the request was not authenticated"))
	}

	if c.token.Management || c.token.Namespaces[namespace] >= c.need {
		return nil
	}

	return refuse(http.StatusForbidden, fmt.Errorf("token %q has no %s access to namespace %q",
		c.token.Name, c.need, namespace))
}

// match returns the token whose secret is secret, or nil. Every digest is
// compared in constant time, so how long it takes says nothing about which
// token matched or how much of one did.
func (s *Server) match(secret string) *token {
	digest := sha256.Sum256([]byte(secret))

	var found *token

	for i := range s.tokens {
		if subtle.ConstantTimeCompare(digest[:], s.tokens[i].digest[:]) == 1 {
			found = &s.tokens[i]
		}
	}

	return found
}

// presented is the secret a request carries in X-Vagabond-Token, or else as a
// bearer token in Authorization.
func presented(r *http.Request) string {
	if secret := r.Header.Get(api.TokenHeader); secret != "" {
		return secret
	}

	scheme, secret, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if strings.EqualFold(scheme, "Bearer") {
		return secret
	}

	return ""
}

// caller names who sent a request: its token, or else the common name on its
// client certificate, empty when it authenticated with neither.
func caller(r *http.Request) string {
	if c := callOf(r); c != nil && c.token != nil {
		return c.token.Name
	}

	return tlsconfig.PeerName(r.TLS)
}

// -------------------------------------------------------------------------
// CLIENT CERTIFICATES
// -------------------------------------------------------------------------

// requireCertificate answers 401 to a request that presented no verified
// client certificate, and audits it, health checks, the signing keys and
// discovery aside. The listener verifies a certificate only when one is given,
// so those can still connect without one.
func (s *Server) requireCertificate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		open := slices.Contains([]string{healthPath, livePath, jwksPath, discoveryPath}, r.URL.Path)

		if !open && (r.TLS == nil || len(r.TLS.VerifiedChains) == 0) {
			c := &call{err: "this server requires a client certificate"}
			write(w, http.StatusUnauthorized, api.Error{Error: c.err})
			s.audit(r, c, http.StatusUnauthorized, 0)

			return
		}

		next.ServeHTTP(w, r)
	})
}
