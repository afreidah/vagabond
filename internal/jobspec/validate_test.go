// -------------------------------------------------------------------------------
// Semantic Validation Tests
//
// Author: Alex Freidah
//
// Each rule gets a job that breaks it and an assertion on what the diagnostic
// says, since the message is what an author acts on.
// -------------------------------------------------------------------------------

package jobspec

import (
	"strings"
	"testing"
)

// -------------------------------------------------------------------------
// HELPERS
// -------------------------------------------------------------------------

// validate parses a snippet, which must succeed, and returns what the rules
// found as summary and detail strings.
func validate(t *testing.T, src string, meta map[string]string) []string {
	t.Helper()

	file, diags := Parse(Config{
		Filename: "test.vagabond.hcl",
		Source:   []byte(src),
		Meta:     meta,
	})

	if diags.HasErrors() {
		t.Fatalf("parsing failed before validation could run: %s", diags.Error())
	}

	found := Validate(file.Spec)

	messages := make([]string, 0, len(found))
	for _, d := range found {
		messages = append(messages, d.Summary+": "+d.Detail)
	}

	return messages
}

// mentions reports whether any diagnostic contains every fragment given, which
// is how a test states what a message has to tell an author.
func mentions(messages []string, fragments ...string) bool {
	for _, msg := range messages {
		matched := true

		for _, fragment := range fragments {
			if !strings.Contains(msg, fragment) {
				matched = false

				break
			}
		}

		if matched {
			return true
		}
	}

	return false
}

// routed wraps a routing block around the minimal job, for the rules that only
// apply to constraints and affinities.
func routed(body string) string {
	return strings.Replace(minimalJob, `type = "batch"`,
		"type = \"batch\"\n\n  routing {\n"+body+"\n  }", 1)
}

// periodic adds a periodic block to the minimal job, for the rules that check
// a schedule.
func periodic(body string) string {
	return strings.Replace(minimalJob, `type = "batch"`,
		"type = \"batch\"\n\n  periodic {\n"+body+"\n  }", 1)
}

// -------------------------------------------------------------------------
// THE VALID CASE
// -------------------------------------------------------------------------

// The fixture uses every block the specification defines but periodic and
// service, so it is the strongest statement that the rules do not fire on a
// correct job.
func TestValidate_FixtureIsClean(t *testing.T) {
	file, diags := parseFile(t, fixturePath, map[string]string{"version": "abc123"})
	if diags.HasErrors() {
		t.Fatalf("parsing the fixture failed: %s", diags.Error())
	}

	if found := Validate(file.Spec); found.HasErrors() {
		t.Errorf("the fixture does not validate: %s", found.Error())
	}
}

// The smallest valid job produces no diagnostics.
func TestValidate_MinimalJobIsClean(t *testing.T) {
	if messages := validate(t, minimalJob, nil); len(messages) != 0 {
		t.Errorf("a minimal job produced diagnostics: %v", messages)
	}
}

// -------------------------------------------------------------------------
// CLOSED VOCABULARIES
// -------------------------------------------------------------------------

// Validation closes the gap TestParse_DoesNotEnforceVocabularies pins open,
// naming both the rejected value and the valid set.
func TestValidate_ClosedVocabularies(t *testing.T) {
	tests := []struct {
		name      string
		src       string
		fragments []string
	}{
		{
			name:      "retired oci-job driver",
			src:       strings.Replace(minimalJob, `"container"`, `"oci-job"`, 1),
			fragments: []string{"oci-job", "container, function, worker"},
		},
		{
			name:      "nomad system job type",
			src:       strings.Replace(minimalJob, `type = "batch"`, `type = "system"`, 1),
			fragments: []string{"system", "batch, service"},
		},
		{
			name: "unknown architecture",
			src: strings.Replace(minimalJob, `driver = "container"`,
				`driver = "container"

    execution {
      architecture = "x86_64"
    }`, 1),
			fragments: []string{"x86_64", "amd64, arm64"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			messages := validate(t, tt.src, nil)

			if !mentions(messages, tt.fragments...) {
				t.Errorf("diagnostics do not name both the value and the valid set: %v", messages)
			}
		})
	}
}

