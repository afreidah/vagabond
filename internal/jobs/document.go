// -------------------------------------------------------------------------------
// Job Documents
//
// Author: Alex Freidah
//
// A loaded job as JSON, the form a program outside Vagabond reads and changes.
// Keys are the job file's own names and values are evaluated, with metadata
// filled in and each secret standing as its own ${secret...} reference. A
// changed document goes back by being written out as a job file and loaded as
// one, so it passes every check a job file does.
// -------------------------------------------------------------------------------

package jobs

import (
	"bytes"
	"fmt"
	"maps"
	"regexp"
	"slices"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/gohcl"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/hashicorp/hcl/v2/hclwrite"
	"github.com/zclconf/go-cty/cty"
	ctyjson "github.com/zclconf/go-cty/cty/json"

	"github.com/afreidah/vagabond/internal/hclx"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/jobspec"
)

// -------------------------------------------------------------------------
// TYPES
// -------------------------------------------------------------------------

// Document is a loaded job as JSON. Meta is the metadata every task sees, the
// job's meta block with what was supplied laid over it, secret values
// included; the parameterized keys mark which are secret. The payload its
// tasks were sent travels with it outside its JSON, so no job plugin sees it.
type Document struct {
	job.Job

	Meta  map[string]string `json:"meta,omitempty"`
	Tasks []DocumentTask    `json:"task"`

	payload []byte
}

// DocumentTask is one task of a Document, its config, env and secrets' env
// evaluated.
type DocumentTask struct {
	job.Task

	Config  map[string]ctyjson.SimpleJSONValue `json:"config,omitempty"`
	Env     map[string]string                  `json:"env,omitempty"`
	Secrets []DocumentSecret                   `json:"secret,omitempty"`
}

// DocumentSecret is one secret block of a DocumentTask, its env evaluated.
type DocumentSecret struct {
	job.Secret

	Env map[string]string `json:"env,omitempty"`
}

// -------------------------------------------------------------------------
// ENCODING
// -------------------------------------------------------------------------

// DocumentOf is j as a Document. A config or env value that does not evaluate
// is an error rather than left out, since a document missing it would load as
// a different job.
func DocumentOf(j *job.Job) (*Document, hcl.Diagnostics) {
	d := &Document{Job: *j, Tasks: make([]DocumentTask, 0, len(j.Tasks))}

	var diags hcl.Diagnostics

	for i := range j.Tasks {
		t := &j.Tasks[i]

		config, configDiags := configOf(t)
		env, envDiags := t.Env.Attributes(t.Vars)
		secrets, secretDiags := secretsOf(t)
		diags = append(diags, configDiags...)
		diags = append(diags, envDiags...)
		diags = append(diags, secretDiags...)

		d.Tasks = append(d.Tasks, DocumentTask{Task: *t, Config: config, Env: env, Secrets: secrets})
	}

	// Every task sees the same metadata and payload, so the first one's are the job's
	if len(j.Tasks) > 0 {
		d.Meta = maps.Clone(j.Tasks[0].Meta)
		d.payload = j.Tasks[0].Payload
	}

	return d, diags
}

// configOf evaluates each attribute of a task's config against its Vars, any
// type a driver reads: strings, numbers, lists, objects and null.
func configOf(t *job.Task) (map[string]ctyjson.SimpleJSONValue, hcl.Diagnostics) {
	if t.Config == nil || t.Config.Body == nil {
		return nil, nil
	}

	attrs, diags := t.Config.Body.JustAttributes()
	config := make(map[string]ctyjson.SimpleJSONValue, len(attrs))

	for name, attr := range attrs {
		value, valueDiags := attr.Expr.Value(t.Vars)
		diags = append(diags, valueDiags...)

		if !valueDiags.HasErrors() {
			config[name] = ctyjson.SimpleJSONValue{Value: value}
		}
	}

	return config, diags
}

// secretsOf is each of a task's secrets with its env evaluated against the
// task's Vars, where every secret stands as its own reference.
func secretsOf(t *job.Task) ([]DocumentSecret, hcl.Diagnostics) {
	var diags hcl.Diagnostics

	secrets := make([]DocumentSecret, 0, len(t.Secrets))

	for _, s := range t.Secrets {
		env, envDiags := s.Env.Attributes(t.Vars)
		diags = append(diags, envDiags...)

		secrets = append(secrets, DocumentSecret{Secret: s, Env: env})
	}

	return secrets, diags
}

