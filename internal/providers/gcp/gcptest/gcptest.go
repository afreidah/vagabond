// -------------------------------------------------------------------------------
// Google Provider Test Kit
//
// Author: Alex Freidah
//
// What the Cloud Run and Cloud Build tests share: a fake Google and the shared
// base pointed at it, a key and config block New accepts, and a real project's
// settings for the live tests.
// -------------------------------------------------------------------------------

package gcptest

import (
	"context"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/hashicorp/hcl/v2"

	"github.com/afreidah/vagabond/internal/plugin"
	"github.com/afreidah/vagabond/internal/plugin/plugintest"
	"github.com/afreidah/vagabond/internal/providers/gcp"
	"github.com/afreidah/vagabond/internal/providers/providertest"
	"github.com/afreidah/vagabond/internal/testkit"
)

// -------------------------------------------------------------------------
// FIXTURES
// -------------------------------------------------------------------------

// Key is shaped like a service account key file. The private key is only read
// when a token is fetched, which no unit test does.
//
//nolint:gosec // shaped like a key, holds no secret
const Key = `{
  "type": "service_account",
  "client_email": "dispatcher@test-project.iam.gserviceaccount.com",
  "private_key": "unused"
}`

// Config is a complete config block for the test project.
const Config = `
project                 = "test-project"
region                  = "us-central1"
runtime_service_account = "runtime@test-project.iam.gserviceaccount.com"
`

// -------------------------------------------------------------------------
// FAKE GOOGLE
// -------------------------------------------------------------------------

// NewGoogle starts a fake standing in for Cloud Run, Cloud Build and Cloud
// Logging, and the shared base of a provider named name with every request
// sent to it unsigned and no wait for late entries.
func NewGoogle(t *testing.T, name string) (*providertest.Fake, *gcp.API) {
	t.Helper()

	g := providertest.New(t)

	api, diags := gcp.NewAPI(t.Context(), name, "test", testkit.Body(t, Config), []byte(Key))
	if diags.HasErrors() {
		t.Fatalf("NewAPI() = %s", diags.Error())
	}

	// Unsigned, since the fake needs no auth
	api.Credentialed, diags = plugin.NewCredentialed(t.Context(), name, nil,
		func(context.Context, []byte) (*http.Client, error) { return g.Client(), nil })
	if diags.HasErrors() {
		t.Fatalf("NewCredentialed() = %s", diags.Error())
	}

	api.LogsURL, api.Settle = g.URL, 0

	return g, api
}

// -------------------------------------------------------------------------
// LIVE
// -------------------------------------------------------------------------

// Live waits generously on a container that does almost nothing, because a
// cold start and image pull have taken two minutes for a four second task.
var Live = plugintest.Live{Poll: 10 * time.Second, Deadline: 6 * time.Minute}

// LiveConfig reads a real project's config block and key from the
// environment, or skips.
func LiveConfig(t *testing.T) (hcl.Body, []byte) {
	t.Helper()

	path := os.Getenv("VAGABOND_GCP_CREDENTIALS")
	if path == "" {
		t.Skip("VAGABOND_GCP_CREDENTIALS is unset")
	}

	credentials, err := os.ReadFile(path) //nolint:gosec // the operator named this file
	if err != nil {
		t.Fatalf("reading the credential: %v", err)
	}

	project := os.Getenv("VAGABOND_GCP_PROJECT")
	runtimeSA := os.Getenv("VAGABOND_GCP_RUNTIME_SA")

	if project == "" || runtimeSA == "" {
		t.Fatal("VAGABOND_GCP_PROJECT and VAGABOND_GCP_RUNTIME_SA are required")
	}

	region := os.Getenv("VAGABOND_GCP_REGION")
	if region == "" {
		region = "us-central1"
	}

	return testkit.Body(t, `
project                 = "`+project+`"
region                  = "`+region+`"
runtime_service_account = "`+runtimeSA+`"
`), credentials
}
