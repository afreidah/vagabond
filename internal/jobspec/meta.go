// -------------------------------------------------------------------------------
// Job Metadata
//
// Author: Alex Freidah
//
// A job declares the metadata a submission must supply and references those
// values through the meta namespace, where its own meta block stands in for a
// key the submission leaves out; a key is a name and a value is a string. A
// reference neither gives is an error rather than a placeholder, so a job
// cannot validate and then interpolate nothing at submission.
// -------------------------------------------------------------------------------

package jobspec

import (
	"fmt"
	"maps"
	"slices"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/gohcl"
	"github.com/zclconf/go-cty/cty"

	"github.com/afreidah/vagabond/internal/hclx"
	"github.com/afreidah/vagabond/internal/job"
)

// -------------------------------------------------------------------------
// CONSTANTS
// -------------------------------------------------------------------------

// MetaNamespace is the accessor a job file uses to reach its metadata, as in
// meta.version, named to match the meta blocks in parameterized.
const MetaNamespace = "meta"

// -------------------------------------------------------------------------
// EVALUATION CONTEXT
// -------------------------------------------------------------------------

// EvalContext builds the context job expressions are evaluated against. Only
// the keys in meta are registered, so any other reference fails at its range.
func EvalContext(meta map[string]string) *hcl.EvalContext {
	values := make(map[string]cty.Value, len(meta))
	for key, value := range meta {
		values[key] = cty.StringVal(value)
	}

	return &hcl.EvalContext{
		Variables: map[string]cty.Value{
			MetaNamespace: metaObject(values),
		},
	}
}

// metaObject wraps metadata as an object value, empty rather than null
// so a bad reference fails naming the missing key rather than nullness.
func metaObject(values map[string]cty.Value) cty.Value {
	if len(values) == 0 {
		return cty.EmptyObjectVal
	}

	return cty.ObjectVal(values)
}

// -------------------------------------------------------------------------
// DECLARED METADATA
// -------------------------------------------------------------------------

// The schemas that reach each job's parameterized block, without decoding
// anything that could reference a value.
var (
	jobsSchema = &hcl.BodySchema{
		Blocks: []hcl.BlockHeaderSchema{{Type: "job", LabelNames: []string{"name"}}},
	}

	jobBlocksSchema = &hcl.BodySchema{
		Blocks: []hcl.BlockHeaderSchema{{Type: "meta"}, {Type: "parameterized"}},
	}
)

// Declaration is what a job's parameterized block says a submission may
// supply. Keys is nil for a job with no such block, which takes no metadata
// at dispatch at all. meta is the job's meta block, whose values stand in for
// keys a submission leaves out.
type Declaration struct {
	Job  string
	Keys *job.Parameterized

	meta *job.RawBlock
}

// Declared reads the first job's declaration from source, before anything is
// evaluated.
func Declared(filename string, source []byte) (Declaration, hcl.Diagnostics) {
	file, diags := parseSource(Config{Filename: filename, Source: source})
	if file == nil {
		return Declaration{}, diags
	}

	decls, declDiags := declarations(file.Body)
	diags = append(diags, declDiags...)

	if len(decls) == 0 {
		return Declaration{}, diags
	}

	return decls[0], diags
}

// declarations reads what every job in body declares, in file order so a
// report about them follows the file.
func declarations(body hcl.Body) ([]Declaration, hcl.Diagnostics) {
	content, _, diags := body.PartialContent(jobsSchema)
	if content == nil {
		return nil, diags
	}

	decls := make([]Declaration, 0, len(content.Blocks))

	for _, block := range content.Blocks {
		d, blockDiags := declaration(block)
		diags = append(diags, blockDiags...)
		decls = append(decls, d)
	}

	return decls, diags
}

// declaration reads one job block's name, meta block and parameterized keys.
// The keys are decoded against a nil context, since a declaration of the
// metadata a job needs cannot itself depend on metadata.
func declaration(block *hcl.Block) (Declaration, hcl.Diagnostics) {
	var d Declaration

	if len(block.Labels) > 0 {
		d.Job = block.Labels[0]
	}

	content, _, diags := block.Body.PartialContent(jobBlocksSchema)
	if content == nil {
		return d, diags
	}

	if metas := content.Blocks.OfType("meta"); len(metas) > 0 {
		d.meta = &job.RawBlock{Body: metas[0].Body}
	}

	if params := content.Blocks.OfType("parameterized"); len(params) > 0 {
		d.Keys = new(job.Parameterized)
		diags = append(diags, gohcl.DecodeBody(params[0].Body, nil, d.Keys)...)
		diags = append(diags, duplicateKeys(d.Job, d.Keys)...)
		diags = append(diags, payloadSetting(d.Job, d.Keys)...)
	}

	return d, diags
}

// payloadSetting refuses a payload setting other than optional, required and
// forbidden, which would leave whether a run takes one to chance.
func payloadSetting(jobName string, keys *job.Parameterized) hcl.Diagnostics {
	settings := []string{job.PayloadOptional, job.PayloadRequired, job.PayloadForbidden}
	if keys.Payload == nil || slices.Contains(settings, *keys.Payload) {
		return nil
	}

	return hcl.Diagnostics{hclx.Error(fmt.Sprintf("Invalid payload setting in job %q", jobName),
		fmt.Sprintf("The parameterized block sets payload to %q. Set it to one of %s.",
			*keys.Payload, hclx.Join(settings)))}
}