// -------------------------------------------------------------------------
// STRUCTURE
// -------------------------------------------------------------------------

// A job declaring no task is reported by name.
func TestValidate_JobWithNoTasks(t *testing.T) {
	messages := validate(t, `
job "empty" {
  type = "batch"
}
`, nil)

	if !mentions(messages, "No tasks", "empty") {
		t.Errorf("diagnostics do not report the missing task: %v", messages)
	}
}

// An empty namespace is neither a namespace nor the default, so it is refused
// rather than read as either.
func TestValidate_EmptyNamespace(t *testing.T) {
	messages := validate(t, `
job "ci" {
  type      = "batch"
  namespace = " "

  task "test" {
    driver = "container"

    config {
      image = "golang:1.27"
    }
  }
}
`, nil)

	if !mentions(messages, "Empty namespace", "ci") {
		t.Errorf("diagnostics do not report the empty namespace: %v", messages)
	}
}

// Task names identify a task in results and logs, so two tasks sharing one
// would make an execution unattributable.
func TestValidate_DuplicateTaskNames(t *testing.T) {
	messages := validate(t, `
job "twice" {
  type = "batch"

  task "build" {
    driver = "container"

    config {
      image = "alpine:latest"
    }
  }

  task "build" {
    driver = "container"

    config {
      image = "alpine:latest"
    }
  }
}
`, nil)

	if !mentions(messages, "Duplicate task name", "build") {
		t.Errorf("diagnostics do not report the duplicate: %v", messages)
	}
}

// The specification holds a slice of jobs so that a second one is reported
// rather than silently discarded by a parser that took the first and stopped.
func TestValidate_MultipleJobsInOneFile(t *testing.T) {
	src := minimalJob + `
job "second" {
  type = "batch"

  task "verify" {
    driver = "container"

    config {
      image = "alpine:latest"
    }
  }
}
`

	messages := validate(t, src, nil)

	if !mentions(messages, "Too many jobs") {
		t.Errorf("diagnostics do not report the second job: %v", messages)
	}
}

// -------------------------------------------------------------------------
// TASK CONFIGURATION
// -------------------------------------------------------------------------

// A container task runs an image. Anything more specific about the config block
// belongs to the driver, which is the only thing that knows its schema.
func TestValidate_ContainerWithoutImage(t *testing.T) {
	messages := validate(t, `
job "build" {
  type = "batch"

  task "compile" {
    driver = "container"

    config {
      command = "make"
    }
  }
}
`, nil)

	if !mentions(messages, "Missing image", "compile") {
		t.Errorf("diagnostics do not report the missing image: %v", messages)
	}
}

// An image written out in full must be one a node could pull, while one built
// from metadata waits until it is resolved.
func TestValidate_ImageReference(t *testing.T) {
	bad := strings.Replace(minimalJob, `"alpine:latest"`, `"Not A Reference"`, 1)
	if messages := validate(t, bad, nil); !mentions(messages, "Invalid image", "verify", "Not A Reference") {
		t.Errorf("diagnostics do not report the bad image: %v", messages)
	}

	d := declared(t, optionalJob)

	parsed, diags := Parse(Config{Source: []byte(optionalJob), Meta: d.References()})
	if diags.HasErrors() {
		t.Fatalf("Parse() = %s", diags.Error())
	}

	if found := Validate(parsed.Spec); found.HasErrors() {
		t.Errorf("Validate() of an image built from metadata = %s, want it left until resolved", found.Error())
	}
}

// A container task with no config block is missing its image.
func TestValidate_ContainerWithNoConfigAtAll(t *testing.T) {
	messages := validate(t, `
job "build" {
  type = "batch"

  task "compile" {
    driver = "container"
  }
}
`, nil)

	if !mentions(messages, "Missing image") {
		t.Errorf("diagnostics do not report the missing config: %v", messages)
	}
}

// -------------------------------------------------------------------------
// DURATIONS
// -------------------------------------------------------------------------

