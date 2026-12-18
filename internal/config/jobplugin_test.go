// -------------------------------------------------------------------------------
// Job Plugin Configuration Tests
//
// Author: Alex Freidah
//
// Covers job_plugin blocks: decoded in order with their defaults, merged from
// a directory's files, and refused when the server could not call the plugin
// or should not call it without TLS. Also which addresses count as loopback.
// -------------------------------------------------------------------------------

package config

import (
	"strings"
	"testing"
	"time"
)

// Plugins decode in the order declared, an unset timeout and policy are the
// defaults, and a set one is read.
func TestJobPlugins_Decode(t *testing.T) {
	file := load(t, `
job_plugin "ci-rules" {
  address = "127.0.0.1:9000"
}

job_plugin "images" {
  address         = "policy.internal:8443"
  timeout         = "2s"
  failure_policy  = "ignore"
  skip_namespaces = ["research"]

  tls {
    cert = "server.pem"
    key  = "server-key.pem"
    ca   = "ca.pem"
  }
}
`)

	if len(file.JobPlugins) != 2 || file.JobPlugins[0].Name != "ci-rules" || file.JobPlugins[1].Name != "images" {
		t.Fatalf("JobPlugins = %+v, want ci-rules then images", file.JobPlugins)
	}

	first, second := &file.JobPlugins[0], &file.JobPlugins[1]

	if first.CallTimeout() != DefaultPluginTimeout || first.IgnoresFailure() {
		t.Errorf("ci-rules: timeout %s, ignores failure %t; want the defaults", first.CallTimeout(), first.IgnoresFailure())
	}

	if second.CallTimeout() != 2*time.Second || !second.IgnoresFailure() || second.SkipNamespaces[0] != "research" {
		t.Errorf("images = %+v, want 2s, ignore, research skipped", second)
	}
}

// Plugins in a directory's files are all kept, in file name order.
func TestJobPlugins_MergedFromDirectory(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.hcl", `job_plugin "first" { address = "127.0.0.1:9000" }`)
	write(t, dir, "b.hcl", `job_plugin "second" { address = "127.0.0.1:9001" }`)

	file, diags := LoadPath(dir)
	if diags.HasErrors() {
		t.Fatalf("LoadPath() = %s", diags.Error())
	}

	if len(file.JobPlugins) != 2 || file.JobPlugins[1].Name != "second" {
		t.Errorf("JobPlugins = %+v, want first then second", file.JobPlugins)
	}
}

// A plugin the server could not call, or one beyond this machine without TLS,
// is refused with what to write instead.
func TestJobPlugins_Refused(t *testing.T) {
	cases := map[string]struct{ src, want string }{
		"duplicate": {
			`job_plugin "a" { address = "127.0.0.1:9000" }
job_plugin "a" { address = "127.0.0.1:9001" }`,
			"Duplicate job plugin",
		},
		"no port": {`job_plugin "a" { address = "policy.internal" }`, "Invalid job plugin address"},
		"no host": {`job_plugin "a" { address = ":9000" }`, "Invalid job plugin address"},
		"remote":  {`job_plugin "a" { address = "policy.internal:8443" }`, "Job plugin without TLS"},
		"policy": {`job_plugin "a" {
  address        = "127.0.0.1:9000"
  failure_policy = "retry"
}`, "Unknown failure_policy"},
		"timeout": {`job_plugin "a" {
  address = "127.0.0.1:9000"
  timeout = "0s"
}`, `Job plugin "a" sets timeout`},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := loadErr(t, tc.src); !strings.Contains(got, tc.want) {
				t.Errorf("Load() = %s, want %q", got, tc.want)
			}
		})
	}
}

// Only addresses that reach this machine alone count as loopback.
func TestLoopback(t *testing.T) {
	tests := map[string]bool{
		"127.0.0.1:4748": true,
		"[::1]:4748":     true,
		"localhost:4748": true,
		"0.0.0.0:4748":   false,
		":4748":          false,
		"10.0.0.5:4748":  false,
		"not an address": false,
	}

	for addr, want := range tests {
		if got := Loopback(addr); got != want {
			t.Errorf("Loopback(%q) = %v, want %v", addr, got, want)
		}
	}
}
