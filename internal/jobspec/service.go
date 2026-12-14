// -------------------------------------------------------------------------------
// Service Validation
//
// Author: Alex Freidah
//
// The rules a service job adds: one container task carrying a service block,
// none of the batch-only settings, and a block whose values the proxy and the
// providers can act on. A batch job may not carry a service block, since
// nothing would deploy it.
// -------------------------------------------------------------------------------

package jobspec

import (
	"fmt"
	"strings"

	"github.com/hashicorp/hcl/v2"

	"github.com/afreidah/vagabond/internal/hclx"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/ptr"
)

// -------------------------------------------------------------------------
// CONSTANTS
// -------------------------------------------------------------------------

// The limits of a DNS name and of one label in it.
const (
	maxHostname = 253
	maxLabel    = 63
)

// -------------------------------------------------------------------------
// SERVICE JOBS
// -------------------------------------------------------------------------

// validateService checks what the job type implies: a service job is one
// container task with a service block and nothing that bounds or repeats a
// run, and a batch job carries no service block.
func validateService(j *job.Job) hcl.Diagnostics {
	if !j.IsService() {
		return batchServices(j)
	}

	var diags hcl.Diagnostics

	if len(j.Tasks) > 1 {
		diags = append(diags, hclx.Error(fmt.Sprintf("Too many tasks in service %q", j.Name),
			fmt.Sprintf("A service job deploys one task, and this one declares %d. Write each service "+
				"as a job of its own.", len(j.Tasks))))
	}

	// Nobody is there to supply metadata or a schedule to a service
	if j.Periodic != nil {
		diags = append(diags, hclx.Error(fmt.Sprintf("Periodic service %q", j.Name),
			"A service runs until it is stopped, so it has nothing to launch on a schedule. "+
				"Remove the periodic block."))
	}

	if j.Parameterized != nil {
		diags = append(diags, hclx.Error(fmt.Sprintf("Parameterized service %q", j.Name),
			"A service is deployed, never dispatched, so nobody supplies its metadata. "+
				"Remove the parameterized block."))
	}

	for i := range j.Tasks {
		diags = append(diags, validateServiceTask(j.Name, &j.Tasks[i])...)
	}

	return diags
}

// batchServices refuses a service block in a job that is not a service, which
// would otherwise be ignored without a word.
func batchServices(j *job.Job) hcl.Diagnostics {
	var diags hcl.Diagnostics

	for i := range j.Tasks {
		if j.Tasks[i].Service != nil {
			diags = append(diags, taskError(j.Name, &j.Tasks[i], "Service block in a batch job",
				fmt.Sprintf("The task carries a service block, which only a job of type %q deploys. "+
					"Set the type, or remove the block.", job.TypeService)))
		}
	}

	return diags
}

// validateServiceTask checks a service job's task: a container driver, a
// service block, and none of the settings that only mean something for a run.
func validateServiceTask(jobName string, task *job.Task) hcl.Diagnostics {
	var diags hcl.Diagnostics

	if task.Driver != job.DriverContainer {
		diags = append(diags, taskError(jobName, task, "Unsupported service driver",
			fmt.Sprintf("A service runs a container image that listens on a port, so its driver is %q.",
				job.DriverContainer)))
	}

	if task.Timeout != nil {
		diags = append(diags, taskError(jobName, task, "Timeout on a service",
			"A service runs until it is stopped, so a timeout bounds nothing. Remove it."))
	}

	if task.Retry != nil {
		diags = append(diags, taskError(jobName, task, "Retry on a service",
			"A service has no run to retry; a request that fails before it reaches an instance "+
				"goes to the next provider on its own. Remove the retry block."))
	}

	// Templates render per submission, with an identity bound to an execution
	if task.Vault != nil || len(task.Templates) > 0 {
		diags = append(diags, taskError(jobName, task, "Templates on a service",
			"A service's task cannot read from Vault or render templates. Pass its settings "+
				"in env, and remove the vault and template blocks."))
	}

	if task.Service == nil {
		return append(diags, taskError(jobName, task, "Missing service block",
			"A service job's task says how it answers requests: at least the port its image listens on."))
	}

	return append(diags, validateServiceBlock(jobName, task)...)
}

// validateServiceBlock checks the values of a service block: a port, positive
// limits, a known access mode, a check path, and hostnames the proxy can match.
func validateServiceBlock(jobName string, task *job.Task) hcl.Diagnostics {
	var diags hcl.Diagnostics

	svc := task.Service

	if svc.Port < 1 || svc.Port > 65535 {
		diags = append(diags, taskError(jobName, task, "Invalid service port",
			fmt.Sprintf("Port %d is not a TCP port. Give the port the image listens on, 1 to 65535.", svc.Port)))
	}

	if svc.Concurrency != nil && ptr.Deref(svc.Concurrency) < 1 {
		diags = append(diags, taskError(jobName, task, "Invalid service concurrency",
			fmt.Sprintf("Concurrency %d takes no request. Give a positive number, or omit it for %d.",
				ptr.Deref(svc.Concurrency), job.DefaultConcurrency)))
	}

	if svc.MaxInstances != nil && ptr.Deref(svc.MaxInstances) < 1 {
		diags = append(diags, taskError(jobName, task, "Invalid service max_instances",
			fmt.Sprintf("max_instances %d runs nothing. Give a positive number, or omit it for %d.",
				ptr.Deref(svc.MaxInstances), job.DefaultMaxInstances)))
	}

	if svc.Access != nil && !ptr.Deref(svc.Access).Valid() {
		diags = append(diags, taskError(jobName, task, "Unknown service access",
			fmt.Sprintf("Access %q is not a mode Vagabond implements. Valid modes are %s.",
				ptr.Deref(svc.Access), hclx.Join(job.AccessModes()))))
	}

	if svc.Check != nil && !strings.HasPrefix(svc.Check.Path, "/") {
		diags = append(diags, taskError(jobName, task, "Invalid service check",
			fmt.Sprintf("Check path %q is not a path. Write one starting with /, as /healthz.", svc.Check.Path)))
	}

	return append(diags, validateHostnames(jobName, task)...)
}

// validateHostnames checks that each extra hostname is a lowercase DNS name,
// written once, so the proxy matches a request's host against it exactly.
func validateHostnames(jobName string, task *job.Task) hcl.Diagnostics {
	var diags hcl.Diagnostics

	seen := make(map[string]bool, len(task.Service.Hostnames))

	for _, name := range task.Service.Hostnames {
		switch {
		case !validHostname(name):
			diags = append(diags, taskError(jobName, task, "Invalid service hostname",
				fmt.Sprintf("%q is not a hostname. Write a lowercase DNS name, as thumbs.example.com.", name)))
		case seen[name]:
			diags = append(diags, taskError(jobName, task, "Duplicate service hostname",
				fmt.Sprintf("%q is listed twice.", name)))
		}

		seen[name] = true
	}

	return diags
}

// -------------------------------------------------------------------------
// HELPERS
// -------------------------------------------------------------------------

// validHostname reports whether name is a lowercase DNS name: dot-separated
// labels of letters, digits and inner hyphens, within DNS's length limits.
func validHostname(name string) bool {
	if name == "" || len(name) > maxHostname {
		return false
	}

	for label := range strings.SplitSeq(name, ".") {
		if label == "" || len(label) > maxLabel || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}

		for _, r := range label {
			if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
				return false
			}
		}
	}

	return true
}
