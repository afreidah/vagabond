// -------------------------------------------------------------------------------
// Configuration Tests
//
// Author: Alex Freidah
//
// The decoding tests are ordinary. What the rest are about is the two readings
// of an absent value that would be wrong: a provider block nobody enabled must
// not be silently off, and a tag nobody wrote must not become an empty string a
// constraint can match.
// -------------------------------------------------------------------------------

package config

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/hashicorp/hcl/v2"

	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/quota"
)

// -------------------------------------------------------------------------
// HELPERS
// -------------------------------------------------------------------------

// load is the common shape: decode a snippet and fail on any diagnostic.
func load(t *testing.T, src string) *File {
	t.Helper()

	file, diags := Load("test.hcl", []byte(src))
	if diags.HasErrors() {
		t.Fatalf("loading failed: %s", diags.Error())
	}

	return file
}

// loadErr is the mirror: decode a snippet expected to fail, and hand back what
// the diagnostics said so a test can assert on it.
func loadErr(t *testing.T, src string) string {
	t.Helper()

	_, diags := Load("test.hcl", []byte(src))
	if !diags.HasErrors() {
		t.Fatal("expected loading to fail")
	}

	return diags.Error()
}

// write puts one file in a directory.
func write(t *testing.T, dir, name, body string) {
	t.Helper()

	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatalf("writing %s: %s", name, err)
	}
}

// -------------------------------------------------------------------------
// DECODING
// -------------------------------------------------------------------------

// Providers decode with their name, type, enabled flag, and the store's DSN.
func TestLoadDecodesProviders(t *testing.T) {
	t.Parallel()

	file := load(t, `
provider "ibm-primary" {
  type    = "fake-container"
  enabled = false

  meta {
    region = "us-south"
    tier   = "lite"
  }
}

provider "lambda" {
  type = "fake-function"
}

store {
  dsn = "postgres://vagabond@localhost/vagabond"
}
`)

	if len(file.Providers) != 2 {
		t.Fatalf("got %d providers, want 2", len(file.Providers))
	}

	ibm := file.Providers[0]

	if ibm.Name != "ibm-primary" {
		t.Errorf("name = %q, want ibm-primary", ibm.Name)
	}

	if ibm.Type != "fake-container" {
		t.Errorf("type = %q, want fake-container", ibm.Type)
	}

	if diff := cmp.Diff(new(false), ibm.Enabled); diff != "" {
		t.Errorf("enabled mismatch (-want +got):\n%s", diff)
	}

	if file.Store == nil || file.Store.DSN != "postgres://vagabond@localhost/vagabond" {
		t.Errorf("Store = %+v, want the declared DSN", file.Store)
	}
}

// No store block is a ledger kept in memory, not an error.
func TestLoadWithoutStore(t *testing.T) {
	t.Parallel()

	if file := load(t, `provider "ibm" { type = "fake-container" }`); file.Store != nil {
		t.Errorf("Store = %+v, want nil", file.Store)
	}
}

// A misspelled attribute is refused rather than leaving a provider configured
// differently than its file says.
func TestLoadRejectsUnknownAttributes(t *testing.T) {
	t.Parallel()

	got := loadErr(t, `
provider "ibm" {
  type   = "fake-container"
  enabeld = true
}
`)

	if !strings.Contains(got, "enabeld") {
		t.Errorf("diagnostics do not name the unknown attribute: %s", got)
	}
}

// -------------------------------------------------------------------------
// VALIDATION
// -------------------------------------------------------------------------