// A Duration holds the text a job file carried, because gohcl cannot convert a
// string into a parsed one. This is where that text is proven.
func TestValidate_UnparseableTimeout(t *testing.T) {
	src := strings.Replace(minimalJob, `driver = "container"`,
		`driver  = "container"
    timeout = "soon"`, 1)

	messages := validate(t, src, nil)

	if !mentions(messages, "Invalid timeout", "soon") {
		t.Errorf("diagnostics do not report the unparseable timeout: %v", messages)
	}
}

// A negative timeout is a duration, so it is reported as negative, not as one
// that does not parse.
func TestValidate_NegativeTimeout(t *testing.T) {
	src := strings.Replace(minimalJob, `driver = "container"`,
		`driver  = "container"
    timeout = "-5m"`, 1)

	messages := validate(t, src, nil)

	if !mentions(messages, "Invalid timeout", `"-5m" is negative`) || mentions(messages, "is not a duration") {
		t.Errorf("diagnostics do not report the timeout as negative: %v", messages)
	}
}

// Zero bounds nothing, and an omitted attribute already means unbounded, so the
// two spellings should not differ.
func TestValidate_ZeroTimeout(t *testing.T) {
	src := strings.Replace(minimalJob, `driver = "container"`,
		`driver  = "container"
    timeout = "0s"`, 1)

	messages := validate(t, src, nil)

	if !mentions(messages, "Invalid timeout", "bounds nothing") {
		t.Errorf("diagnostics do not report the zero timeout: %v", messages)
	}
}

// -------------------------------------------------------------------------
// RESOURCES
// -------------------------------------------------------------------------

// A zero or negative CPU or memory request is refused.
func TestValidate_NonPositiveResources(t *testing.T) {
	tests := []struct {
		name      string
		resources string
		fragment  string
	}{
		{name: "zero cpu", resources: "cpu = 0", fragment: "Invalid CPU request"},
		{name: "negative cpu", resources: "cpu = -1", fragment: "Invalid CPU request"},
		{name: "zero memory", resources: "memory = 0", fragment: "Invalid memory request"},
		{name: "negative memory", resources: "memory = -8", fragment: "Invalid memory request"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src := strings.Replace(minimalJob, `driver = "container"`,
				`driver = "container"

    resources {
      `+tt.resources+`
    }`, 1)

			messages := validate(t, src, nil)

			if !mentions(messages, tt.fragment) {
				t.Errorf("diagnostics do not report the resource: %v", messages)
			}
		})
	}
}

// -------------------------------------------------------------------------
// RETRY
// -------------------------------------------------------------------------

// A maximum below the initial delay is never reached, so the policy does not
// mean what it says.
func TestValidate_BackoffMaxBelowInitial(t *testing.T) {
	src := strings.Replace(minimalJob, `driver = "container"`,
		`driver = "container"

    retry {
      attempts = 2

      backoff {
        initial = "30s"
        max     = "5s"
      }
    }`, 1)

	messages := validate(t, src, nil)

	if !mentions(messages, "Invalid backoff", "never reached") {
		t.Errorf("diagnostics do not report the inverted backoff: %v", messages)
	}
}

// A negative attempts count is refused.
func TestValidate_NegativeRetryAttempts(t *testing.T) {
	src := strings.Replace(minimalJob, `driver = "container"`,
		`driver = "container"

    retry {
      attempts = -1
    }`, 1)

	messages := validate(t, src, nil)

	if !mentions(messages, "Invalid retry attempts") {
		t.Errorf("diagnostics do not report the negative attempts: %v", messages)
	}
}

// Zero attempts is legitimate: it forbids retrying, which is a real policy.
func TestValidate_ZeroRetryAttemptsIsAllowed(t *testing.T) {
	src := strings.Replace(minimalJob, `driver = "container"`,
		`driver = "container"

    retry {
      attempts = 0
    }`, 1)

	if messages := validate(t, src, nil); len(messages) != 0 {
		t.Errorf("forbidding retries produced diagnostics: %v", messages)
	}
}

// -------------------------------------------------------------------------
// ROUTING
// -------------------------------------------------------------------------

