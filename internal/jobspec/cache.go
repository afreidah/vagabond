// -------------------------------------------------------------------------------
// Cache Validation
//
// Author: Alex Freidah
//
// Rules for a task's cache block: a key to keep it under, and directories that
// can each be restored and packed on their own. Keys are not limited to a set
// of characters, since at register they still hold ${meta.key} text; the
// bucket escapes them instead.
// -------------------------------------------------------------------------------

package jobspec

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"

	"github.com/afreidah/vagabond/internal/job"
)

// validateCache checks the task's cache block, if it has one: a key, no empty
// restore key, which would match every cache in the namespace, valid paths,
// and no service, whose instances are stopped rather than exiting zero.
func validateCache(jobName string, task *job.Task) hcl.Diagnostics {
	c := task.Cache
	if c == nil {
		return nil
	}

	var diags hcl.Diagnostics

	if task.Service != nil {
		diags = append(diags, taskError(jobName, task, "Cache on a service",
			"A service's instances are stopped rather than exiting zero, so its cache would never be saved. "+
				"Remove the cache block."))
	}

	if strings.TrimSpace(c.Key) == "" {
		diags = append(diags, taskError(jobName, task, "Empty cache key",
			"The cache block sets key to an empty string. Name what the cache is kept under, as "+
				"key = \"go-${meta.repo}\"."))
	}

	if slices.ContainsFunc(c.RestoreKeys, func(k string) bool { return strings.TrimSpace(k) == "" }) {
		diags = append(diags, taskError(jobName, task, "Empty cache restore key",
			"A restore key is an empty string, which would restore any cache in the namespace. Name a "+
				"prefix, as \"go-${meta.repo}-\"."))
	}

	return append(diags, validateCachePaths(jobName, task, c.Paths)...)
}

// validateCachePaths checks that there is at least one path, each absolute,
// clean and below the root, and none the same as or inside another, since
// each is restored and packed as a directory of its own.
func validateCachePaths(jobName string, task *job.Task, paths []string) hcl.Diagnostics {
	if len(paths) == 0 {
		return hcl.Diagnostics{taskError(jobName, task, "Cache without paths",
			"The cache block sets paths to an empty list. Name the directories to keep, as "+
				"paths = [\"/go/pkg/mod\"].")}
	}

	var diags hcl.Diagnostics

	for i, p := range paths {
		if !path.IsAbs(p) || path.Clean(p) != p || p == "/" {
			diags = append(diags, taskError(jobName, task, "Invalid cache path",
				fmt.Sprintf("%q is not an absolute, clean path below /. Write one as /go/pkg/mod.", p)))

			continue
		}

		// Each path is compared with those before it, so a pair is reported once
		for _, q := range paths[:i] {
			if within(p, q) || within(q, p) {
				diags = append(diags, taskError(jobName, task, "Overlapping cache paths",
					fmt.Sprintf("%q and %q are the same directory or one holds the other. Keep only the "+
						"outer one.", q, p)))
			}
		}
	}

	return diags
}

// within reports whether p is the directory q or a path under it.
func within(p, q string) bool {
	return p == q || strings.HasPrefix(p, q+"/")
}
