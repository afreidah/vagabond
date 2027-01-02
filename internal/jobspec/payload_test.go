// -------------------------------------------------------------------------------
// Payload Tests
//
// Author: Alex Freidah
//
// A payload is refused when its job takes none or when it is too large, and
// otherwise reaches every task of a job that takes one, empty when none was
// sent. A template reads it only in such a job, and is told so plainly in any
// other.
// -------------------------------------------------------------------------------

package jobspec

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/afreidah/vagabond/internal/job"
)

// -------------------------------------------------------------------------
// FIXTURES
// -------------------------------------------------------------------------

// payloadJob is a job whose parameterized block holds the line given to
// Sprintf, with two tasks whose templates write the payload to a file.
const payloadJob = `
job "patch" {
  parameterized {
    %s
  }

  task "apply" {
    driver = "container"

    config {
      image = "alpine:latest"
    }

    template {
      destination = "local/change.patch"
      data        = "{{ payload }}"
    }
  }

  task "check" {
    driver = "container"

    config {
      image = "alpine:latest"
    }
  }
}
`

// withSetting is payloadJob with line in its parameterized block.
func withSetting(line string) string {
	return fmt.Sprintf(payloadJob, line)
}

// parsed parses src sent payload, returning the job it decoded and its
// diagnostics joined into one string, empty when there are none.
func parsed(t *testing.T, src string, payload []byte) (*job.Job, string) {
	t.Helper()

	file, diags := Parse(Config{Filename: "test.vagabond.hcl", Source: []byte(src), Payload: payload})

	var said string
	if len(diags) > 0 {
		said = diags.Error()
	}

	if file == nil || file.Spec == nil || len(file.Spec.Jobs) == 0 {
		return nil, said
	}

	return &file.Spec.Jobs[0], said
}

// -------------------------------------------------------------------------
// REFUSALS
// -------------------------------------------------------------------------

// A payload setting other than the three is refused, naming the valid ones.
func TestParse_InvalidPayloadSetting(t *testing.T) {
	_, got := parsed(t, withSetting(`payload = "sometimes"`), nil)

	for _, want := range []string{`Invalid payload setting in job "patch"`, `"sometimes"`, "optional, required, forbidden"} {
		if !strings.Contains(got, want) {
			t.Errorf("diagnostics = %q, want one mentioning %q", got, want)
		}
	}
}

// A payload is refused when its job takes none, by having no parameterized
// block or forbidding one, and when it passes MaxPayload; one at the limit,
// or none at all to a job that forbids one, is accepted.
func TestParse_PayloadRefusals(t *testing.T) {
	tests := map[string]struct {
		src     string
		payload []byte
		want    string
	}{
		"not parameterized": {minimalJob, []byte("x"), `Unexpected payload for job "example"`},
		"forbidden":         {withSetting(`payload = "forbidden"`), []byte("x"), `Unexpected payload for job "patch"`},
		"too large":         {withSetting(""), bytes.Repeat([]byte("x"), job.MaxPayload+1), "Payload too large"},
		"at the limit":      {withSetting(""), bytes.Repeat([]byte("x"), job.MaxPayload), ""},
		"none to forbidden": {withSetting(`payload = "forbidden"`), nil, ""},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, got := parsed(t, tt.src, tt.payload)

			switch {
			case tt.want == "" && got != "":
				t.Errorf("diagnostics = %q, want none", got)
			case !strings.Contains(got, tt.want):
				t.Errorf("diagnostics = %q, want one mentioning %q", got, tt.want)
			}
		})
	}
}

// -------------------------------------------------------------------------
// BINDING
// -------------------------------------------------------------------------

// Every task of a job taking a payload holds what was sent, empty rather than
// nil when nothing was; a task of a job taking none holds nil.
func TestParse_PayloadReachesEveryTask(t *testing.T) {
	tests := map[string]struct {
		src     string
		payload []byte
		want    []byte
	}{
		"sent":              {withSetting(`payload = "required"`), []byte("--- a\n+++ b\n"), []byte("--- a\n+++ b\n")},
		"optional, no send": {withSetting(""), nil, []byte{}},
		"forbidden":         {withSetting(`payload = "forbidden"`), nil, nil},
		"not parameterized": {minimalJob, nil, nil},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			j, diags := parsed(t, tt.src, tt.payload)
			if diags != "" {
				t.Fatalf("parsing failed: %s", diags)
			}

			for _, task := range j.Tasks {
				if !bytes.Equal(task.Payload, tt.want) || (task.Payload == nil) != (tt.want == nil) {
					t.Errorf("task %s holds payload %q (nil %v), want %q (nil %v)",
						task.Name, task.Payload, task.Payload == nil, tt.want, tt.want == nil)
				}
			}
		})
	}
}

// -------------------------------------------------------------------------
// TEMPLATES
// -------------------------------------------------------------------------

// A template calling payload validates in a job taking one, and is told
// plainly that its job takes none in a job without a parameterized block or
// one forbidding a payload.
func TestValidate_PayloadTemplate(t *testing.T) {
	refused := []string{"Template reads a payload its job does not take", "Template 1 calls payload", "Allow one there"}

	tests := map[string]struct {
		src  string
		want []string
	}{
		"taken":     {withSetting(""), nil},
		"forbidden": {withSetting(`payload = "forbidden"`), refused},
		"not parameterized": {withTask(`template {
      destination = "local/change.patch"
      data        = "{{ payload }}"
    }`), refused},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			messages := validate(t, tt.src, nil)

			switch {
			case tt.want == nil && len(messages) > 0:
				t.Errorf("validate() = %v, want nothing", messages)
			case tt.want != nil && !mentions(messages, tt.want...):
				t.Errorf("validate() = %v, want one mentioning %q", messages, tt.want)
			}
		})
	}
}
