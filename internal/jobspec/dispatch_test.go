// -------------------------------------------------------------------------------
// Registration and Dispatch Metadata Tests
//
// Author: Alex Freidah
//
// What register validates with metadata standing as its own reference, what a
// dispatch may supply, and how metadata, the meta block under what was
// supplied, reaches a task's config and env.
// -------------------------------------------------------------------------------

package jobspec

import (
	"strings"
	"testing"
)

// -------------------------------------------------------------------------
// HELPERS
// -------------------------------------------------------------------------

const optionalJob = `
job "build" {
  type = "batch"

  meta {
    team = "ci"
  }

  parameterized {
    meta "version" {}
    meta "channel" { optional = true }
  }

  task "package" {
    driver = "container"

    config {
      image = "golang:${meta.version}"
    }

    env {
      MODE = "release"
    }
  }
}
`

const defaultedJob = `
job "build" {
  type = "batch"

  meta {
    team    = "ci"
    channel = "stable"
  }

  parameterized {
    meta "version" {}
    meta "channel" { optional = true }
    meta "arch" { optional = true }
  }

  task "package" {
    driver = "container"

    config {
      image = "golang:${meta.version}-${meta.channel}"
    }

    env {
      TEAM = "${meta.team}"
    }
  }
}
`

const plainJob = `
job "nightly" {
  type = "batch"

  task "sweep" {
    driver = "container"

    config {
      image = "alpine:3.20"
    }
  }
}
`

// declared reads src's declaration, failing the test on any diagnostic.
func declared(t *testing.T, src string) Declaration {
	t.Helper()

	d, diags := Declared("test.vagabond.hcl", []byte(src))
	if diags.HasErrors() {
		t.Fatalf("Declared() = %s", diags.Error())
	}

	return d
}

// -------------------------------------------------------------------------
// REGISTRATION
// -------------------------------------------------------------------------

// Declared reads a job's required and optional keys, and a plain job as not
// parameterized.
func TestDeclared(t *testing.T) {
	d := declared(t, optionalJob)

	if d.Job != "build" || d.Keys == nil || len(d.Keys.Meta) != 2 {
		t.Fatalf("Declared() = %+v, want build declaring two keys", d)
	}

	if required := d.Keys.Required(); len(required) != 1 || required[0].Name != "version" || !d.Keys.Declares("channel") {
		t.Errorf("keys = %+v, want version required and channel declared", d.Keys.Meta)
	}

	if plain := declared(t, plainJob); plain.Keys != nil || plain.Job != "nightly" {
		t.Errorf("Declared(plain) = %+v", plain)
	}
}

// Register validates with each declared key standing as its own reference,
// so the job passes without values and keeps its references intact.
func TestReferences_ValidateWithoutValues(t *testing.T) {
	d := declared(t, optionalJob)

	parsed, diags := Parse(Config{Source: []byte(optionalJob), Meta: d.References()})
	if diags.HasErrors() {
		t.Fatalf("Parse() = %s", diags.Error())
	}

	if found := Validate(parsed.Spec); found.HasErrors() {
		t.Fatalf("Validate() = %s", found.Error())
	}

	image, _ := parsed.Spec.Jobs[0].Tasks[0].Image()
	if image != "golang:${meta.version}" {
		t.Errorf("image = %q, want the reference kept as written", image)
	}
}

// A reference to a key the job never declared is a typo, caught at register.
func TestReferences_UndeclaredReferenceFails(t *testing.T) {
	typo := strings.Replace(optionalJob, "${meta.version}", "${meta.verison}", 1)
	d := declared(t, typo)

	if _, diags := Parse(Config{Source: []byte(typo), Meta: d.References()}); !diags.HasErrors() {
		t.Error("an undeclared reference parsed at register")
	}
}

// -------------------------------------------------------------------------
// DISPATCH
// -------------------------------------------------------------------------

