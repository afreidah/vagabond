// -------------------------------------------------------------------------------
// Parsing
//
// Author: Alex Freidah
//
// Reads a .vagabond.hcl file into a job.File. Decoding runs through gohcl, with
// evaluation during decode against a context this package builds. A task's
// config block, whose shape depends on the driver, stays an undecoded body that
// this package checks only for what it can know.
// -------------------------------------------------------------------------------

package jobspec

import (
	"fmt"
	"maps"
	"slices"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/gohcl"
	"github.com/hashicorp/hcl/v2/hclsyntax"

	"github.com/afreidah/vagabond/internal/hclx"
	"github.com/afreidah/vagabond/internal/job"
)

// -------------------------------------------------------------------------
// TYPES
// -------------------------------------------------------------------------

// Input is what a caller supplies with a job: metadata values, and a payload
// its templates read, empty when none was sent.
type Input struct {
	Meta    map[string]string
	Payload []byte
}

// Config is everything parsing needs besides the file. Its Input is what a
// caller supplied; an absent key is the caller's concern, not the parser's.
type Config struct {
	Filename string
	Source   []byte
	Input
}

// Parsed is a decoded specification with its source, so diagnostics can be
// rendered against the original text.
type Parsed struct {
	Spec     *job.File
	Filename string
	Source   *hcl.File
}

// Files returns the source in the shape hcl's diagnostic writer expects, and is
// safe on nil because a caller rendering diagnostics often had a failed parse.
func (p *Parsed) Files() map[string]*hcl.File {
	if p == nil || p.Source == nil {
		return nil
	}

	return map[string]*hcl.File{p.Filename: p.Source}
}

// -------------------------------------------------------------------------
// PARSING
// -------------------------------------------------------------------------

// Parse decodes source into a job file, returning what it decoded alongside its
// diagnostics. Required metadata is checked first, so a missing key is named.
func Parse(cfg Config) (*Parsed, hcl.Diagnostics) {
	source, diags := parseSource(cfg)
	if source == nil {
		return nil, diags
	}

	// Returned even when decoding fails, so diagnostics render against the text
	parsed := &Parsed{Filename: sourceName(cfg), Source: source}

	decls, declDiags := declarations(source.Body)
	diags = append(diags, declDiags...)

	// Decoding would fail at every reference to a missing key, burying this one
	if missing := checkRequired(decls, cfg.Meta); missing.HasErrors() {
		return parsed, append(diags, missing...)
	}

	diags = append(diags, checkPayload(decls, cfg.Payload)...)

	// A file declares one job, which Validate enforces, so its metadata is the file's
	var decl Declaration
	if len(decls) > 0 {
		decl = decls[0]
	}

	meta, metaDiags := decl.Metadata(cfg.Meta)
	diags = append(diags, metaDiags...)
	diags = append(diags, metaCollisions(decl.Job, meta)...)

	ctx := EvalContext(meta)

	var spec job.File

	diags = append(diags, gohcl.DecodeBody(source.Body, ctx, &spec)...)
	diags = append(diags, checkConfigBlocks(&spec)...)

	// Both read the job blocks in file order, so the declarations line up
	for i := range min(len(spec.Jobs), len(decls)) {
		spec.Jobs[i].Parameterized = decls[i].Keys
	}

	diags = append(diags, bindTasks(&spec, ctx, meta, cfg.Payload)...)

	parsed.Spec = &spec

	return parsed, diags
}

// parseSource turns bytes into an hcl file.
func parseSource(cfg Config) (*hcl.File, hcl.Diagnostics) {
	return hclsyntax.ParseConfig(cfg.Source, sourceName(cfg), hcl.InitialPos)
}

// sourceName is what diagnostics call the input. A pipe has no filename, and a
// range naming the empty string reads as a bug rather than as standard input.
func sourceName(cfg Config) string {
	if cfg.Filename == "" {
		return "<stdin>"
	}

	return cfg.Filename
}

// -------------------------------------------------------------------------
// BINDING
// -------------------------------------------------------------------------

// bindTasks gives every task what its undecoded blocks are evaluated against,
// with its secrets standing as their own references, its metadata, the job's
// meta block overridden by what was supplied, which of its keys are secret,
// and the payload when its job takes one.
func bindTasks(file *job.File, ctx *hcl.EvalContext, meta map[string]string, payload []byte) hcl.Diagnostics {
	var diags hcl.Diagnostics

	for i := range file.Jobs {
		j := &file.Jobs[i]

		var secret []string
		if j.Parameterized != nil {
			secret = j.Parameterized.Secrets()
		}

		// Never nil in a job that takes one, so its templates may call payload with none sent
		var taken []byte
		if j.Parameterized.TakesPayload() {
			taken = append([]byte{}, payload...)
		}

		for k := range j.Tasks {
			task := &j.Tasks[k]

			task.Vars = ctx
			if len(task.Secrets) > 0 {
				task.Vars = job.SecretContext(ctx, secretReferences(task))
			}

			task.Meta = meta
			task.SecretMeta = secret
			task.Payload = taken

			diags = append(diags, task.CheckReferences()...)
		}
	}

	return diags
}

// metaCollisions refuses metadata keys that reach a task as the same variable,
// as build-id and build_id both do, which would leave its value to chance.
func metaCollisions(jobName string, meta map[string]string) hcl.Diagnostics {
	var diags hcl.Diagnostics

	seen := make(map[string]string, len(meta))

	for _, key := range slices.Sorted(maps.Keys(meta)) {
		name := job.MetaEnv(key)

		if other, ok := seen[name]; ok {
			diags = append(diags, hclx.Error(fmt.Sprintf("Colliding metadata in job %q", jobName),
				fmt.Sprintf("Metadata keys %q and %q both reach its tasks as %s. Rename one.", other, key, name)))

			continue
		}

		seen[name] = key
	}

	return diags
}

// -------------------------------------------------------------------------
// CONFIG BLOCKS
// -------------------------------------------------------------------------

// checkConfigBlocks rejects nested blocks inside a task's config, which every
// consumer's JustAttributes would otherwise fail on inside a provider plugin.
func checkConfigBlocks(file *job.File) hcl.Diagnostics {
	var diags hcl.Diagnostics

	for i := range file.Jobs {
		for j := range file.Jobs[i].Tasks {
			task := &file.Jobs[i].Tasks[j]
			diags = append(diags, checkTaskConfig(task)...)
		}
	}

	return diags
}

// checkTaskConfig reports any block nested inside one task's config.
func checkTaskConfig(task *job.Task) hcl.Diagnostics {
	if task.Config == nil || task.Config.Body == nil {
		return nil
	}

	body, ok := task.Config.Body.(*hclsyntax.Body)
	if !ok {
		return nil
	}

	var diags hcl.Diagnostics

	for _, block := range body.Blocks {
		diags = append(diags, &hcl.Diagnostic{
			Severity: hcl.DiagError,
			Summary:  "Blocks are not supported in config",
			Detail: fmt.Sprintf(
				"A task config block holds attributes only, and %q is a block. "+
					"Write it as an attribute instead, for example %s = { ... }.",
				block.Type, block.Type),
			Subject: block.DefRange().Ptr(),
		})
	}

	return diags
}
