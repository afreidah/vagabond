// -------------------------------------------------------------------------------
// Task - the unit of work a job dispatches
//
// Author: Alex Freidah
//
// A task states what it needs rather than who should run it: an execution
// contract, resources, a source to fetch, and the limits it runs within, with
// no provider named. Optional scalars are pointers because a zero the author
// set and an omitted field mean opposite things: attempts = 0 forbids retrying,
// while an absent attempts takes the default.
// -------------------------------------------------------------------------------

package job

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
)

// -------------------------------------------------------------------------
// TASK
// -------------------------------------------------------------------------

// Task is one unit of work within a job.
//
// Timeout is the task's own bound. Admission compares it against each
// candidate's limit, so a provider killing a task below it is an admission bug.
// Vars, Meta, SecretMeta and Payload are set by the parser, not decoded, and
// rendered only on one submission's copy, by WithRendered. Payload is nil when
// the job takes none, and empty when it takes one and none was sent. Service is set on a service
// job's one task, and on no other. Config and Env are raw blocks, which
// jobs.DocumentTask supplies evaluated in a task's JSON form.
type Task struct {
	Name             string                 `hcl:"name,label" json:"name"`
	Driver           DriverName             `hcl:"driver" json:"driver"`
	Config           *RawBlock              `hcl:"config,block" json:"-"`
	Env              *RawBlock              `hcl:"env,block" json:"-"`
	Source           *Source                `hcl:"source,block" json:"source,omitempty"`
	WorkingDirectory *string                `hcl:"working_directory,optional" json:"working_directory,omitempty"`
	Resources        *Resources             `hcl:"resources,block" json:"resources,omitempty"`
	Timeout          *Duration              `hcl:"timeout,optional" json:"timeout,omitempty"`
	Network          *Network               `hcl:"network,block" json:"network,omitempty"`
	Execution        *ExecutionRequirements `hcl:"execution,block" json:"execution,omitempty"`
	Retry            *Retry                 `hcl:"retry,block" json:"retry,omitempty"`
	Vault            *Vault                 `hcl:"vault,block" json:"vault,omitempty"`
	Templates        []Template             `hcl:"template,block" json:"template,omitempty"`
	Identities       []Identity             `hcl:"identity,block" json:"identity,omitempty"`
	Secrets          []Secret               `hcl:"secret,block" json:"secret,omitempty"`
	Service          *Service               `hcl:"service,block" json:"service,omitempty"`
	Cache            *Cache                 `hcl:"cache,block" json:"cache,omitempty"`

	Vars       *hcl.EvalContext  `json:"-"` // what config and env are evaluated against
	Meta       map[string]string `json:"-"` // the job's metadata as this task sees it
	SecretMeta []string          `json:"-"` // the keys of Meta whose values no record or message shows
	Payload    []byte            `json:"-"` // what its templates' payload function returns

	rendered Rendered       // what was fetched and rendered for one submission
	transfer *CacheTransfer // how one submission restores and saves its cache, nil for none
}

// MetaEnvPrefix names the environment variables every task receives for its
// metadata.
const MetaEnvPrefix = "VAGABOND_META_"

// Redacted stands in for a secret value wherever Vagabond keeps or reports
// one: a record of a run's metadata, and a message quoting the value.
const Redacted = "[redacted]"

// Environment is the task's environment in rising precedence: VAGABOND_META_<KEY>
// for each metadata key, then the env block evaluated against Vars, then what
// its templates rendered for this submission.
func (t *Task) Environment() (map[string]string, hcl.Diagnostics) {
	env := make(map[string]string, len(t.Meta)+len(t.rendered.Env))

	for key, value := range t.Meta {
		env[MetaEnv(key)] = value
	}

	block, diags := t.Env.Attributes(t.Vars)
	maps.Copy(env, block)
	maps.Copy(env, t.rendered.Env)

	return env, diags
}

// WithRendered is a copy of the task holding rendered, what its secrets,
// templates and identities produced for one submission: the secrets its config
// and env read, variables over the rest of its environment, and files. The
// task it came from, shared by every attempt, never holds the values.
func (t *Task) WithRendered(rendered Rendered) *Task {
	out := *t
	out.rendered = rendered

	if len(rendered.Secrets) > 0 {
		out.Vars = SecretContext(t.Vars, rendered.Secrets)
	}

	return &out
}

// WithCache is a copy of the task restoring and saving its cache through
// transfer, for one submission to a provider that keeps caches.
func (t *Task) WithCache(transfer *CacheTransfer) *Task {
	out := *t
	out.transfer = transfer

	return &out
}

