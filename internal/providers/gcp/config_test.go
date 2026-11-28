// -------------------------------------------------------------------------------
// Google Provider Configuration Tests
//
// Author: Alex Freidah
//
// Configuration is the one part of a provider an operator writes by hand, so
// what matters here is that a mistake is reported as the mistake it was rather
// than surfacing later as a request Google could not parse.
// -------------------------------------------------------------------------------

package gcp

import (
	"strings"
	"testing"
	"time"

	"github.com/afreidah/vagabond/internal/plugin/plugintest"
)

// -------------------------------------------------------------------------
// DECODING
// -------------------------------------------------------------------------

// A complete block decodes into its fields.
func TestDecodeConfig(t *testing.T) {
	t.Parallel()

	cfg, diags := decodeConfig("gcp", "cloud-run", plugintest.Body(t, `
project                 = "munchbox-66afc"
region                  = "us-central1"
runtime_service_account = "vagabond-runtime@munchbox-66afc.iam.gserviceaccount.com"
`))
	if diags.HasErrors() {
		t.Fatalf("decode failed: %s", diags.Error())
	}

	if cfg.Project != "munchbox-66afc" || cfg.Region != "us-central1" {
		t.Errorf("decoded %+v", cfg)
	}
}

// A provider that declared no config block gets one diagnostic naming the
// block, not three about absent attributes: the fix is different.
func TestDecodeConfigWithNoBlock(t *testing.T) {
	t.Parallel()

	_, diags := decodeConfig("gcp", "cloud-run", nil)
	if !diags.HasErrors() {
		t.Fatal("a missing config block was accepted")
	}

	if len(diags) != 1 || !strings.Contains(diags[0].Summary, "Missing provider configuration") {
		t.Errorf("diagnostics = %s", diags.Error())
	}
}

// gohcl refuses an absent attribute; what it accepts is a present and empty
// one, which would build a URL with a hole in it.
func TestDecodeConfigRejectsEmptySettings(t *testing.T) {
	t.Parallel()

	_, diags := decodeConfig("gcp", "cloud-run", plugintest.Body(t, `
project                 = ""
region                  = "us-central1"
runtime_service_account = "  "
`))
	if !diags.HasErrors() {
		t.Fatal("empty settings were accepted")
	}

	var reported string
	for _, d := range diags {
		reported += d.Detail
	}

	if !strings.Contains(reported, "project") ||
		!strings.Contains(reported, "runtime_service_account") {
		t.Errorf("both empty fields were not reported: %s", reported)
	}
}

// A typo should name the line the operator wrote it on.
func TestDecodeConfigReportsUnknownAttributes(t *testing.T) {
	t.Parallel()

	_, diags := decodeConfig("gcp", "cloud-run", plugintest.Body(t, `
project                 = "p"
region                  = "r"
runtime_service_account = "sa"
regoin                  = "typo"
`))
	if !diags.HasErrors() {
		t.Fatal("an unknown attribute was accepted")
	}

	if got := diags[0].Subject; got == nil || got.Start.Line != 5 {
		t.Errorf("diagnostic did not point at line 5: %v", got)
	}
}

// -------------------------------------------------------------------------
// RUN LIMIT
// -------------------------------------------------------------------------

// A timeout is sent in whole seconds rounded up, so the platform never ends a
// run before it; none is the longest run allowed.
func TestTimeout(t *testing.T) {
	t.Parallel()

	for d, want := range map[time.Duration]string{
		0:                      "86400s",
		500 * time.Millisecond: "1s",
		90 * time.Second:       "90s",
		90*time.Second + 500e6: "91s",
		15*time.Minute + 1:     "901s",
	} {
		if got := Timeout(d); got != want {
			t.Errorf("Timeout(%s) = %q, want %q", d, got, want)
		}
	}
}
