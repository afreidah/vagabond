// -------------------------------------------------------------------------------
// Job Patches
//
// Author: Alex Freidah
//
// A change to a job as an RFC 6902 JSON patch against its Document, the form a
// job plugin answers its mutate hook with. A registered version keeps the
// patches its plugins made, and each launch applies them after parsing the
// source, so the source stays as it was sent.
// -------------------------------------------------------------------------------

package jobs

import (
	"bytes"
	"encoding/json"
	"fmt"

	jsonpatch "github.com/evanphx/json-patch/v5"
	"github.com/hashicorp/hcl/v2"

	"github.com/afreidah/vagabond/internal/hclx"
	"github.com/afreidah/vagabond/internal/job"
)

// maxCopyGrowth is how many bytes a patch's copy operations may add to a job
// in all, so a short patch cannot copy a job into something huge.
const maxCopyGrowth = 1 << 20

// Patch is one job plugin's change to a job: Ops, an RFC 6902 JSON patch
// against the job's Document, encoded compactly with sorted keys.
type Patch struct {
	Plugin string          `json:"plugin"`
	Ops    json.RawMessage `json:"ops"`
}

// NewPatch is plugin's change ops, refused when it is not an RFC 6902 JSON
// patch, and encoded again compactly with sorted keys, so the same change
// always fingerprints alike however the plugin spaced or ordered it.
func NewPatch(plugin string, ops []byte) (Patch, error) {
	if _, err := jsonpatch.DecodePatch(ops); err != nil {
		return Patch{}, fmt.Errorf("the change is not an RFC 6902 JSON patch: %w", err)
	}

	decoder := json.NewDecoder(bytes.NewReader(ops))
	decoder.UseNumber()

	var decoded any
	if err := decoder.Decode(&decoded); err != nil {
		return Patch{}, fmt.Errorf("the change is not JSON: %w", err)
	}

	encoded, err := json.Marshal(decoded)
	if err != nil {
		return Patch{}, fmt.Errorf("encoding the change: %w", err)
	}

	return Patch{Plugin: plugin, Ops: encoded}, nil
}

// Apply is d with p applied. A key the job's JSON form does not have is an
// error rather than dropped, so a misspelled field never vanishes unnoticed.
func (d *Document) Apply(p Patch) (*Document, error) {
	patch, err := jsonpatch.DecodePatch(p.Ops)
	if err != nil {
		return nil, fmt.Errorf("the change is not an RFC 6902 JSON patch: %w", err)
	}

	doc, err := json.Marshal(d)
	if err != nil {
		return nil, fmt.Errorf("encoding the job: %w", err)
	}

	options := jsonpatch.NewApplyOptions()
	options.SupportNegativeIndices = false
	options.AccumulatedCopySizeLimit = maxCopyGrowth

	patched, err := patch.ApplyWithOptions(doc, options)
	if err != nil {
		return nil, fmt.Errorf("the change does not apply to the job: %w", err)
	}

	decoder := json.NewDecoder(bytes.NewReader(patched))
	decoder.DisallowUnknownFields()

	// The payload is outside the JSON a change applies to
	out := Document{payload: d.payload}
	if err := decoder.Decode(&out); err != nil {
		return nil, fmt.Errorf("the changed job is not a job: %w", err)
	}

	return &out, nil
}

// Patched is j with patches applied in order and loaded again as a job file
// named filename, so the job they make passes every check a job file does. A
// patch that no longer applies is an error naming its plugin.
func Patched(filename string, j *job.Job, patches []Patch) (*job.Job, hcl.Diagnostics) {
	if len(patches) == 0 {
		return j, nil
	}

	d, diags := DocumentOf(j)
	if diags.HasErrors() {
		return nil, diags
	}

	for _, p := range patches {
		var err error
		if d, err = d.Apply(p); err != nil {
			return nil, hcl.Diagnostics{hclx.Error(fmt.Sprintf("Job plugin %q's change no longer applies", p.Plugin),
				fmt.Sprintf("The version keeps the change job plugin %q made when it was registered, and %s. "+
					"Register the job again.", p.Plugin, err))}
		}
	}

	parsed, diags := d.Load(filename)
	if diags.HasErrors() {
		return nil, diags
	}

	return &parsed.Spec.Jobs[0], nil
}
