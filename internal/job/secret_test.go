// -------------------------------------------------------------------------------
// Secret Tests
//
// Author: Alex Freidah
//
// Covers where a vault secret is read on each KV version, and what a
// submission's copy of a task does with what was fetched: its config and env
// read the values, a number kept a number, and every string and number among
// them is scrubbed from errors.
// -------------------------------------------------------------------------------

package job

import (
	"slices"
	"testing"

	"github.com/zclconf/go-cty/cty"
)

// A version 1 path is read as written; a version 2 path gains data/ after its
// mount, unless it holds it already.
func TestSecret_VaultPath(t *testing.T) {
	kv2 := &SecretConfig{Engine: new(EngineKV2)}

	tests := map[string]struct {
		secret Secret
		want   string
	}{
		"version 1":                {Secret{Path: "kv/app/db"}, "kv/app/db"},
		"version 1 named":          {Secret{Path: "kv/app/db", Config: &SecretConfig{Engine: new(EngineKV)}}, "kv/app/db"},
		"version 2":                {Secret{Path: "kv/app/db", Config: kv2}, "kv/data/app/db"},
		"version 2 with data":      {Secret{Path: "kv/data/app/db", Config: kv2}, "kv/data/app/db"},
		"version 2 at a mount top": {Secret{Path: "kv/db", Config: kv2}, "kv/data/db"},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := tt.secret.VaultPath(); got != tt.want {
				t.Errorf("VaultPath() = %q, want %q", got, tt.want)
			}
		})
	}
}

// The copy WithRendered makes reads the fetched values in its env and config,
// a number as its text; the task it came from holds none of them, and every
// string and number but no boolean is among the values scrubbed.
func TestTask_WithRenderedSecrets(t *testing.T) {
	task := &Task{
		Secrets: []Secret{{Name: "db", Provider: SecretProviderVault, Path: "kv/db"}},
		Env:     rawBlock(t, "DB_PASSWORD = secret.db.password\nDB_PORT = secret.db.port"),
		Config:  rawBlock(t, `args = ["--user", "${secret.db.user}"]`),
	}

	if !task.Renders() {
		t.Error("Renders() = false for a task with a secret")
	}

	rendered := task.WithRendered(Rendered{Secrets: map[string]cty.Value{"db": cty.ObjectVal(map[string]cty.Value{
		"user":     cty.StringVal("app"),
		"password": cty.StringVal("hunter22"),
		"port":     cty.NumberIntVal(5432),
		"tls":      cty.True,
		"hosts":    cty.TupleVal([]cty.Value{cty.StringVal("db-1.internal")}),
	})}})

	env, diags := rendered.Environment()
	if diags.HasErrors() || env["DB_PASSWORD"] != "hunter22" || env["DB_PORT"] != "5432" {
		t.Errorf("Environment() = %v, %s; want the fetched values", env, diags.Error())
	}

	if args, _ := rendered.ConfigStrings("args"); !slices.Equal(args, []string{"--user", "app"}) {
		t.Errorf("args = %q, want the fetched user", args)
	}

	if task.Vars != nil {
		t.Error("the task WithRendered copied now reads the values too")
	}

	if got, want := rendered.secrets(), []string{"db-1.internal", "hunter22", "5432", "app"}; !slices.Equal(got, want) {
		t.Errorf("secrets() = %q, want %q", got, want)
	}
}