// A dispatch with unpermitted metadata or a missing required key is refused.
func TestCheckDispatch(t *testing.T) {
	parameterized := declared(t, optionalJob)
	plain := declared(t, plainJob)

	tests := []struct {
		name     string
		decl     Declaration
		supplied map[string]string
		want     string
	}{
		{name: "required only", decl: parameterized, supplied: map[string]string{"version": "1"}},
		{name: "required and optional", decl: parameterized, supplied: map[string]string{"version": "1", "channel": "beta"}},
		{name: "plain with none", decl: plain},
		{name: "plain with some", decl: plain, supplied: map[string]string{"x": "1"}, want: "not parameterized"},
		{name: "unpermitted", decl: parameterized, supplied: map[string]string{"version": "1", "branch": "main"}, want: "does not declare metadata branch"},
		{name: "missing required", decl: parameterized, supplied: map[string]string{"channel": "beta"}, want: "requires metadata that was not supplied: version"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.decl.CheckDispatch(tt.supplied)

			switch {
			case tt.want == "" && err != nil:
				t.Errorf("CheckDispatch() = %v, want nil", err)
			case tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)):
				t.Errorf("CheckDispatch() = %v, want it to mention %q", err, tt.want)
			}
		})
	}
}

// A task sees supplied values in its config, and its metadata, the job's meta
// block overridden by what was supplied, as VAGABOND_META_* in its env.
func TestParse_BindsMetaToTasks(t *testing.T) {
	parsed, diags := Parse(Config{
		Source: []byte(optionalJob),
		Meta:   map[string]string{"version": "1.27", "team": "platform"},
	})
	if diags.HasErrors() {
		t.Fatalf("Parse() = %s", diags.Error())
	}

	task := &parsed.Spec.Jobs[0].Tasks[0]

	if image, _ := task.Image(); image != "golang:1.27" {
		t.Errorf("image = %q, want golang:1.27", image)
	}

	env, envDiags := task.Environment()
	if envDiags.HasErrors() {
		t.Fatalf("Environment() = %s", envDiags.Error())
	}

	want := map[string]string{
		"MODE":                  "release",
		"VAGABOND_META_VERSION": "1.27",
		"VAGABOND_META_TEAM":    "platform",
	}

	for key, value := range want {
		if env[key] != value {
			t.Errorf("env[%s] = %q, want %q", key, env[key], value)
		}
	}
}

// ${meta.key} reads the job's meta block for a key the submission leaves out,
// and the supplied value when there is one. Register binds each declared key
// to its own text, which wins over the block, so the reference survives.
func TestParse_MetaBlockStandsIn(t *testing.T) {
	decl := declared(t, defaultedJob)

	tests := []struct {
		name     string
		supplied map[string]string
		image    string
	}{
		{name: "optional key left out", supplied: map[string]string{"version": "1.27"}, image: "golang:1.27-stable"},
		{name: "optional key supplied", supplied: map[string]string{"version": "1.27", "channel": "beta"}, image: "golang:1.27-beta"},
		{name: "register", supplied: decl.References(), image: "golang:${meta.version}-${meta.channel}"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parsed, diags := Parse(Config{Source: []byte(defaultedJob), Meta: tt.supplied})
			if diags.HasErrors() {
				t.Fatalf("Parse() = %s", diags.Error())
			}

			task := &parsed.Spec.Jobs[0].Tasks[0]

			if image, _ := task.Image(); image != tt.image {
				t.Errorf("image = %q, want %q", image, tt.image)
			}

			// A key only the meta block names, declared nowhere, is readable as well
			if env, _ := task.Environment(); env["TEAM"] != "ci" {
				t.Errorf("env[TEAM] = %q, want ci", env["TEAM"])
			}
		})
	}
}

// An optional key neither the submission nor the meta block gives still fails
// at the reference, naming the key.
func TestParse_MetaKeyNeitherGivesFails(t *testing.T) {
	src := strings.Replace(defaultedJob, "${meta.channel}", "${meta.arch}", 1)

	_, diags := Parse(Config{Source: []byte(src), Meta: map[string]string{"version": "1.27"}})
	if !diags.HasErrors() || !strings.Contains(diags.Error(), `"arch"`) {
		t.Errorf("Parse() = %v, want it to name arch", diags)
	}
}
