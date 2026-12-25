// -------------------------------------------------------------------------------
// Signing Keys and Discovery Routes
//
// Author: Alex Freidah
//
// The public half of every identity signing key the server holds, as a JSON
// Web Key Set, which whoever trusts tasks' identities reads to verify them:
// Vault's JWT auth method from its jwks_url, or a cloud through the OpenID
// Connect discovery document a server with an issuer answers. Neither route
// takes a token or a certificate.
// -------------------------------------------------------------------------------

package server

import (
	"errors"
	"net/http"

	"github.com/afreidah/vagabond/internal/identity"
)

// errNoIssuer answers a discovery request to a server that names no issuer.
var errNoIssuer = errors.New("this server answers no discovery: its configuration sets no oidc_issuer")

// discoveryDocument is the OpenID Connect discovery document for the server's
// issuer: where its signing keys are, and how its tokens are signed.
type discoveryDocument struct {
	Issuer        string   `json:"issuer"`
	JWKSURI       string   `json:"jwks_uri"`
	Algorithms    []string `json:"id_token_signing_alg_values_supported"`
	ResponseTypes []string `json:"response_types_supported"`
	SubjectTypes  []string `json:"subject_types_supported"`
}

// jwks answers with the public signing keys, and 503 before the server's
// first read of them.
func (s *Server) jwks(*http.Request) (any, error) {
	set, err := s.keys.JWKS()
	if err != nil {
		return nil, refuse(http.StatusServiceUnavailable, err)
	}

	return set, nil
}

// discovery answers with the discovery document for the server's issuer, and
// 404 on a server that names none.
func (s *Server) discovery(*http.Request) (any, error) {
	if s.issuer == "" {
		return nil, refuse(http.StatusNotFound, errNoIssuer)
	}

	return discoveryDocument{
		Issuer:        s.issuer,
		JWKSURI:       s.issuer + jwksPath,
		Algorithms:    []string{string(identity.Algorithm)},
		ResponseTypes: []string{"id_token"},
		SubjectTypes:  []string{"public"},
	}, nil
}