// Configuration that decodes but means nothing is refused with a named reason.
func TestValidateRejects(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		src  string
		want string
	}{
		"duplicate name": {
			src: `
provider "ibm" { type = "fake-container" }
provider "ibm" { type = "fake-function" }
`,
			want: "Duplicate provider",
		},
		"missing type": {
			src:  `provider "ibm" { type = "" }`,
			want: "Missing provider type",
		},
		"empty store dsn": {
			src:  `store { dsn = "" }`,
			want: "Empty store DSN",
		},
		"two stores in one file": {
			src: `
store { dsn = "postgres://one" }
store { dsn = "postgres://two" }
`,
			want: "Duplicate store",
		},
		"negative tier": {
			src: `
provider "ibm" {
  type = "fake-container"
  tier = -1
}
`,
			want: "Invalid provider tier",
		},
		"vault provider without a vault block": {
			src: `
provider "fn" {
  type  = "fake-function"
  vault = true
}
`,
			want: "Provider takes Vault secrets with no vault block",
		},
		"vault address not a URL": {
			src:  vaultServer(`address = "vault:8200"`),
			want: "Invalid Vault address",
		},
		"vault ca over http": {
			src: vaultServer(`address = "http://vault:8200"
    ca      = "/ca.pem"`),
			want: "Vault CA without TLS",
		},
		"vault auth_path empty": {
			src: vaultServer(`address   = "https://vault:8200"
    auth_path = "/"`),
			want: "Empty Vault auth_path",
		},
		"default identity ttl past the longest": {
			src: vaultServer(`address = "https://vault:8200"
    default_identity {
      ttl = "13h"
    }`),
			want: "Invalid default_identity ttl",
		},
		"oidc_issuer with a path": {
			src:  `server { oidc_issuer = "https://vagabond.example.com/api" }`,
			want: "Invalid oidc_issuer",
		},
		"oidc_issuer not a URL": {
			src:  `server { oidc_issuer = "vagabond.example.com" }`,
			want: "Invalid oidc_issuer",
		},
		"unknown tier mode": {
			src:  `scheduling { tiers = "bogus" }`,
			want: "Unknown tier mode",
		},
		"agent_tls without a ca": {
			src: `
server {
  agent_tls {
    cert = "server.pem"
    key  = "server-key.pem"
  }
}
`,
			want: "Missing agent CA",
		},
		"join without peer_bind": {
			src:  `server { join = ["10.0.0.2:4752"] }`,
			want: "Missing peer_bind",
		},
		"join entry without a port": {
			src: `server {
  peer_bind = "127.0.0.1:4752"
  join      = ["10.0.0.2"]
}`,
			want: `Invalid join address`,
		},
		"peer_tls without a ca": {
			src: `
server {
  peer_bind = "0.0.0.0:4752"
  peer_tls {
    cert = "server.pem"
    key  = "server-key.pem"
  }
}
`,
			want: "Missing peer CA",
		},
		"proxy tls with a ca": {
			src: `
server {
  proxy {
    tls {
      cert = "proxy.pem"
      key  = "proxy-key.pem"
      ca   = "ca.pem"
    }
  }
}
`,
			want: "Unused proxy CA",
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := loadErr(t, tc.src); !strings.Contains(got, tc.want) {
				t.Errorf("diagnostics = %s, want them to mention %q", got, tc.want)
			}
		})
	}
}

// -------------------------------------------------------------------------
// QUERIES
// -------------------------------------------------------------------------

// A provider is enabled unless its block says otherwise.
func TestIsEnabledDefaultsToTrue(t *testing.T) {
	t.Parallel()

	file := load(t, `
provider "on-by-default" { type = "fake-container" }

provider "off" {
  type    = "fake-container"
  enabled = false
}

provider "on" {
  type    = "fake-container"
  enabled = true
}
`)

	want := map[string]bool{"on-by-default": true, "off": false, "on": true}

	for i := range file.Providers {
		p := &file.Providers[i]

		if got := p.IsEnabled(); got != want[p.Name] {
			t.Errorf("%s: IsEnabled() = %t, want %t", p.Name, got, want[p.Name])
		}
	}
}

// An untiered provider sits in tier 0 with the most preferred, so adding tiers
// to one provider does not demote the rest.
func TestTierOfDefaultsToZero(t *testing.T) {
	t.Parallel()

	file := load(t, `
provider "untiered" { type = "fake-container" }

provider "fallback" {
  type = "fake-container"
  tier = 2
}
`)

	want := map[string]int{"untiered": 0, "fallback": 2}

	for i := range file.Providers {
		p := &file.Providers[i]

		if got := p.TierOf(); got != want[p.Name] {
			t.Errorf("%s: TierOf() = %d, want %d", p.Name, got, want[p.Name])
		}
	}
}

// A deployment without a scheduling block, or one naming no mode, orders
// providers strictly.
func TestSchedulingTierMode(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		src  string
		want job.TierMode
	}{
		"no block": {src: ``, want: job.TiersStrict},
		"empty":    {src: `scheduling {}`, want: job.TiersStrict},
		"weighted": {src: `scheduling { tiers = "weighted" }`, want: job.TiersWeighted},
		"explicit": {src: `scheduling { tiers = "strict" }`, want: job.TiersStrict},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := load(t, tc.src).Scheduling.TierMode(); got != tc.want {
				t.Errorf("TierMode() = %q, want %q", got, tc.want)
			}
		})
	}
}

