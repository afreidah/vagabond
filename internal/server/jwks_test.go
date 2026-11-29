// -------------------------------------------------------------------------------
// Signing Keys Route Tests
//
// Author: Alex Freidah
//
// The public keys are served with no token and no certificate, as Vault asks
// for them, and only by a server that signs identities, once it has read its
// keys, which it does before serving.
// -------------------------------------------------------------------------------

package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"

	"github.com/afreidah/vagabond/internal/identity"
	"github.com/afreidah/vagabond/internal/state/memory"
	"github.com/afreidah/vagabond/internal/testkit"
)

// -------------------------------------------------------------------------
// FIXTURES
// -------------------------------------------------------------------------

// keyring is a keyring over an empty memory store, refreshed when read is set.
func keyring(t *testing.T, read bool) *identity.Keyring {
	t.Helper()

	k := identity.New(memory.NewSigningKeys(), time.Now)

	if read {
		if err := k.Refresh(t.Context()); err != nil {
			t.Fatalf("Refresh() = %v", err)
		}
	}

	return k
}

// fetchKeys requests the signing keys with no token, returning the status and
// the decoded set.
func fetchKeys(t *testing.T, url string) (int, jose.JSONWebKeySet) {
	t.Helper()

	resp, err := get(t, url+jwksPath)
	if err != nil {
		t.Fatalf("GET %s = %v", jwksPath, err)
	}

	defer func() { _ = resp.Body.Close() }()

	var set jose.JSONWebKeySet
	if resp.StatusCode == http.StatusOK {
		if err := json.NewDecoder(resp.Body).Decode(&set); err != nil {
			t.Fatalf("decoding the key set: %v", err)
		}
	}

	return resp.StatusCode, set
}

// -------------------------------------------------------------------------
// THE ROUTE
// -------------------------------------------------------------------------

// A server with a keyring serves its public keys without a token, even when
// every other route needs one.
func TestJWKS_ServesTheKeys(t *testing.T) {
	h := loggedHarness(t, nil, WithKeyring(keyring(t, true)),
		WithTokens(Token{Name: "ci", Secret: "0123456789abcdef", Management: true}))

	status, set := fetchKeys(t, h.url)
	if status != http.StatusOK || len(set.Keys) != 1 || set.Keys[0].KeyID == "" || !set.Keys[0].IsPublic() {
		t.Errorf("GET %s = %d %+v, want one public key with an ID", jwksPath, status, set)
	}
}

// A server without Vault has no keys to serve, and one with a keyring not yet
// read answers that it cannot yet.
func TestJWKS_NoKeys(t *testing.T) {
	if status, _ := fetchKeys(t, newHarness(t).url); status != http.StatusNotFound {
		t.Errorf("without a keyring: %d, want 404", status)
	}

	if status, _ := fetchKeys(t, loggedHarness(t, nil, WithKeyring(keyring(t, false))).url); status != http.StatusServiceUnavailable {
		t.Errorf("before the first read: %d, want 503", status)
	}
}

// With client certificates required, the keys are served without one, as
// health is, and every other route still refuses.
func TestRequireCertificate_LeavesTheKeysOpen(t *testing.T) {
	reg, led := fixtures(t)
	s := New(reg, led, memory.NewExecutions(), memory.NewJobs(), memory.NewProviders(), nil, WithKeyring(keyring(t, true)))

	srv := httptest.NewServer(requireCertificate(s.routes()))
	t.Cleanup(srv.Close)

	if status, _ := fetchKeys(t, srv.URL); status != http.StatusOK {
		t.Errorf("keys without a certificate: %d, want 200", status)
	}

	resp, err := get(t, srv.URL+"/v1/providers")
	if err != nil {
		t.Fatalf("GET /v1/providers = %v", err)
	}

	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("providers without a certificate: %d, want 401", resp.StatusCode)
	}
}

// -------------------------------------------------------------------------
// LIFECYCLE
// -------------------------------------------------------------------------

// The server reads its keys before it serves, so the first request for them
// is answered.
func TestServeListener_ReadsTheKeysFirst(t *testing.T) {
	listener := testkit.Loopback(t)
	keys := keyring(t, false)

	reg, led := fixtures(t)
	srv := New(reg, led, memory.NewExecutions(), memory.NewJobs(), memory.NewProviders(), nil, WithKeyring(keys))

	done := make(chan error, 1)

	go func() { done <- srv.ServeListener(t.Context(), listener, nil) }()

	url := "http://" + listener.Addr().String()
	testkit.Eventually(t, 5*time.Second, "the server to serve", func() bool {
		resp, err := get(t, url+healthPath)
		if err == nil {
			_ = resp.Body.Close()
		}

		return err == nil
	})

	if status, _ := fetchKeys(t, url); status != http.StatusOK {
		t.Errorf("the first request for the keys: %d, want 200", status)
	}
}