// An attribute neither published nor under an unchecked prefix matches nothing,
// so a job constraining on it would silently exclude every provider.
func TestValidate_UnknownConstraintAttribute(t *testing.T) {
	src := strings.Replace(minimalJob, `type = "batch"`,
		`type = "batch"

  routing {
    constraint {
      attribute = "node.class"
      operator  = "="
      value     = "large"
    }
  }`, 1)

	messages := validate(t, src, nil)

	if !mentions(messages, "Unknown constraint attribute", "node.class", "provider.") {
		t.Errorf("diagnostics do not report the unknown attribute: %v", messages)
	}
}

// An unknown routing strategy is named alongside the valid set.
func TestValidate_UnknownStrategy(t *testing.T) {
	src := strings.Replace(minimalJob, `type = "batch"`,
		`type = "batch"

  routing {
    strategy = "cheapest"
  }`, 1)

	messages := validate(t, src, nil)

	if !mentions(messages, "Unknown routing strategy", "cheapest", "free-first") {
		t.Errorf("diagnostics do not report the unknown strategy: %v", messages)
	}
}

// An unknown tier mode is named alongside the valid modes.
func TestValidate_UnknownTierMode(t *testing.T) {
	src := strings.Replace(minimalJob, `type = "batch"`,
		`type = "batch"

  routing {
    tiers = "loose"
  }`, 1)

	messages := validate(t, src, nil)

	if !mentions(messages, "Unknown tier mode", "loose", "strict", "weighted") {
		t.Errorf("diagnostics do not report the unknown tier mode: %v", messages)
	}
}

// An affinity that cannot raise a score does nothing, which is more likely a
// mistake than an intention.
func TestValidate_NonPositiveAffinityWeight(t *testing.T) {
	src := strings.Replace(minimalJob, `type = "batch"`,
		`type = "batch"

  routing {
    affinity {
      attribute = "provider.free_quota_percent"
      operator  = ">"
      value     = "50"
      weight    = 0
    }
  }`, 1)

	messages := validate(t, src, nil)

	if !mentions(messages, "Invalid affinity weight") {
		t.Errorf("diagnostics do not report the weight: %v", messages)
	}
}

// -------------------------------------------------------------------------
// PERIODIC
// -------------------------------------------------------------------------

// A periodic block using every attribute produces no diagnostics, so the
// schedule rules do not fire on a correct one.
func TestValidate_PeriodicJobIsClean(t *testing.T) {
	messages := validate(t, periodic(`
    crons            = ["0 3 * * 1-5", "@hourly"]
    time_zone        = "Europe/Berlin"
    prohibit_overlap = true
    enabled          = true`), nil)

	if len(messages) != 0 {
		t.Errorf("a valid periodic job produced diagnostics: %v", messages)
	}
}

// Each schedule a periodic block cannot launch by is reported with the cron
// or zone at fault.
func TestValidate_PeriodicSchedule(t *testing.T) {
	tests := []struct {
		name      string
		body      string
		fragments []string
	}{
		{
			name:      "no crons",
			body:      `crons = []`,
			fragments: []string{"No crons", "at least one"},
		},
		{
			name:      "unsupported macro",
			body:      `crons = ["@5minutes"]`,
			fragments: []string{"Invalid cron", "@5minutes", "five fields"},
		},
		{
			name:      "no date matches",
			body:      `crons = ["0 0 30 2 *"]`,
			fragments: []string{"Invalid cron", "no date matches"},
		},
		{
			name:      "unknown zone",
			body:      "crons = [\"@daily\"]\n    time_zone = \"Mars/Base\"",
			fragments: []string{"Invalid time zone", "Mars/Base", "UTC"},
		},
		{
			name:      "local zone",
			body:      "crons = [\"@daily\"]\n    time_zone = \"Local\"",
			fragments: []string{"Invalid time zone", "Local"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			messages := validate(t, periodic(tt.body), nil)

			if !mentions(messages, tt.fragments...) {
				t.Errorf("diagnostics do not mention %v: %v", tt.fragments, messages)
			}
		})
	}
}