// With no server block, or one naming no bind, the server listens on
// localhost only.
func TestServerAddress(t *testing.T) {
	t.Parallel()

	if got := load(t, `provider "p" { type = "fake-container" }`).Server.Address(); got != DefaultBind {
		t.Errorf("no block: Address() = %q, want %q", got, DefaultBind)
	}

	if got := load(t, `server {}`).Server.Address(); got != DefaultBind {
		t.Errorf("empty block: Address() = %q, want %q", got, DefaultBind)
	}

	if got := load(t, `server { bind = "0.0.0.0:9000" }`).Server.Address(); got != "0.0.0.0:9000" {
		t.Errorf("Address() = %q, want 0.0.0.0:9000", got)
	}

	if got := load(t, `server {}`).Server.AgentAddress(); got != DefaultAgentBind {
		t.Errorf("empty block: AgentAddress() = %q, want %q", got, DefaultAgentBind)
	}

	if got := load(t, `server { agent_bind = "0.0.0.0:9001" }`).Server.AgentAddress(); got != "0.0.0.0:9001" {
		t.Errorf("AgentAddress() = %q, want 0.0.0.0:9001", got)
	}
}

// vaultServer is a server block holding a vault block with body.
func vaultServer(body string) string {
	return "server {\n  vault {\n    " + body + "\n  }\n}\n"
}

// No server or vault block means no Vault, an unset auth_path is the default
// mount, and a set one loses its slashes; a vault provider is then accepted.
func TestServerVault(t *testing.T) {
	t.Parallel()

	if got := load(t, `provider "p" { type = "fake-container" }`).Server.VaultConfig(); got != nil {
		t.Errorf("no server block: VaultConfig() = %+v, want nil", got)
	}

	vault := load(t, vaultServer(`address = "https://vault:8200"`)+`
provider "fn" {
  type  = "fake-function"
  vault = true
}
`).Server.VaultConfig()
	if vault == nil || vault.AuthMount() != DefaultVaultAuthPath {
		t.Fatalf("VaultConfig() = %+v, want the default auth mount", vault)
	}

	mount := load(t, vaultServer(`address   = "https://vault:8200"
    auth_path = "/jwt-ci/"`)).Server.VaultConfig().AuthMount()
	if mount != "jwt-ci" {
		t.Errorf("AuthMount() = %q, want jwt-ci", mount)
	}
}

// The Vault login's identity is vault_default for vault.io and the default ttl
// with no default_identity, and takes what default_identity sets.
func TestServerVaultIdentity(t *testing.T) {
	t.Parallel()

	plain := load(t, vaultServer(`address = "https://vault:8200"`)).Server.VaultConfig().Identity()
	if ttl, ok := plain.Lifetime(); plain.Name != job.VaultIdentity || len(plain.Aud) != 1 || plain.Aud[0] != DefaultVaultAudience || ttl != job.DefaultIdentityTTL || !ok {
		t.Errorf("Identity() = %+v, want vault_default for %s living %s", plain, DefaultVaultAudience, job.DefaultIdentityTTL)
	}

	set := load(t, vaultServer(`address = "https://vault:8200"
    default_identity {
      aud = ["vault.example.com"]
      ttl = "5m"
    }`)).Server.VaultConfig().Identity()
	if ttl, _ := set.Lifetime(); len(set.Aud) != 1 || set.Aud[0] != "vault.example.com" || ttl != 5*time.Minute {
		t.Errorf("Identity() = %+v, want default_identity's audience and ttl", set)
	}
}

// No oidc_issuer names no issuer, and one ending in a slash names it without.
func TestServerIssuer(t *testing.T) {
	t.Parallel()

	if got := load(t, `provider "p" { type = "fake-container" }`).Server.Issuer(); got != "" {
		t.Errorf("no server block: Issuer() = %q, want none", got)
	}

	if got := load(t, `server { oidc_issuer = "https://vagabond.example.com/" }`).Server.Issuer(); got != "https://vagabond.example.com" {
		t.Errorf("Issuer() = %q, want it without the slash", got)
	}
}

