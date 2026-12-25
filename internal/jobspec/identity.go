// -------------------------------------------------------------------------------
// Identity Validation
//
// Author: Alex Freidah
//
// Rules for a task's identity blocks: each names who its token is for, lives
// no longer than a signing key stays published, and reaches the task somehow.
// The token is signed at submit, so nothing here needs the server.
// -------------------------------------------------------------------------------

package jobspec

import (
	"fmt"
	"regexp"
	"slices"

	"github.com/hashicorp/hcl/v2"

	"github.com/afreidah/vagabond/internal/job"
)

// identityName is what an identity may be called: letters, digits and
// underscores, since the name becomes part of an environment variable's name.
var identityName = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

// validateIdentities checks each of the task's identity blocks, and that no
// two share a name.
func validateIdentities(jobName string, task *job.Task) hcl.Diagnostics {
	var diags hcl.Diagnostics

	seen := make(map[string]bool, len(task.Identities))

	for i := range task.Identities {
		id := &task.Identities[i]

		if seen[id.Name] {
			diags = append(diags, taskError(jobName, task, "Duplicate identity name",
				fmt.Sprintf("Two identities are named %q. The name picks the variable and file a token "+
					"is handed over in, so each must differ.", id.Name)))
		}

		seen[id.Name] = true

		diags = append(diags, validateIdentity(jobName, task, id)...)
	}

	return diags
}

// validateIdentity checks one identity: a name that makes a valid variable, at
// least one audience, a ttl within job.MaxIdentityTTL, somewhere for the token
// to go, and a file no template writes too. vault_default needs nowhere to go
// in a task with a vault block, since the server logs in to Vault with it.
func validateIdentity(jobName string, task *job.Task, id *job.Identity) hcl.Diagnostics {
	var diags hcl.Diagnostics

	if !identityName.MatchString(id.Name) {
		diags = append(diags, taskError(jobName, task, "Invalid identity name",
			fmt.Sprintf("An identity is named %q. Use letters, digits and underscores, as aws, since the "+
				"token is handed over as VAGABOND_TOKEN_<name>.", id.Name)))
	}

	if len(id.Aud) == 0 {
		diags = append(diags, taskError(jobName, task, "Identity without an audience",
			fmt.Sprintf("Identity %q sets aud to an empty list. Name who the token is for, as "+
				"aud = [\"sts.amazonaws.com\"]; whoever checks the token refuses one meant for someone else.", id.Name)))
	}

	if _, ok := id.Lifetime(); !ok {
		diags = append(diags, taskError(jobName, task, "Invalid identity ttl",
			fmt.Sprintf("Identity %q sets ttl to %q. Write a duration above zero and at most %s, as 1h.",
				id.Name, *id.TTL, job.FromDuration(job.MaxIdentityTTL))))
	}

	if !id.Env && !id.File && (id.Name != job.VaultIdentity || task.Vault == nil) {
		diags = append(diags, taskError(jobName, task, "Identity handed over nowhere",
			fmt.Sprintf("Identity %q sets neither env = true nor file = true, so its token reaches nothing. "+
				"Set one, or remove the block.", id.Name)))
	}

	// A template writing the token's file would replace it, or be replaced
	n := slices.IndexFunc(task.Templates, func(t job.Template) bool {
		file, _ := t.Path()

		return file == id.Path()
	})

	if id.File && n >= 0 {
		diags = append(diags, taskError(jobName, task, "Template writes an identity's file",
			fmt.Sprintf("Template %d writes %s, where identity %q hands over its token. Write the template "+
				"somewhere else.", n+1, id.Path(), id.Name)))
	}

	return diags
}
