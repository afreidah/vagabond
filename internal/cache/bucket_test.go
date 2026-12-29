// -------------------------------------------------------------------------------
// Cache Bucket Tests
//
// Author: Alex Freidah
//
// Covers what needs no bucket: how keys are escaped into object names and read
// back, how long a submission's URLs stay valid, and an endpoint that is not a
// URL.
// -------------------------------------------------------------------------------

package cache

import (
	"strings"
	"testing"
	"time"

	"github.com/afreidah/vagabond/internal/config"
	"github.com/afreidah/vagabond/internal/telemetry"
)

// Letters, digits, '-' and '_' stay as they are, every other byte is escaped,
// and an escaped prefix stays a prefix of each escaped key it starts.
func TestEscape(t *testing.T) {
	tests := map[string]string{
		"go-mod_1":        "go-mod_1",
		"go/../x":         "go%2F%2E%2E%2Fx",
		"a b%":            "a%20b%25",
		"${meta.deps}":    "%24%7Bmeta%2Edeps%7D",
		"\u00e9":          "%C3%A9",
		"":                "",
		"ns/with/slashes": "ns%2Fwith%2Fslashes",
	}

	for in, want := range tests {
		if got := escape(in); got != want {
			t.Errorf("escape(%q) = %q, want %q", in, got, want)
		}
	}

	if key, prefix := escape("go.sum-abc"), escape("go."); !strings.HasPrefix(key, prefix) {
		t.Errorf("escape(%q) = %q, not a prefix of %q", "go.", prefix, key)
	}
}

// keyOf reads back the key object named, for any bytes, and refuses a name
// Vagabond could not have made.
func TestKeyOf(t *testing.T) {
	for _, key := range []string{"go-1", "go/${meta.deps} x", "a%2Fb", "\u00e9\x00"} {
		got, err := keyOf("ci", object("ci", key))
		if err != nil || got != key {
			t.Errorf("keyOf(object(%q)) = %q, %v; want the key back", key, got, err)
		}
	}

	if _, err := keyOf("ci", "ci/%zz"); err == nil {
		t.Error("keyOf(ci/%zz) succeeded, want an error")
	}
}

// URLs stay valid for the timeout and the margin, up to SigV4's seven days,
// which a task with no timeout gets.
func TestExpiryFor(t *testing.T) {
	tests := map[time.Duration]time.Duration{
		0:                   maxExpiry,
		-time.Second:        maxExpiry,
		10 * time.Minute:    10*time.Minute + saveMargin,
		7 * 24 * time.Hour:  maxExpiry,
		30 * 24 * time.Hour: maxExpiry,
	}

	for timeout, want := range tests {
		if got := expiryFor(timeout); got != want {
			t.Errorf("expiryFor(%s) = %s, want %s", timeout, got, want)
		}
	}
}

// An endpoint that is not an http or https URL is refused before any call.
func TestNew_RefusesEndpoint(t *testing.T) {
	cfg := &config.CacheBlock{Endpoint: "s3.example.com", Bucket: "caches", AccessKeyID: "id"}

	if _, err := New(cfg, "secret", telemetry.Discard()); err == nil || !strings.Contains(err.Error(), "s3.example.com") {
		t.Errorf("New() = %v, want the endpoint refused", err)
	}
}