// With no setting the output ceiling and retentions are the defaults, and set
// ones are read in MiB and as durations, each on its own.
func TestServerOutput(t *testing.T) {
	t.Parallel()

	unset := load(t, `server {}`).Server
	if unset.MaxLogBytes() != execution.DefaultMaxLogBytes || unset.Retention() != execution.DefaultRetention {
		t.Errorf("empty block: %d bytes for %+v, want the defaults", unset.MaxLogBytes(), unset.Retention())
	}

	var none *ServerBlock
	if none.MaxLogBytes() != execution.DefaultMaxLogBytes || none.Retention() != execution.DefaultRetention {
		t.Errorf("no block: %d bytes for %+v, want the defaults", none.MaxLogBytes(), none.Retention())
	}

	set := load(t, `server {
  max_log_mib         = 4
  log_retention       = "36h"
  execution_retention = "72h"
  event_retention     = "12h"
}`).Server
	if want := (execution.Retention{Logs: 36 * time.Hour, Executions: 72 * time.Hour, Events: 12 * time.Hour}); set.MaxLogBytes() != 4<<20 ||
		set.Retention() != want {
		t.Errorf("set: %d bytes for %+v, want 4 MiB for %+v", set.MaxLogBytes(), set.Retention(), want)
	}

	logsOnly := load(t, `server { log_retention = "36h" }`).Server.Retention()
	if logsOnly.Executions != execution.DefaultRetention.Executions || logsOnly.Events != execution.DefaultRetention.Events {
		t.Errorf("log_retention alone keeps records %s and events %s, want the defaults", logsOnly.Executions, logsOnly.Events)
	}
}

// With no setting the dispatch limit is the default, and zero, no limit, is
// kept as set.
func TestDispatchLimit(t *testing.T) {
	t.Parallel()

	var none *ServerBlock

	tests := []struct {
		block *ServerBlock
		want  int
	}{
		{none, DefaultMaxDispatches},
		{load(t, `server {}`).Server, DefaultMaxDispatches},
		{load(t, `server { max_dispatches = 0 }`).Server, 0},
		{load(t, `server { max_dispatches = 8 }`).Server, 8},
	}

	for _, tt := range tests {
		if got := tt.block.DispatchLimit(); got != tt.want {
			t.Errorf("DispatchLimit() = %d, want %d", got, tt.want)
		}
	}
}

// A negative dispatch limit, a ceiling that keeps nothing, and a retention
// that does not parse or keeps nothing, are refused by name.
func TestServerOutputRefusals(t *testing.T) {
	t.Parallel()

	tests := []struct {
		src  string
		want string
	}{
		{src: `server { max_dispatches = -1 }`, want: "Invalid max_dispatches"},
		{src: `server { max_log_mib = 0 }`, want: "Invalid max_log_mib"},
		{src: `server { log_retention = "a week" }`, want: "Invalid log_retention"},
		{src: `server { log_retention = "0s" }`, want: "Invalid log_retention"},
		{src: `server { execution_retention = "a month" }`, want: "Invalid execution_retention"},
		{src: `server { execution_retention = "0s" }`, want: "Invalid execution_retention"},
		{src: `server { event_retention = "0s" }`, want: "Invalid event_retention"},
	}

	for _, tc := range tests {
		if got := loadErr(t, tc.src); !strings.Contains(got, tc.want) {
			t.Errorf("%s: diagnostics = %s, want %q", tc.src, got, tc.want)
		}
	}
}

// The API's tls block takes a CA or not, and agent_tls and peer_tls decode to
// the same shape. peer_bind and join decode as written.
func TestServerTLS(t *testing.T) {
	t.Parallel()

	file := load(t, `
server {
  peer_bind = "0.0.0.0:4752"
  join      = ["vagabond-peers.service.consul:4752"]

  tls {
    cert = "api.pem"
    key  = "api-key.pem"
  }

  agent_tls {
    cert = "agents.pem"
    key  = "agents-key.pem"
    ca   = "agents-ca.pem"
  }

  peer_tls {
    cert = "peer.pem"
    key  = "peer-key.pem"
    ca   = "peers-ca.pem"
  }
}
`)

	want := &ServerBlock{
		PeerBind: new("0.0.0.0:4752"),
		Join:     []string{"vagabond-peers.service.consul:4752"},
		TLS:      &TLSBlock{Cert: "api.pem", Key: "api-key.pem"},
		AgentTLS: &TLSBlock{Cert: "agents.pem", Key: "agents-key.pem", CA: "agents-ca.pem"},
		PeerTLS:  &TLSBlock{Cert: "peer.pem", Key: "peer-key.pem", CA: "peers-ca.pem"},
	}

	if diff := cmp.Diff(want, file.Server); diff != "" {
		t.Errorf("server block mismatch (-want +got):\n%s", diff)
	}
}