// CacheTransfer is how this submission restores and saves the task's cache,
// nil before WithCache or when the provider keeps none.
func (t *Task) CacheTransfer() *CacheTransfer {
	return t.transfer
}

// Files is what the task's templates and identities wrote for this
// submission, none before WithRendered.
func (t *Task) Files() []RenderedFile {
	return t.rendered.Files
}

// WritesFiles reports whether any of the task's templates or identities writes
// a file, which only a provider that places files can run.
func (t *Task) WritesFiles() bool {
	return slices.ContainsFunc(t.Templates, func(tmpl Template) bool { return tmpl.Destination != nil }) ||
		slices.ContainsFunc(t.Identities, func(id Identity) bool { return id.File })
}

// Renders reports whether a submission of the task needs anything fetched or
// rendered: a secret, a template, or an identity handed over in its
// environment or as a file.
func (t *Task) Renders() bool {
	return len(t.Secrets) > 0 || len(t.Templates) > 0 ||
		slices.ContainsFunc(t.Identities, func(id Identity) bool { return id.Env || id.File })
}

// Identity is the task's identity block named name, and whether it declares
// one.
func (t *Task) Identity(name string) (*Identity, bool) {
	i := slices.IndexFunc(t.Identities, func(id Identity) bool { return id.Name == name })
	if i < 0 {
		return nil, false
	}

	return &t.Identities[i], true
}

// MetaEnv is the variable a metadata key reaches a task as: MetaEnvPrefix and
// the key upper-cased, anything outside [A-Z0-9_] replaced, so any key is a
// valid name. Keys differing only there collide, which jobspec refuses.
func MetaEnv(key string) string {
	return MetaEnvPrefix + strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z':
			return r - 'a' + 'A'
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_':
			return r
		default:
			return '_'
		}
	}, key)
}

// CheckReferences evaluates the task's config and env attributes, and its
// secrets' env, against Vars, so a misspelled ${meta.key}, or a key a fetched
// secret lacks, fails here rather than leaving a value unset when a provider
// or a job plugin reads it.
func (t *Task) CheckReferences() hcl.Diagnostics {
	var diags hcl.Diagnostics

	if block := t.Config; block != nil && block.Body != nil {
		// Nested config blocks are reported when the job is read
		if attrs, attrDiags := block.Body.JustAttributes(); !attrDiags.HasErrors() {
			for _, attr := range attrs {
				if _, valueDiags := attr.Expr.Value(t.Vars); valueDiags.HasErrors() {
					diags = append(diags, valueDiags...)
				}
			}
		}
	}

	envs := []*RawBlock{t.Env}
	for i := range t.Secrets {
		envs = append(envs, t.Secrets[i].Env)
	}

	// Read as providers and plugins read it, so a non-string value fails here, not at run
	for _, env := range envs {
		if _, envDiags := env.Attributes(t.Vars); envDiags.HasErrors() {
			diags = append(diags, envDiags...)
		}
	}

	return diags
}

// ConfigImage is the driver config key naming a container image. It is the one
// config key admission reads, because a provider can run containers without
// running anyone's container.
const ConfigImage = "image"

// Image returns the container image the config names, evaluated against Vars
// since it may reference job metadata. The rest of the block is the driver's.
func (t *Task) Image() (string, hcl.Diagnostics) {
	if t.Config == nil || t.Config.Body == nil {
		return "", nil
	}

	content, _, diags := t.Config.Body.PartialContent(&hcl.BodySchema{
		Attributes: []hcl.AttributeSchema{{Name: ConfigImage}},
	})

	attr, ok := content.Attributes[ConfigImage]
	if !ok {
		return "", diags
	}

	value, valueDiags := attr.Expr.Value(t.Vars)
	diags = append(diags, valueDiags...)

	if value.IsNull() || !value.IsKnown() {
		return "", diags
	}

	str, err := convert.Convert(value, cty.String)
	if err != nil {
		return "", append(diags, &hcl.Diagnostic{
			Severity: hcl.DiagError,
			Summary:  "Invalid image",
			Detail:   fmt.Sprintf("The %s must be a string: %s.", ConfigImage, err),
			Subject:  attr.Expr.Range().Ptr(),
		})
	}

	return str.AsString(), diags
}

