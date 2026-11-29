// -------------------------------------------------------------------------------
// Signing Keys Route
//
// Author: Alex Freidah
//
// The public half of every identity signing key the server holds, as a JSON
// Web Key Set, which Vault's JWT auth method reads from its jwks_url to verify
// the identities tasks log in with. It takes no token and no certificate.
// -------------------------------------------------------------------------------

package server

import (
	"errors"
	"net/http"
)

// errNoIdentities answers a request for the signing keys of a server that
// signs no identities.
var errNoIdentities = errors.New("this server signs no identities: its configuration has no vault block")

// jwks answers with the public signing keys: 404 on a server without Vault,
// and 503 before its first read of the keys.
func (s *Server) jwks(_ http.ResponseWriter, _ *http.Request) (any, error) {
	if s.keys == nil {
		return nil, refuse(http.StatusNotFound, errNoIdentities)
	}

	set, err := s.keys.JWKS()
	if err != nil {
		return nil, refuse(http.StatusServiceUnavailable, err)
	}

	return set, nil
}