// The proxy listens everywhere unless its block says otherwise, and decodes
// its domain and certificate.
func TestServerProxy(t *testing.T) {
	t.Parallel()

	if got := (&ProxyBlock{}).Address(); got != DefaultProxyBind {
		t.Errorf("default bind = %s, want %s", got, DefaultProxyBind)
	}

	file := load(t, `
server {
  proxy {
    bind   = "127.0.0.1:8080"
    domain = "svc.example.com"

    tls {
      cert = "proxy.pem"
      key  = "proxy-key.pem"
    }
  }
}
`)

	want := &ProxyBlock{
		Bind: new("127.0.0.1:8080"), Domain: "svc.example.com",
		TLS: &TLSBlock{Cert: "proxy.pem", Key: "proxy-key.pem"},
	}

	if diff := cmp.Diff(want, file.Server.Proxy); diff != "" {
		t.Errorf("proxy block mismatch (-want +got):\n%s", diff)
	}

	if got := file.Server.Proxy.Address(); got != "127.0.0.1:8080" {
		t.Errorf("bind = %s, want 127.0.0.1:8080", got)
	}
}

// A provider's meta block reads back as string tags, a number converted as a
// job's meta converts it, and an absent block as nil.
func TestTags(t *testing.T) {
	t.Parallel()

	file := load(t, `
provider "tagged" {
  type = "fake-container"

  meta {
    region = "us-south"
    cores  = 4
  }
}

provider "untagged" { type = "fake-container" }
`)

	tags, diags := file.Providers[0].Meta.Attributes(nil)
	if diags.HasErrors() {
		t.Fatalf("reading tags failed: %s", diags.Error())
	}

	want := map[string]string{"region": "us-south", "cores": "4"}
	if diff := cmp.Diff(want, tags); diff != "" {
		t.Errorf("tags mismatch (-want +got):\n%s", diff)
	}

	// Nil rather than empty, so an untagged provider contributes no attributes
	if untagged, _ := file.Providers[1].Meta.Attributes(nil); untagged != nil {
		t.Errorf("untagged provider produced %v, want nil", untagged)
	}
}

// A tag no string can stand for, and one that cannot be evaluated at all, are
// each reported once, naming why.
func TestTagsRejectsWhatIsNotAString(t *testing.T) {
	t.Parallel()

	for src, want := range map[string]string{
		`replicas = ["a"]`: `The value for "replicas" must be a string`,
		`x = foo`:          "Variables not allowed",
	} {
		file := load(t, "provider \"p\" {\n  type = \"fake-container\"\n  meta {\n    "+src+"\n  }\n}\n")

		if _, diags := file.Providers[0].Meta.Attributes(nil); len(diags) != 1 || !strings.Contains(diags.Error(), want) {
			t.Errorf("%s: diagnostics = %s, want one mentioning %q", src, diags.Error(), want)
		}
	}
}

// -------------------------------------------------------------------------
// FILES
// -------------------------------------------------------------------------

// A missing file is reported as a diagnostic.
func TestLoadFileMissing(t *testing.T) {
	t.Parallel()

	_, diags := LoadFile("does-not-exist.hcl")
	if !diags.HasErrors() {
		t.Fatal("expected a missing file to be reported")
	}

	if !strings.Contains(diags.Error(), "Cannot read configuration") {
		t.Errorf("unexpected diagnostics: %s", diags.Error())
	}
}

// -------------------------------------------------------------------------
// DIRECTORIES
// -------------------------------------------------------------------------

// A directory loads every .hcl file in it, so each provider can have a file
// and a review of its own.
func TestLoadPathMergesADirectory(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	write(t, dir, "ibm.hcl", `provider "ibm" { type = "fake-container" }`)
	write(t, dir, "lambda.hcl", `provider "lambda" { type = "fake-function" }`)
	write(t, dir, "notes.txt", `this is not configuration`)

	file, diags := LoadPath(dir)
	if diags.HasErrors() {
		t.Fatalf("loading %s failed: %s", dir, diags.Error())
	}

	// Sorted by filename, so the same directory reads the same way every run.
	want := []string{"ibm", "lambda"}

	got := make([]string, 0, len(file.Providers))
	for i := range file.Providers {
		got = append(got, file.Providers[i].Name)
	}

	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("providers mismatch (-want +got):\n%s", diff)
	}

	// Every file's source is kept, so a diagnostic in either can quote its line
	sources := slices.Sorted(maps.Keys(file.Files()))
	if diff := cmp.Diff([]string{filepath.Join(dir, "ibm.hcl"), filepath.Join(dir, "lambda.hcl")}, sources); diff != "" {
		t.Errorf("sources mismatch (-want +got):\n%s", diff)
	}
}