// A periodic job cannot be parameterized, even with optional keys only, since
// a scheduled launch has no metadata to give it.
func TestValidate_PeriodicJobIsNotParameterized(t *testing.T) {
	for _, key := range []string{`meta "version" {}`, `meta "version" { optional = true }`} {
		t.Run(key, func(t *testing.T) {
			src := strings.Replace(periodic(`crons = ["@daily"]`), `type = "batch"`,
				"type = \"batch\"\n\n  parameterized {\n    "+key+"\n  }", 1)

			messages := validate(t, src, map[string]string{"version": "abc123"})

			if !mentions(messages, "is parameterized", "Remove one of the two") {
				t.Errorf("diagnostics do not refuse the parameterized block: %v", messages)
			}
		})
	}
}

// -------------------------------------------------------------------------
// COLLECTING
// -------------------------------------------------------------------------

// A validator that stops at the first problem makes an author fix a file one
// line per run.
func TestValidate_ReportsEveryProblem(t *testing.T) {
	messages := validate(t, `
job "broken" {
  type = "system"

  routing {
    strategy = "cheapest"
  }

  task "one" {
    driver  = "oci-job"
    timeout = "0s"
  }
}
`, nil)

	if len(messages) < 4 {
		t.Errorf("got %d diagnostics, want at least 4:\n%s",
			len(messages), strings.Join(messages, "\n"))
	}
}

// Validate is safe to call on nothing, so a caller need not check first.
func TestValidate_NilFile(t *testing.T) {
	if diags := Validate(nil); diags.HasErrors() {
		t.Errorf("validating nil produced diagnostics: %s", diags.Error())
	}
}

// A file that parsed to no jobs at all is reported rather than passing quietly.
func TestValidate_EmptyFile(t *testing.T) {
	file, diags := Parse(Config{Filename: "test.vagabond.hcl", Source: []byte("")})
	if diags.HasErrors() {
		t.Fatalf("parsing an empty file failed: %s", diags.Error())
	}

	if found := Validate(file.Spec); !found.HasErrors() {
		t.Error("an empty specification validated cleanly")
	}
}

// -------------------------------------------------------------------------
// CONSTRAINT OPERATORS AND ATTRIBUTES
// -------------------------------------------------------------------------

// An unknown operator is named alongside the valid set.
func TestValidate_UnknownOperator(t *testing.T) {
	messages := validate(t, routed(`
    constraint {
      attribute = "provider.architecture"
      operator  = "contains"
      value     = "amd64"
    }`), nil)

	if !mentions(messages, "Unknown constraint operator", "contains", "set_contains") {
		t.Errorf("diagnostics do not name the operator and the valid set: %v", messages)
	}
}

// A typo in an attribute name is reported rather than excluding every provider
// and reading as a capacity problem.
func TestValidate_MisspelledAttribute(t *testing.T) {
	messages := validate(t, routed(`
    constraint {
      attribute = "provider.architekture"
      operator  = "set_contains"
      value     = "amd64"
    }`), nil)

	if !mentions(messages, "Unknown constraint attribute", "provider.architekture") {
		t.Errorf("diagnostics do not report the typo: %v", messages)
	}
}

// A provider's meta is open by definition, so anything under the meta prefix
// is accepted without Vagabond knowing what it means.
func TestValidate_ProviderMetaIsNotChecked(t *testing.T) {
	messages := validate(t, routed(`
    constraint {
      attribute = "provider.meta.region"
      operator  = "="
      value     = "eu-west"
    }`), nil)

	if len(messages) != 0 {
		t.Errorf("an operator tag was rejected: %v", messages)
	}
}

// is_set asks only whether an attribute exists, so a value alongside it is a
// misunderstanding rather than something to ignore.
func TestValidate_PresenceOperatorWithValue(t *testing.T) {
	messages := validate(t, routed(`
    constraint {
      attribute = "provider.internet"
      operator  = "is_set"
      value     = "true"
    }`), nil)

	if !mentions(messages, "Unexpected constraint value", "is_set") {
		t.Errorf("diagnostics do not report the unused value: %v", messages)
	}
}

// A presence operator with no value is valid.
func TestValidate_PresenceOperatorWithoutValue(t *testing.T) {
	messages := validate(t, routed(`
    constraint {
      attribute = "provider.internet"
      operator  = "is_set"
    }`), nil)

	if len(messages) != 0 {
		t.Errorf("a presence operator with no value was rejected: %v", messages)
	}
}