// duplicateKeys refuses a key declared more than once, at each later
// declaration, since which one's settings apply would be left to chance.
func duplicateKeys(jobName string, keys *job.Parameterized) hcl.Diagnostics {
	var diags hcl.Diagnostics

	seen := make(map[string]bool, len(keys.Meta))

	for _, key := range keys.Meta {
		if seen[key.Name] {
			diags = append(diags, &hcl.Diagnostic{
				Severity: hcl.DiagError,
				Summary:  fmt.Sprintf("Duplicate metadata key in job %q", jobName),
				Detail:   fmt.Sprintf("Key %q is declared more than once. Remove one.", key.Name),
				Subject:  key.Range.Ptr(),
			})
		}

		seen[key.Name] = true
	}

	return diags
}

// -------------------------------------------------------------------------
// CHECKING SUBMISSIONS
// -------------------------------------------------------------------------

// Metadata is what the job's ${meta.key} references read and its tasks receive:
// the meta block, evaluated against supplied, with supplied laid over it.
func (d *Declaration) Metadata(supplied map[string]string) (map[string]string, hcl.Diagnostics) {
	meta, diags := d.meta.Attributes(EvalContext(supplied))
	if meta == nil {
		meta = make(map[string]string, len(supplied))
	}

	maps.Copy(meta, supplied)

	return meta, diags
}

// References binds each declared key to its own ${meta.key} text, so a job
// validates at register while an undeclared reference still fails.
func (d *Declaration) References() map[string]string {
	if d.Keys == nil {
		return map[string]string{}
	}

	refs := make(map[string]string, len(d.Keys.Meta))

	for _, key := range d.Keys.Meta {
		refs[key.Name] = "${" + MetaNamespace + "." + key.Name + "}"
	}

	return refs
}

// CheckDispatch refuses metadata a dispatch may not supply: any for a job not
// parameterized, undeclared keys, and missing required keys.
func (d *Declaration) CheckDispatch(supplied map[string]string) error {
	if d.Keys == nil {
		if len(supplied) > 0 {
			return fmt.Errorf("job %q is not parameterized, so dispatch takes no metadata", d.Job)
		}

		return nil
	}

	var undeclared []string

	for key := range supplied {
		if !d.Keys.Declares(key) {
			undeclared = append(undeclared, key)
		}
	}

	if len(undeclared) > 0 {
		slices.Sort(undeclared)

		return fmt.Errorf("job %q does not declare metadata %s; declare each in a meta block in parameterized",
			d.Job, hclx.Join(undeclared))
	}

	if missing := d.missing(supplied); len(missing) > 0 {
		return fmt.Errorf("job %q requires metadata that was not supplied: %s",
			d.Job, hclx.Join(names(missing)))
	}

	return nil
}

// checkRequired reports metadata each job requires that the caller did not
// supply, at the first missing key's declaration, so a submission fails before
// any provider is contacted.
func checkRequired(decls []Declaration, supplied map[string]string) hcl.Diagnostics {
	var diags hcl.Diagnostics

	for i := range decls {
		d := &decls[i]

		if missing := d.missing(supplied); len(missing) > 0 {
			diags = append(diags, &hcl.Diagnostic{
				Severity: hcl.DiagError,
				Summary:  fmt.Sprintf("Unset metadata for job %q", d.Job),
				Detail: fmt.Sprintf("This job requires metadata that was not supplied: %s. "+
					"Pass each one with -meta <key>=<value>.", hclx.Join(names(missing))),
				Subject: missing[0].Range.Ptr(),
			})
		}
	}

	return diags
}

// checkPayload refuses a payload larger than MaxPayload, or sent to a job that
// takes none. A required payload is checked when a run starts, since a plan
// or a validation of the job is sent none.
func checkPayload(decls []Declaration, payload []byte) hcl.Diagnostics {
	if len(payload) == 0 {
		return nil
	}

	var diags hcl.Diagnostics

	if len(payload) > job.MaxPayload {
		diags = append(diags, hclx.Error("Payload too large",
			fmt.Sprintf("The payload is %d bytes, and at most %d are accepted.", len(payload), job.MaxPayload)))
	}

	for i := range decls {
		if d := &decls[i]; !d.Keys.TakesPayload() {
			diags = append(diags, hclx.Error(fmt.Sprintf("Unexpected payload for job %q", d.Job),
				"The job takes no payload: it has no parameterized block, or its parameterized block "+
					"forbids one. Send none, or allow one there."))
		}
	}

	return diags
}

// missing returns the required keys absent from supplied, in declaration
// order so that an author reading the message sees them as they wrote them.
func (d *Declaration) missing(supplied map[string]string) []job.MetaKey {
	if d.Keys == nil {
		return nil
	}

	var missing []job.MetaKey

	for _, key := range d.Keys.Required() {
		if _, ok := supplied[key.Name]; !ok {
			missing = append(missing, key)
		}
	}

	return missing
}

// names returns the keys' names, in their order, for a message listing
// them.
func names(keys []job.MetaKey) []string {
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		out = append(out, key.Name)
	}

	return out
}