// The name is a routing identifier, so it has to identify one provider whether
// the collision is inside one file or across two.
func TestLoadPathRejectsDuplicatesAcrossFiles(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	write(t, dir, "a.hcl", `provider "ibm" { type = "fake-container" }`)
	write(t, dir, "b.hcl", `provider "ibm" { type = "fake-function" }`)

	_, diags := LoadPath(dir)
	if !diags.HasErrors() {
		t.Fatal("a provider declared in two files was accepted")
	}

	if !strings.Contains(diags.Error(), "Duplicate provider") {
		t.Errorf("unexpected diagnostics: %s", diags.Error())
	}
}

// Two stores would leave file order deciding where the ledger is written.
func TestLoadPathRejectsAStoreDeclaredTwice(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	write(t, dir, "a.hcl", `store { dsn = "postgres://one" }`)
	write(t, dir, "b.hcl", `store { dsn = "postgres://two" }`)

	_, diags := LoadPath(dir)
	if !diags.HasErrors() {
		t.Fatal("a store declared in two files was accepted")
	}

	if !strings.Contains(diags.Error(), "Duplicate store") {
		t.Errorf("unexpected diagnostics: %s", diags.Error())
	}
}

// Two server blocks would leave file order deciding where the server listens.
func TestLoadPathRejectsAServerDeclaredTwice(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	write(t, dir, "a.hcl", `server { bind = "127.0.0.1:1" }`)
	write(t, dir, "b.hcl", `server { bind = "127.0.0.1:2" }`)

	_, diags := LoadPath(dir)
	if !diags.HasErrors() || !strings.Contains(diags.Error(), "Duplicate server") {
		t.Errorf("diagnostics = %v, want a duplicate server", diags)
	}
}

// Two scheduling blocks would leave file order deciding how tiers are read.
func TestLoadPathRejectsSchedulingDeclaredTwice(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	write(t, dir, "a.hcl", `scheduling { tiers = "strict" }`)
	write(t, dir, "b.hcl", `scheduling { tiers = "weighted" }`)

	_, diags := LoadPath(dir)
	if !diags.HasErrors() || !strings.Contains(diags.Error(), "Duplicate scheduling") {
		t.Errorf("diagnostics = %v, want a duplicate scheduling block", diags)
	}
}

// A store beside the providers, in a file of its own, is the layout a
// directory exists for.
func TestLoadPathMergesAStore(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	write(t, dir, "ibm.hcl", `provider "ibm" { type = "fake-container" }`)
	write(t, dir, "store.hcl", `store { dsn = "postgres://ledger" }`)

	file, diags := LoadPath(dir)
	if diags.HasErrors() {
		t.Fatalf("LoadPath() = %s", diags.Error())
	}

	if file.Store == nil || file.Store.DSN != "postgres://ledger" {
		t.Errorf("Store = %+v, want the one store.hcl declares", file.Store)
	}
}

// A directory with nothing in it is a mistake worth naming, not an empty
// configuration: somebody pointed at the wrong place.
func TestLoadPathRejectsAnEmptyDirectory(t *testing.T) {
	t.Parallel()

	_, diags := LoadPath(t.TempDir())
	if !diags.HasErrors() {
		t.Fatal("an empty directory was accepted")
	}

	if !strings.Contains(diags.Error(), "Empty configuration directory") {
		t.Errorf("unexpected diagnostics: %s", diags.Error())
	}
}

// A path naming a file loads that file alone.
func TestLoadPathReadsAFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	write(t, dir, "one.hcl", `provider "ibm" { type = "fake-container" }`)

	file, diags := LoadPath(filepath.Join(dir, "one.hcl"))
	if diags.HasErrors() {
		t.Fatalf("loading failed: %s", diags.Error())
	}

	if len(file.Providers) != 1 {
		t.Errorf("got %d providers, want 1", len(file.Providers))
	}
}

// A path that does not exist is reported.
func TestLoadPathMissing(t *testing.T) {
	t.Parallel()

	_, diags := LoadPath(filepath.Join(t.TempDir(), "absent"))
	if !diags.HasErrors() {
		t.Fatal("a missing path was accepted")
	}
}

// -------------------------------------------------------------------------
// THE OPAQUE BLOCK
// -------------------------------------------------------------------------