// A comparison operator with no value is refused.
func TestValidate_ComparisonWithoutValue(t *testing.T) {
	messages := validate(t, routed(`
    constraint {
      attribute = "provider.architecture"
      operator  = "set_contains"
    }`), nil)

	if !mentions(messages, "Missing constraint value", "set_contains") {
		t.Errorf("diagnostics do not report the missing value: %v", messages)
	}
}

// Affinity operators are checked the same way as constraint operators.
func TestValidate_AffinityOperatorIsChecked(t *testing.T) {
	messages := validate(t, routed(`
    affinity {
      attribute = "provider.free_quota_percent"
      operator  = "roughly"
      value     = "50"
      weight    = 40
    }`), nil)

	if !mentions(messages, "Unknown affinity operator", "roughly") {
		t.Errorf("diagnostics do not check affinity operators: %v", messages)
	}
}

// -------------------------------------------------------------------------
// TEMPLATES
// -------------------------------------------------------------------------

// withTask adds body to the minimal job's task, for the template rules.
func withTask(body string) string {
	return strings.Replace(minimalJob, `driver = "container"`, `driver = "container"`+"\n"+body, 1)
}

// A template must parse and render into the environment or one file under
// local/ or secrets/, no two the same, with octal perms. One calling secret
// needs a vault block to read Vault with, and is told so plainly.
func TestValidate_Templates(t *testing.T) {
	tests := map[string]struct {
		body string
		want []string
	}{
		"secret with a vault block": {
			body: `vault {}
    template {
      env  = true
      data = "{{ with secret \"secret/data/x\" }}A={{ .Data.data.a }}{{ end }}"
    }`,
		},
		"secret without a vault block": {
			body: `template {
      env  = true
      data = "{{ with secret \"secret/data/x\" }}A={{ .Data.data.a }}{{ end }}"
    }`,
			want: []string{"Template reads Vault without a vault block", "Template 1 calls secret", "Add a vault block"},
		},
		"unknown function": {
			body: `vault {}
    template {
      env  = true
      data = "A={{ dict }}"
    }`,
			want: []string{"Invalid template", `Template 1 does not parse`, `function "dict" not defined`},
		},
		"files reading env": {
			body: `template {
      destination = "secrets/ca.pem"
      perms       = "0600"
      data        = "{{ env \"VAGABOND_META_REPO\" }}"
    }
    template {
      destination = "local/app.conf"
      data        = "plain"
    }`,
		},
		"no output": {
			body: `template {
      data = "A=1"
    }`,
			want: []string{"Template without output", "Template 1 sets neither env = true nor destination"},
		},
		"two outputs": {
			body: `template {
      env         = true
      destination = "secrets/a.env"
      data        = "A=1"
    }`,
			want: []string{"Template with two outputs", "Template 1 sets both"},
		},
		"perms without a file": {
			body: `template {
      env   = true
      perms = "0600"
      data  = "A=1"
    }`,
			want: []string{"Template perms without a file", "Template 1 sets perms"},
		},
		"outside the task directory": {
			body: `template {
      destination = "secrets/../etc/passwd"
      data        = "x"
    }`,
			want: []string{"Invalid template destination", `"secrets/../etc/passwd"`},
		},
		"absolute": {
			body: `template {
      destination = "/secrets/a"
      data        = "x"
    }`,
			want: []string{"Invalid template destination", "under local/ or secrets/"},
		},
		"a directory": {
			body: `template {
      destination = "secrets/"
      data        = "x"
    }`,
			want: []string{"Invalid template destination"},
		},
		"same file twice": {
			body: `template {
      destination = "secrets/a"
      data        = "x"
    }
    template {
      destination = "secrets/./a"
      data        = "y"
    }`,
			want: []string{"Duplicate template destination", "Templates 1 and 2 both write secrets/a"},
		},
		"perms not octal": {
			body: `template {
      destination = "secrets/a"
      perms       = "0999"
      data        = "x"
    }`,
			want: []string{"Invalid template perms", `"0999"`},
		},
		"perms past 0777": {
			body: `template {
      destination = "secrets/a"
      perms       = "4755"
      data        = "x"
    }`,
			want: []string{"Invalid template perms", "at most"},
		},
		"bad syntax": {
			body: `template {
      env  = true
      data = "A={{ .Data }"
    }`,
			want: []string{"Invalid template", "Template 1 does not parse"},
		},
		"empty role": {
			body: `vault {
      role = " "
    }`,
			want: []string{"Empty Vault role", "leave role out"},
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			messages := validate(t, withTask(tt.body), nil)

			switch {
			case tt.want == nil && len(messages) > 0:
				t.Errorf("validate() = %v, want nothing", messages)
			case tt.want != nil && !mentions(messages, tt.want...):
				t.Errorf("validate() = %v, want one mentioning %q", messages, tt.want)
			}
		})
	}
}

