// -------------------------------------------------------------------------------
// Google API Client Tests
//
// Author: Alex Freidah
//
// The base both providers are built on: a usable key builds it against the
// real Cloud Logging endpoint, an unusable one stops startup, and a key
// resolved again replaces the client only when it parses. An external test
// package, so it can use the fixtures in gcptest.
// -------------------------------------------------------------------------------

package gcp_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/afreidah/vagabond/internal/plugin"
	"github.com/afreidah/vagabond/internal/plugin/plugintest"
	"github.com/afreidah/vagabond/internal/providers/gcp"
	"github.com/afreidah/vagabond/internal/providers/gcp/gcptest"
)

// -------------------------------------------------------------------------
// CONSTRUCTION
// -------------------------------------------------------------------------

// A usable key and config build the base against the real Cloud Logging
// endpoint, holding a client.
func TestNewAPI_BuildsWithAKey(t *testing.T) {
	t.Parallel()

	api, diags := gcp.NewAPI(t.Context(), "gcp-cloud-run", "cloud-run", plugintest.Body(t, gcptest.Config), []byte(gcptest.Key))
	if diags.HasErrors() {
		t.Fatalf("NewAPI() failed: %s", diags.Error())
	}

	if api.Name() != "gcp-cloud-run" || api.LogsURL != "https://logging.googleapis.com" ||
		api.Config.Project != "test-project" || api.Client() == nil {
		t.Errorf("NewAPI() = %+v, want the name, the config, the real endpoint and a client", api)
	}
}

// A key that cannot be parsed, or none, is reported against the provider,
// since the alternative is a rejection on the first call.
func TestNewAPI_RejectsAnUnusableKey(t *testing.T) {
	t.Parallel()

	for _, key := range [][]byte{[]byte(`not json`), nil} {
		_, diags := gcp.NewAPI(t.Context(), "gcp-cloud-run", "cloud-run", plugintest.Body(t, gcptest.Config), key)
		if !diags.HasErrors() || !strings.Contains(diags.Error(), "Unusable credential") {
			t.Errorf("NewAPI(%q) = %v, want an unusable credential", key, diags)
		}
	}
}

// -------------------------------------------------------------------------
// CREDENTIALS
// -------------------------------------------------------------------------

// A refreshed key replaces the client; one that cannot be parsed leaves the
// client in place.
func TestRecredential_ReplacesTheClient(t *testing.T) {
	t.Parallel()

	api, diags := gcp.NewAPI(t.Context(), "gcp-cloud-run", "cloud-run", plugintest.Body(t, gcptest.Config), []byte(gcptest.Key))
	if diags.HasErrors() {
		t.Fatalf("NewAPI() failed: %s", diags.Error())
	}

	before := api.Client()

	if err := api.Recredential(t.Context(), []byte(`not json`)); err == nil || api.Client() != before {
		t.Fatalf("Recredential(garbage) = %v, and the client changed: %v", err, api.Client() != before)
	}

	if err := api.Recredential(t.Context(), []byte(gcptest.Key)); err != nil || api.Client() == before {
		t.Errorf("Recredential() = %v, client replaced: %v; want it replaced", err, api.Client() != before)
	}
}

// signingKey is a service account key that signs for real, its tokens
// fetched from tokens.
func signingKey(t *testing.T, tokens string) []byte {
	t.Helper()

	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("GenerateKey() = %v", err)
	}

	block := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(private)})

	key, err := json.Marshal(map[string]string{
		"type": "service_account", "client_email": "dispatcher@test-project.iam.gserviceaccount.com",
		"private_key": string(block), "token_uri": tokens,
	})
	if err != nil {
		t.Fatalf("Marshal() = %v", err)
	}

	return key
}

// Google's token endpoint refusing the key, as it does for one revoked, is
// unauthorized, so the key is resolved again; the endpoint failing is an
// outage, rerouted like any other.
func TestCall_ARefusedKeyIsUnauthorized(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		status       int
		unauthorized bool
	}{
		{http.StatusBadRequest, true},
		{http.StatusServiceUnavailable, false},
	} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			t.Parallel()

			tokens := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, `{"error":"invalid_grant","error_description":"Invalid JWT Signature."}`)
			}))
			t.Cleanup(tokens.Close)

			api, diags := gcp.NewAPI(t.Context(), "gcp-cloud-run", "cloud-run", plugintest.Body(t, gcptest.Config), signingKey(t, tokens.URL))
			if diags.HasErrors() {
				t.Fatalf("NewAPI() failed: %s", diags.Error())
			}

			err := api.Call(t.Context(), http.MethodGet, tokens.URL+"/v2/jobs", nil, nil)
			if got := errors.Is(err, plugin.ErrUnauthorized); got != tc.unauthorized {
				t.Errorf("Call() = %v, unauthorized %t, want %t", err, got, tc.unauthorized)
			}

			if got := plugin.Reroutable(err); got == tc.unauthorized {
				t.Errorf("Call() = %v, reroutable %t, want %t", err, got, !tc.unauthorized)
			}
		})
	}
}