// A provider's own settings reach its plugin undecoded, nested blocks included,
// since they are not Vagabond's to understand.
func TestProviderConfigIsOpaque(t *testing.T) {
	t.Parallel()

	file := load(t, `
provider "gcp-cloud-run" {
  type = "cloud-run"

  config {
    project                 = "munchbox-66afc"
    region                  = "us-central1"
    runtime_service_account = "vagabond-run@munchbox-66afc.iam.gserviceaccount.com"

    nested {
      anything = "goes"
    }
  }
}
`)

	body := file.Providers[0].ConfigBody()
	if body == nil {
		t.Fatal("the config block did not reach the provider")
	}

	// A plugin asks for exactly the attributes it knows
	content, _, diags := body.PartialContent(&hcl.BodySchema{
		Attributes: []hcl.AttributeSchema{{Name: "project"}},
	})
	if diags.HasErrors() {
		t.Fatalf("reading one attribute failed: %s", diags.Error())
	}

	value, valueDiags := content.Attributes["project"].Expr.Value(nil)
	if valueDiags.HasErrors() {
		t.Fatalf("evaluating project failed: %s", valueDiags.Error())
	}

	if got := value.AsString(); got != "munchbox-66afc" {
		t.Errorf("project = %q, want munchbox-66afc", got)
	}
}

// A provider needing no settings should not have to declare an empty block.
func TestProviderWithoutConfigBlock(t *testing.T) {
	t.Parallel()

	file := load(t, `provider "fake" { type = "fake-container" }`)

	if file.Providers[0].ConfigBody() != nil {
		t.Error("a provider with no config block produced a body")
	}
}

// -------------------------------------------------------------------------
// QUOTA POOLS
// -------------------------------------------------------------------------

// Pool blocks decode into the specs quota compiles.
func TestLoadDecodesPools(t *testing.T) {
	t.Parallel()

	file := load(t, `
provider "aws-lambda" {
  type = "fake-function"

  pool "requests" {
    meter  = "executions"
    limit  = 1000000
    period = "monthly"
  }

  pool "compute" {
    meter  = "gb_seconds"
    limit  = 400000
    period = "monthly"
  }
}
`)

	want := []quota.PoolSpec{
		{Name: "requests", Meter: quota.MeterExecutions, Limit: 1_000_000, Period: quota.PeriodMonthly},
		{Name: "compute", Meter: quota.MeterGBSeconds, Limit: 400_000, Period: quota.PeriodMonthly},
	}

	if diff := cmp.Diff(want, file.Providers[0].PoolSpecs()); diff != "" {
		t.Errorf("PoolSpecs() mismatch (-want +got):\n%s", diff)
	}
}

// No pools is unlimited, not refused, so it must decode to nothing rather than
// to a pool that cannot be satisfied.
func TestProviderWithoutPools(t *testing.T) {
	t.Parallel()

	file := load(t, `provider "fake" { type = "fake-container" }`)

	if specs := file.Providers[0].PoolSpecs(); specs != nil {
		t.Errorf("PoolSpecs() = %v, want nil", specs)
	}
}

// A pool with an unknown meter or period, a non-positive limit, or a reused
// name is refused.
func TestPoolValidation(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "unknown meter",
			src: `provider "p" {
  type = "fake-function"

  pool "cpu" {
    meter  = "vcpu_seconds"
    limit  = 100
    period = "monthly"
  }
}`,
			want: "not something Vagabond counts",
		},
		{
			name: "unknown period",
			src: `provider "p" {
  type = "fake-function"

  pool "requests" {
    meter  = "executions"
    limit  = 100
    period = "weekly"
  }
}`,
			want: `resets "weekly"`,
		},
		{
			name: "zero limit",
			src: `provider "p" {
  type = "fake-function"

  pool "requests" {
    meter  = "executions"
    limit  = 0
    period = "monthly"
  }
}`,
			want: "must be positive",
		},
		{
			name: "negative limit",
			src: `provider "p" {
  type = "fake-function"

  pool "requests" {
    meter  = "executions"
    limit  = -5
    period = "monthly"
  }
}`,
			want: "must be positive",
		},
		{
			name: "duplicate pool name",
			src: `provider "p" {
  type = "fake-function"

  pool "requests" {
    meter  = "executions"
    limit  = 100
    period = "monthly"
  }

  pool "requests" {
    meter  = "executions"
    limit  = 200
    period = "daily"
  }
}`,
			want: `test.hcl:10,3-18: Invalid quota pool; Provider "p" pool "requests" is declared twice`,
		},
		{
			name: "empty pool name",
			src: `provider "p" {
  type = "fake-function"

  pool "" {
    meter  = "executions"
    limit  = 100
    period = "monthly"
  }
}`,
			want: `test.hcl:4,3-10: Invalid quota pool; Provider "p" pool has no name.`,
		},
		{
			name: "limit too large to count",
			src: `provider "p" {
  type = "fake-function"

  pool "compute" {
    meter  = "gb_seconds"
    limit  = 9223372036854775807
    period = "monthly"
  }
}`,
			want: "too large to count",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := loadErr(t, tt.src); !strings.Contains(got, tt.want) {
				t.Errorf("diagnostics = %q, want them to mention %q", got, tt.want)
			}
		})
	}
}