// A Nomad template field with no meaning here is refused by decoding, naming
// the field and its line.
func TestParse_RefusesNomadOnlyTemplateFields(t *testing.T) {
	_, diags := Parse(Config{Filename: "test.vagabond.hcl", Source: []byte(withTask(`template {
      env         = true
      data        = "A=1"
      change_mode = "restart"
    }`))})

	if !diags.HasErrors() || !strings.Contains(diags.Error(), `"change_mode"`) || diags[0].Subject == nil {
		t.Errorf("Parse() = %v, want change_mode refused with its line", diags)
	}
}

// -------------------------------------------------------------------------
// IDENTITIES
// -------------------------------------------------------------------------

// An identity needs a name that makes a variable, no other with it, an
// audience, a ttl within the most a token lives, somewhere to go, and a file
// no template writes. vault_default needs nowhere to go beside a vault block.
func TestValidate_Identities(t *testing.T) {
	tests := map[string]struct {
		body string
		want []string
	}{
		"handed over": {
			body: `identity {
      name = "aws"
      aud  = ["sts.amazonaws.com"]
      ttl  = "1h"
      env  = true
      file = true
    }`,
		},
		"vault_default for the login": {
			body: `vault {}
    identity {
      name = "vault_default"
      aud  = ["vault.io"]
    }`,
		},
		"vault_default without a vault block": {
			body: `identity {
      name = "vault_default"
      aud  = ["vault.io"]
    }`,
			want: []string{"Identity handed over nowhere", `"vault_default"`},
		},
		"handed over nowhere": {
			body: `identity {
      name = "aws"
      aud  = ["sts.amazonaws.com"]
    }`,
			want: []string{"Identity handed over nowhere", "env = true nor file = true"},
		},
		"name that makes no variable": {
			body: `identity {
      name = "my-cloud"
      aud  = ["x"]
      env  = true
    }`,
			want: []string{"Invalid identity name", `"my-cloud"`},
		},
		"two with one name": {
			body: `identity {
      name = "aws"
      aud  = ["x"]
      env  = true
    }
    identity {
      name = "aws"
      aud  = ["y"]
      file = true
    }`,
			want: []string{"Duplicate identity name", `"aws"`},
		},
		"no audience": {
			body: `identity {
      name = "aws"
      aud  = []
      env  = true
    }`,
			want: []string{"Identity without an audience", `"aws"`},
		},
		"zero ttl": {
			body: `identity {
      name = "aws"
      aud  = ["x"]
      ttl  = "0s"
      env  = true
    }`,
			want: []string{"Invalid identity ttl", "at most 12h0m0s"},
		},
		"ttl past the longest": {
			body: `identity {
      name = "aws"
      aud  = ["x"]
      ttl  = "13h"
      env  = true
    }`,
			want: []string{"Invalid identity ttl", `"13h"`},
		},
		"template writes the token's file": {
			body: `template {
      destination = "secrets/vagabond_aws.jwt"
      data        = "x"
    }
    identity {
      name = "aws"
      aud  = ["x"]
      file = true
    }`,
			want: []string{"Template writes an identity's file", "Template 1 writes secrets/vagabond_aws.jwt"},
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			messages := validate(t, withTask(tt.body), nil)

			switch {
			case tt.want == nil && len(messages) > 0:
				t.Errorf("validate() = %v, want nothing", messages)
			case tt.want != nil && !mentions(messages, tt.want...):
				t.Errorf("validate() = %v, want one mentioning %q", messages, tt.want)
			}
		})
	}
}
