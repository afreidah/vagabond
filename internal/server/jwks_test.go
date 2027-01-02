// -------------------------------------------------------------------------------
// Signing Keys and Discovery Route Tests
//
// Author: Alex Freidah
//
// The public keys and discovery are served with no token and no certificate,
// as whoever trusts the tokens asks for them. Every server has keys, read
// before it serves; discovery answers only on a server with an issuer.
// -------------------------------------------------------------------------------

package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"

	"github.com/afreidah/vagabond/internal/testkit"
)

// -------------------------------------------------------------------------
// FIXTURES
// -------------------------------------------------------------------------

// issuer is the issuer a test's server names.
const issuer = "https://vagabond.example.com"

// keyed is the URL of a server built with opts that has read its keys, its
// routes wrapped in wrap.
func keyed(t *testing.T, wrap func(*Server, http.Handler) http.Handler, opts ...Option) string {
	t.Helper()

	reg, led := fixtures(t)
	s := New(reg, led, memoryStores(), nil, opts...)

	if err := s.keys.Refresh(t.Context()); err != nil {
		t.Fatalf("Refresh() = %v", err)
	}

	srv := httptest.NewServer(wrap(s, s.Handler()))
	t.Cleanup(srv.Close)

	return srv.URL
}

// unwrapped serves a handler as it is.
func unwrapped(_ *Server, h http.Handler) http.Handler { return h }

// fetch requests path with no token, decoding a 200's body into out, and
// returns the status.
func fetch(t *testing.T, url, path string, out any) int {
	t.Helper()

	resp, err := get(t, url+path)
	if err != nil {
		t.Fatalf("GET %s = %v", path, err)
	}

	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusOK {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatalf("decoding %s: %v", path, err)
		}
	}

	return resp.StatusCode
}

// -------------------------------------------------------------------------
// THE ROUTES
// -------------------------------------------------------------------------

// A server serves its public keys without a token, even when every other
// route needs one, and answers that it cannot yet before its first read.
func TestJWKS_ServesTheKeys(t *testing.T) {
	url := keyed(t, unwrapped, WithTokens(Token{Name: "ci", Secret: "0123456789abcdef", Management: true}))

	var set jose.JSONWebKeySet
	if status := fetch(t, url, jwksPath, &set); status != http.StatusOK || len(set.Keys) != 1 || set.Keys[0].KeyID == "" || !set.Keys[0].IsPublic() {
		t.Errorf("GET %s = %d %+v, want one public key with an ID", jwksPath, status, set)
	}

	if status := fetch(t, newHarness(t).url, jwksPath, &set); status != http.StatusServiceUnavailable {
		t.Errorf("before the first read: %d, want 503", status)
	}
}

// A server with an issuer answers discovery without a token, pointing at its
// keys under the issuer; one without is a 404.
func TestDiscovery(t *testing.T) {
	url := keyed(t, unwrapped, WithIssuer(issuer), WithTokens(Token{Name: "ci", Secret: "0123456789abcdef", Management: true}))

	var doc discoveryDocument
	if status := fetch(t, url, discoveryPath, &doc); status != http.StatusOK || doc.Issuer != issuer || doc.JWKSURI != issuer+jwksPath {
		t.Errorf("GET %s = %d %+v, want the issuer and its keys", discoveryPath, status, doc)
	}

	if len(doc.Algorithms) != 1 || doc.Algorithms[0] != "RS256" || len(doc.SubjectTypes) != 1 || len(doc.ResponseTypes) != 1 {
		t.Errorf("discovery = %+v, want RS256, one subject type and one response type", doc)
	}

	if status := fetch(t, newHarness(t).url, discoveryPath, &doc); status != http.StatusNotFound {
		t.Errorf("without an issuer: %d, want 404", status)
	}
}

// With client certificates required, the keys and discovery are served without
// one, as health is, and every other route still refuses.
func TestRequireCertificate_LeavesTheKeysOpen(t *testing.T) {
	url := keyed(t, (*Server).requireCertificate, WithIssuer(issuer))

	var out any
	for _, path := range []string{jwksPath, discoveryPath} {
		if status := fetch(t, url, path, &out); status != http.StatusOK {
			t.Errorf("%s without a certificate: %d, want 200", path, status)
		}
	}

	if status := fetch(t, url, "/v1/providers", &out); status != http.StatusUnauthorized {
		t.Errorf("providers without a certificate: %d, want 401", status)
	}
}

// -------------------------------------------------------------------------
// LIFECYCLE
// -------------------------------------------------------------------------

// The server reads its keys before it serves, so the first request for them
// is answered.
func TestServe_ReadsTheKeysFirst(t *testing.T) {
	listener := testkit.Loopback(t)

	reg, led := fixtures(t)
	srv := New(reg, led, memoryStores(), nil)

	done := make(chan error, 1)

	go func() { done <- srv.Serve(t.Context(), listener, nil) }()

	url := "http://" + listener.Addr().String()
	testkit.Eventually(t, 5*time.Second, "the server to serve", func() bool {
		resp, err := get(t, url+healthPath)
		if err == nil {
			_ = resp.Body.Close()
		}

		return err == nil
	})

	var set jose.JSONWebKeySet
	if status := fetch(t, url, jwksPath, &set); status != http.StatusOK {
		t.Errorf("the first request for the keys: %d, want 200", status)
	}
}