// Every attribute is required, so an operator cannot leave the period to a
// default that silently enforces a daily budget monthly.
func TestPoolRequiresEveryAttribute(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"no meter": `
    limit  = 100
    period = "monthly"`,
		"no limit": `
    meter  = "executions"
    period = "monthly"`,
		"no period": `
    meter = "executions"
    limit = 100`,
	}

	for name, attrs := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			src := `provider "p" {
  type = "fake-function"

  pool "requests" {` + attrs + `
  }
}`

			if got := loadErr(t, src); !strings.Contains(got, "Missing required argument") {
				t.Errorf("diagnostics = %q, want a missing argument error", got)
			}
		})
	}
}

// The diagnostic lists every meter the operator could have written.
func TestPoolDiagnosticListsVocabulary(t *testing.T) {
	t.Parallel()

	got := loadErr(t, `provider "p" {
  type = "fake-function"

  pool "cpu" {
    meter  = "vcpu_seconds"
    limit  = 100
    period = "monthly"
  }
}`)

	for _, m := range quota.Meters() {
		if !strings.Contains(got, string(m)) {
			t.Errorf("diagnostics do not mention the %s meter: %q", m, got)
		}
	}
}

// -------------------------------------------------------------------------
// NAMESPACES
// -------------------------------------------------------------------------

// Namespace quota blocks decode into the specs quota compiles.
func TestLoadDecodesNamespaceShares(t *testing.T) {
	t.Parallel()

	file := load(t, `
provider "fn" { type = "fake-function" }

namespace "ci" {
  quota "fn" {
    pool "compute" {
      meter  = "gb_seconds"
      limit  = 100000
      period = "monthly"
    }
  }
}

namespace "empty" {}
`)

	if len(file.Namespaces) != 2 {
		t.Fatalf("decoded %d namespaces, want 2", len(file.Namespaces))
	}

	want := []quota.PoolSpec{
		{Name: "compute", Meter: quota.MeterGBSeconds, Limit: 100_000, Period: quota.PeriodMonthly},
	}

	if diff := cmp.Diff(want, file.Namespaces[0].Quotas[0].PoolSpecs()); diff != "" {
		t.Errorf("PoolSpecs() mismatch (-want +got):\n%s", diff)
	}
}

// Duplicate namespaces and quotas, unknown providers, and bad share pools are
// refused.
func TestNamespaceValidation(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "duplicate namespace",
			src:  "namespace \"ci\" {}\nnamespace \"ci\" {}",
			want: "Two namespaces are named",
		},
		{
			name: "unknown provider",
			src: `namespace "ci" {
  quota "nowhere" {}
}`,
			want: "names a provider that is not configured",
		},
		{
			name: "duplicate quota",
			src: `provider "fn" { type = "fake-function" }

namespace "ci" {
  quota "fn" {}
  quota "fn" {}
}`,
			want: "declares two quotas",
		},
		{
			name: "invalid share pool",
			src: `provider "fn" { type = "fake-function" }

namespace "ci" {
  quota "fn" {
    pool "compute" {
      meter  = "gb_seconds"
      limit  = 0
      period = "monthly"
    }
  }
}`,
			want: `Namespace "ci" quota for provider "fn" pool "compute"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := loadErr(t, tt.src); !strings.Contains(got, tt.want) {
				t.Errorf("diagnostics = %q, want them to mention %q", got, tt.want)
			}
		})
	}
}

// A namespace may live in its own file, beside the provider it shares.
func TestLoadPathMergesNamespaces(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	write(t, dir, "fn.hcl", `provider "fn" { type = "fake-function" }`)
	write(t, dir, "ci.hcl", `
namespace "ci" {
  quota "fn" {}
}
`)

	file, diags := LoadPath(dir)
	if diags.HasErrors() {
		t.Fatalf("loading %s failed: %s", dir, diags.Error())
	}

	if len(file.Namespaces) != 1 || file.Namespaces[0].Name != "ci" {
		t.Errorf("namespaces = %+v, want ci", file.Namespaces)
	}
}