// ConfigString reads one string attribute of the driver config against the
// task's Vars, reporting false when it is absent or not a string.
func (t *Task) ConfigString(name string) (string, bool) {
	value, ok := t.configValue(name, cty.String)
	if !ok {
		return "", false
	}

	return value.AsString(), true
}

// ConfigStrings reads a list-of-strings config attribute such as args, keeping
// an argument with a space whole; false when absent, empty, or mistyped.
func (t *Task) ConfigStrings(name string) ([]string, bool) {
	value, ok := t.configValue(name, cty.List(cty.String))
	if !ok {
		return nil, false
	}

	var out []string

	for it := value.ElementIterator(); it.Next(); {
		_, element := it.Element()
		out = append(out, element.AsString())
	}

	return out, len(out) > 0
}

// configValue evaluates one driver config attribute and converts it to want,
// ignoring nested blocks and fields meant for another driver.
func (t *Task) configValue(name string, want cty.Type) (cty.Value, bool) {
	if t.Config == nil || t.Config.Body == nil {
		return cty.NilVal, false
	}

	content, _, _ := t.Config.Body.PartialContent(&hcl.BodySchema{
		Attributes: []hcl.AttributeSchema{{Name: name}},
	})

	attr, ok := content.Attributes[name]
	if !ok {
		return cty.NilVal, false
	}

	value, diags := attr.Expr.Value(t.Vars)
	if diags.HasErrors() || value.IsNull() || !value.IsKnown() {
		return cty.NilVal, false
	}

	converted, err := convert.Convert(value, want)
	if err != nil {
		return cty.NilVal, false
	}

	return converted, true
}

// -------------------------------------------------------------------------
// SCRUBBING
// -------------------------------------------------------------------------

// minScrubbed is the shortest secret value Redact replaces, since shorter ones
// would garble any message they happen to appear in.
const minScrubbed = 4

// scrubbed is an error whose text has the secret values replaced, still
// matching everything it wraps.
type scrubbed struct {
	text string
	err  error
}

// Error is the text with the values replaced.
func (s *scrubbed) Error() string { return s.text }

// Unwrap reaches the original error, so its class and sentinels still match.
func (s *scrubbed) Unwrap() error { return s.err }

// Scrub is err with the task's secret values redacted, since a platform may
// quote a request it refused, values and all. Errors without any value come
// back unchanged.
func (t *Task) Scrub(err error) error {
	if err == nil {
		return nil
	}

	text := err.Error()

	clean := Redact(text, t.secrets())
	if clean == text {
		return err
	}

	return &scrubbed{text: clean, err: err}
}

// Redact is text with each of values of at least minScrubbed characters
// replaced by Redacted, longest first, so replacing them in turn never leaves
// part of a longer one behind.
func Redact(text string, values []string) string {
	longest := slices.SortedFunc(slices.Values(values), func(a, b string) int { return cmp.Compare(len(b), len(a)) })

	for _, value := range longest {
		if len(value) >= minScrubbed {
			text = strings.ReplaceAll(text, value, Redacted)
		}
	}

	return text
}

// secrets is every value no record or message may show: the secret metadata,
// what the secrets fetched, then what the templates rendered, the files'
// contents included.
func (t *Task) secrets() []string {
	values := make([]string, 0, len(t.SecretMeta)+len(t.rendered.Env)+len(t.rendered.Files))

	for _, key := range t.SecretMeta {
		if value, ok := t.Meta[key]; ok {
			values = append(values, value)
		}
	}

	for _, value := range t.rendered.Secrets {
		values = leaves(values, value)
	}

	values = slices.AppendSeq(values, maps.Values(t.rendered.Env))

	for _, file := range t.rendered.Files {
		values = append(values, file.Content)
	}

	return values
}

// leaves appends every string and number inside v to values, as the text a
// task's environment would hold. Booleans are left out, since replacing true
// and false would garble any message.
func leaves(values []string, v cty.Value) []string {
	switch {
	case v.IsNull() || !v.IsKnown():
		return values
	case v.Type() == cty.String || v.Type() == cty.Number:
		text, _ := convert.Convert(v, cty.String)

		return append(values, text.AsString())
	case v.CanIterateElements():
		for it := v.ElementIterator(); it.Next(); {
			_, element := it.Element()
			values = leaves(values, element)
		}
	}

	return values
}

// -------------------------------------------------------------------------
// UNDECODED CONFIG
// -------------------------------------------------------------------------

