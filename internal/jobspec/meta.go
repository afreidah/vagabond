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
	"github.com/zclconf/go-cty/cty"

	"github.com/afreidah/vagabond/internal/hclx"
	"github.com/afreidah/vagabond/internal/job"
)

// -------------------------------------------------------------------------
// CONSTANTS
// -------------------------------------------------------------------------

// MetaNamespace is the accessor a job file uses to reach its metadata, as in
// meta.version, named to match parameterized.meta_required.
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

// The schemas that reach each job's parameterized lists, without decoding
// anything that could reference a value.
var (
	jobsSchema = &hcl.BodySchema{
		Blocks: []hcl.BlockHeaderSchema{{Type: "job", LabelNames: []string{"name"}}},
	}

	jobBlocksSchema = &hcl.BodySchema{
		Blocks: []hcl.BlockHeaderSchema{{Type: "meta"}, {Type: "parameterized"}},
	}

	metaListsSchema = &hcl.BodySchema{
		Attributes: []hcl.AttributeSchema{{Name: "meta_required"}, {Name: "meta_optional"}},
	}
)

// Declaration is what a job's parameterized block says a submission may
// supply. Parameterized is false for a job with no such block, which takes no
// metadata at dispatch at all. Range is where meta_required is written, so a
// message about a missing key points at the line that asked for it. meta is
// the job's meta block, whose values stand in for keys a submission leaves out.
type Declaration struct {
	Job           string
	Parameterized bool
	Required      []string
	Optional      []string
	Range         hcl.Range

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

// declaration reads one job block's name, meta block and parameterized lists.
// A job with no parameterized block declares nothing.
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

	params := content.Blocks.OfType("parameterized")
	if len(params) == 0 {
		return d, diags
	}

	d.Parameterized = true

	attrs, _, attrDiags := params[0].Body.PartialContent(metaListsSchema)
	diags = append(diags, attrDiags...)

	if attrs == nil {
		return d, diags
	}

	if attr, ok := attrs.Attributes["meta_required"]; ok {
		d.Required, d.Range = stringList(attr, &diags), attr.Range
	}

	if attr, ok := attrs.Attributes["meta_optional"]; ok {
		d.Optional = stringList(attr, &diags)
	}

	return d, diags
}

// stringList evaluates a list-of-strings attribute against a nil context, since
// a declaration of the metadata a job needs cannot itself depend on metadata.
func stringList(attr *hcl.Attribute, diags *hcl.Diagnostics) []string {
	value, valueDiags := attr.Expr.Value(nil)
	*diags = append(*diags, valueDiags...)

	if value.IsNull() || !value.IsKnown() || !value.CanIterateElements() {
		return nil
	}

	var keys []string

	for iter := value.ElementIterator(); iter.Next(); {
		_, element := iter.Element()

		if element.Type() != cty.String || element.IsNull() {
			*diags = append(*diags, &hcl.Diagnostic{
				Severity: hcl.DiagError,
				Summary:  "Invalid metadata key",
				Detail:   fmt.Sprintf("Every entry in %s must be a string.", attr.Name),
				Subject:  attr.Expr.Range().Ptr(),
			})

			continue
		}

		keys = append(keys, element.AsString())
	}

	return keys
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
	refs := make(map[string]string, len(d.Required)+len(d.Optional))

	for _, key := range append(append([]string(nil), d.Required...), d.Optional...) {
		refs[key] = "${" + MetaNamespace + "." + key + "}"
	}

	return refs
}

// CheckDispatch refuses metadata a dispatch may not supply: any for a job not
// parameterized, keys in neither list, and missing required keys.
func (d *Declaration) CheckDispatch(supplied map[string]string) error {
	if !d.Parameterized {
		if len(supplied) > 0 {
			return fmt.Errorf("job %q is not parameterized, so dispatch takes no metadata", d.Job)
		}

		return nil
	}

	var unpermitted []string

	for key := range supplied {
		if !slices.Contains(d.Required, key) && !slices.Contains(d.Optional, key) {
			unpermitted = append(unpermitted, key)
		}
	}

	if len(unpermitted) > 0 {
		slices.Sort(unpermitted)

		return fmt.Errorf("job %q does not declare metadata %s; declare it in meta_required or meta_optional",
			d.Job, hclx.Join(unpermitted))
	}

	if missing := missingKeys(d.Required, supplied); len(missing) > 0 {
		return fmt.Errorf("job %q requires metadata that was not supplied: %s",
			d.Job, hclx.Join(missing))
	}

	return nil
}

// checkRequired reports metadata each job declared that the caller did not
// supply, at the line declaring it, so a submission fails before any provider
// is contacted.
func checkRequired(decls []Declaration, supplied map[string]string) hcl.Diagnostics {
	var diags hcl.Diagnostics

	for i := range decls {
		d := &decls[i]

		if missing := missingKeys(d.Required, supplied); len(missing) > 0 {
			diags = append(diags, &hcl.Diagnostic{
				Severity: hcl.DiagError,
				Summary:  fmt.Sprintf("Unset metadata for job %q", d.Job),
				Detail: fmt.Sprintf("This job requires metadata that was not supplied: %s. "+
					"Pass each one with -meta <key>=<value>.", hclx.Join(missing)),
				Subject: d.Range.Ptr(),
			})
		}
	}

	return diags
}

// missingKeys returns the required keys absent from supplied, in declaration
// order so that an author reading the message sees them as they wrote them.
func missingKeys(required []string, supplied map[string]string) []string {
	var missing []string

	for _, key := range required {
		if _, ok := supplied[key]; !ok {
			missing = append(missing, key)
		}
	}

	return missing
}