// -------------------------------------------------------------------------
// DECODING
// -------------------------------------------------------------------------

// Load writes d out as a job file and loads it as one, with Meta as the
// supplied metadata and its payload as the supplied payload, so a changed
// document passes every check a job file does. Diagnostics name filename.
func (d *Document) Load(filename string) (*jobspec.Parsed, hcl.Diagnostics) {
	block, diags := d.block()
	if diags.HasErrors() {
		return nil, diags
	}

	file := hclwrite.NewEmptyFile()
	file.Body().AppendBlock(block)

	parsed, loadDiags := Load(filename, file.Bytes(), jobspec.Input{Meta: d.Meta, Payload: d.payload})

	return parsed, append(diags, loadDiags...)
}

// block is the document's job block. gohcl writes the decoded fields and skips
// the raw blocks, so the parameterized keys and each task are added here; the
// metadata goes to Load as supplied rather than as a meta block.
func (d *Document) block() (*hclwrite.Block, hcl.Diagnostics) {
	j := d.Job
	j.Meta, j.ParameterizedBlock, j.Tasks = nil, nil, nil

	block := gohcl.EncodeAsBlock(&j, "job")

	if j.Parameterized != nil {
		block.Body().AppendBlock(gohcl.EncodeAsBlock(j.Parameterized, "parameterized"))
	}

	var diags hcl.Diagnostics

	for i := range d.Tasks {
		task, taskDiags := d.Tasks[i].block()
		diags = append(diags, taskDiags...)
		block.Body().AppendBlock(task)
	}

	return block, diags
}

// block is the task's block, with its config, env and secrets written from
// the document's values.
func (t *DocumentTask) block() (*hclwrite.Block, hcl.Diagnostics) {
	task := t.Task
	task.Config, task.Env, task.Secrets = nil, nil, nil

	block := gohcl.EncodeAsBlock(&task, "task")

	diags := appendAttributes(block.Body(), t.Name, "config", t.Config,
		func(v ctyjson.SimpleJSONValue) cty.Value { return v.Value })
	diags = append(diags, appendAttributes(block.Body(), t.Name, "env", t.Env, cty.StringVal)...)

	for i := range t.Secrets {
		s := t.Secrets[i].Secret
		s.Env = nil

		secret := block.Body().AppendBlock(gohcl.EncodeAsBlock(&s, "secret"))
		diags = append(diags, appendAttributes(secret.Body(), t.Name, "env", t.Secrets[i].Env, cty.StringVal)...)
	}

	return block, diags
}

// appendAttributes appends a block named kind holding attrs in name order,
// none when attrs is empty. A name HCL cannot hold as an attribute is an
// error, so no key can change the structure of the file it is written into.
func appendAttributes[V any](
	body *hclwrite.Body, task, kind string, attrs map[string]V, value func(V) cty.Value,
) hcl.Diagnostics {
	if len(attrs) == 0 {
		return nil
	}

	var diags hcl.Diagnostics

	raw := body.AppendNewBlock(kind, nil).Body()

	for _, name := range slices.Sorted(maps.Keys(attrs)) {
		if !hclsyntax.ValidIdentifier(name) {
			diags = append(diags, hclx.Error(fmt.Sprintf("Invalid %s key in task %q", kind, task),
				fmt.Sprintf("Key %q is not an attribute name. Use letters, digits, underscores and dashes, "+
					"starting with a letter.", name)))

			continue
		}

		raw.SetAttributeRaw(name, referencing(value(attrs[name])))
	}

	return diags
}

// escapedSecret is a ${secret...} reference as hclwrite writes it inside a
// quoted string: escaped, so it would read back as text.
var escapedSecret = regexp.MustCompile(`\$\$\{` + job.SecretVar + `\.[^}]*\}`)

// referencing writes v as HCL with each ${secret...} reference in it read back
// as a reference, since a document holds a secret as its own reference until
// a submit fetches it.
func referencing(v cty.Value) hclwrite.Tokens {
	src := escapedSecret.ReplaceAllFunc(hclwrite.TokensForValue(v).Bytes(), func(ref []byte) []byte {
		return bytes.ReplaceAll(ref[1:], []byte(`\"`), []byte(`"`))
	})

	return hclwrite.Tokens{{Type: hclsyntax.TokenIdent, Bytes: src}}
}