// RawBlock is a block whose attribute names are not part of Vagabond's schema:
// the driver-shaped config block and the author-keyed meta and env blocks.
//
// They are bodies rather than maps because gohcl panics on a map field, and an
// undecoded body keeps the source ranges that let an error point at the line
// the author wrote.
type RawBlock struct {
	Body hcl.Body `hcl:",remain"`
}

// Attributes decodes the block into a string map evaluated against ctx,
// reporting each bad value against its own range. A nil block yields nothing.
func (b *RawBlock) Attributes(ctx *hcl.EvalContext) (map[string]string, hcl.Diagnostics) {
	if b == nil || b.Body == nil {
		return nil, nil
	}

	attrs, diags := b.Body.JustAttributes()
	if attrs == nil {
		return nil, diags
	}

	out := make(map[string]string, len(attrs))

	for name, attr := range attrs {
		value, valueDiags := attr.Expr.Value(ctx)
		diags = append(diags, valueDiags...)

		if value.IsNull() || !value.IsKnown() {
			continue
		}

		str, err := convert.Convert(value, cty.String)
		if err != nil {
			diags = append(diags, &hcl.Diagnostic{
				Severity: hcl.DiagError,
				Summary:  "Invalid value",
				Detail: fmt.Sprintf(
					"The value for %q must be a string: %s.", name, err),
				Subject: attr.Expr.Range().Ptr(),
			})

			continue
		}

		out[name] = str.AsString()
	}

	return out, diags
}

// -------------------------------------------------------------------------
// TASK BLOCKS
// -------------------------------------------------------------------------

// Source is the material a task operates on, fetched before execution begins.
//
// Ref is often a reference to job metadata supplied at submission, so one job
// definition serves every commit a CI system wants verified.
type Source struct {
	Type        string  `hcl:"type" json:"type"`
	Repository  string  `hcl:"repository" json:"repository"`
	Ref         *string `hcl:"ref,optional" json:"ref,omitempty"`
	Destination *string `hcl:"destination,optional" json:"destination,omitempty"`
}

// Resources is what a task requires, expressed as a workload requirement rather
// than any provider's sizing model.
//
// CPU is in millicores rather than MHz because a cloud sells shares of a core,
// not clock speed. Each provider plugin rounds these up to the closest
// configuration its platform offers.
type Resources struct {
	CPU    *int `hcl:"cpu,optional" json:"cpu,omitempty"`       // millicores; 1000 is one vCPU
	Memory *int `hcl:"memory,optional" json:"memory,omitempty"` // MiB
}

// Network is the connectivity a task expects. Private exists so a job needing
// private access is rejected by admission with a reason naming the problem,
// and so an agent node lets only the tasks that ask reach its private
// networks.
type Network struct {
	Internet *bool `hcl:"internet,optional" json:"internet,omitempty"`
	Private  *bool `hcl:"private,optional" json:"private,omitempty"`
}

// NeedsInternet reports whether the task requires egress. Only an explicit
// true is a requirement; absent or false leaves it to the provider.
func (n *Network) NeedsInternet() bool {
	return n != nil && n.Internet != nil && *n.Internet
}

// NeedsPrivate reports whether the task requires the private networks the
// provider reaches. Only an explicit true is a requirement.
func (n *Network) NeedsPrivate() bool {
	return n != nil && n.Private != nil && *n.Private
}

// ExecutionRequirements is the environment a task must run in.
//
// Named for the requirement rather than for execution itself, because an
// Execution is a dispatched run of a task and the two would otherwise collide
// in every file that handles both.
type ExecutionRequirements struct {
	Architecture *Arch `hcl:"architecture,optional" json:"architecture,omitempty"`
	Privileged   *bool `hcl:"privileged,optional" json:"privileged,omitempty"`
}

// -------------------------------------------------------------------------
// RETRY
// -------------------------------------------------------------------------

// Retry is what to do when a task does not complete.
//
// Reroute applies only to infrastructure failures, where no verdict was reached
// and another provider may produce one. A workload failure is a real answer and
// is returned unchanged however many attempts remain.
type Retry struct {
	Attempts *int     `hcl:"attempts,optional" json:"attempts,omitempty"`
	Reroute  *bool    `hcl:"reroute,optional" json:"reroute,omitempty"`
	Backoff  *Backoff `hcl:"backoff,block" json:"backoff,omitempty"`
}

// Backoff is the delay between retry attempts.
type Backoff struct {
	Initial *Duration `hcl:"initial,optional" json:"initial,omitempty"`
	Max     *Duration `hcl:"max,optional" json:"max,omitempty"`
}
