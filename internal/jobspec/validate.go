// -------------------------------------------------------------------------------
// Semantic Validation
//
// Author: Alex Freidah
//
// Decoding proves a file has the right shape; these rules ask whether the job
// means anything, such as a backoff whose maximum is below its initial or a
// timeout of zero. A question needing a capability snapshot belongs to
// admission instead. Diagnostics carry no source range, because the rules run
// against the decoded specification, so a message names the job and task.
// -------------------------------------------------------------------------------

package jobspec

import (
	"fmt"
	"slices"
	"strings"
	"text/template"
	"time"

	"github.com/distribution/reference"
	"github.com/hashicorp/hcl/v2"

	"github.com/afreidah/vagabond/internal/hclx"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/plugin"
	"github.com/afreidah/vagabond/internal/ptr"
)

// -------------------------------------------------------------------------
// ENTRY POINT
// -------------------------------------------------------------------------

// Validate reports every rule a file breaks, collecting rather than stopping at
// the first so an author can fix a file in one pass.
func Validate(file *job.File) hcl.Diagnostics {
	if file == nil {
		return nil
	}

	var diags hcl.Diagnostics

	if len(file.Jobs) == 0 {
		return append(diags, hclx.Error("Empty specification",
			"A job file must declare a job."))
	}

	// File holds a slice so a second job is reported here, not discarded
	if len(file.Jobs) > 1 {
		diags = append(diags, hclx.Error("Too many jobs",
			fmt.Sprintf("A job file declares one job, and this one declares %d: %s.",
				len(file.Jobs), strings.Join(jobNames(file.Jobs), ", "))))
	}

	for i := range file.Jobs {
		diags = append(diags, validateJob(&file.Jobs[i])...)
	}

	return diags
}

// -------------------------------------------------------------------------
// JOBS
// -------------------------------------------------------------------------

// validateJob checks one job and everything under it.
func validateJob(j *job.Job) hcl.Diagnostics {
	var diags hcl.Diagnostics

	if strings.TrimSpace(j.Name) == "" {
		diags = append(diags, hclx.Error("Missing job name",
			"A job block must carry a name."))
	}

	if j.Namespace != nil && strings.TrimSpace(*j.Namespace) == "" {
		diags = append(diags, hclx.Error(fmt.Sprintf("Empty namespace in %q", j.Name),
			"Remove the attribute to use the default namespace."))
	}

	diags = append(diags, validateJobType(j)...)
	diags = append(diags, validateService(j)...)
	diags = append(diags, validatePeriodic(j)...)
	diags = append(diags, validateRouting(j)...)
	diags = append(diags, validateTasks(j)...)

	return diags
}

// validateJobType enforces the closed vocabulary, which decoding cannot: gohcl
// converts by reflected kind and assigns any string as written.
func validateJobType(j *job.Job) hcl.Diagnostics {
	if j.Type == nil {
		return nil
	}

	if ptr.Deref(j.Type).Valid() {
		return nil
	}

	return hcl.Diagnostics{hclx.Error(
		fmt.Sprintf("Unknown job type in %q", j.Name),
		fmt.Sprintf("Type %q is not one Vagabond implements. Valid types are %s.",
			ptr.Deref(j.Type), hclx.Join(job.Types())))}
}

// -------------------------------------------------------------------------
// PERIODIC
// -------------------------------------------------------------------------

// validatePeriodic checks that a schedule can be launched by: it has crons,
// each one parses, its time zone resolves, and the job takes no metadata.
func validatePeriodic(j *job.Job) hcl.Diagnostics {
	if j.Periodic == nil {
		return nil
	}

	var diags hcl.Diagnostics

	if len(j.Periodic.Crons) == 0 {
		diags = append(diags, hclx.Error(fmt.Sprintf("No crons in %q", j.Name),
			"A periodic block launches the job when a cron matches, so it needs at least one."))
	}

	for _, expr := range j.Periodic.Crons {
		if err := job.CheckCron(expr); err != nil {
			diags = append(diags, hclx.Error(fmt.Sprintf("Invalid cron in %q", j.Name),
				fmt.Sprintf("Vagabond cannot launch by it: %s.", err)))
		}
	}

	if _, err := j.Periodic.Location(); err != nil {
		diags = append(diags, hclx.Error(fmt.Sprintf("Invalid time zone in %q", j.Name),
			fmt.Sprintf("Vagabond cannot read it: %s. Name a zone such as Europe/Berlin, "+
				"or remove the attribute to use UTC.", err)))
	}

	// A scheduled launch has nobody to supply metadata
	if j.Parameterized != nil {
		diags = append(diags, hclx.Error(fmt.Sprintf("Periodic job %q is parameterized", j.Name),
			"A scheduled launch has no metadata to give it, so a periodic job cannot "+
				"have a parameterized block. Remove one of the two."))
	}

	return diags
}

// -------------------------------------------------------------------------
// ROUTING
// -------------------------------------------------------------------------

// validateRouting checks the provider selection policy.
func validateRouting(j *job.Job) hcl.Diagnostics {
	if j.Routing == nil {
		return nil
	}

	var diags hcl.Diagnostics

	if j.Routing.Strategy != nil && !ptr.Deref(j.Routing.Strategy).Valid() {
		diags = append(diags, hclx.Error(
			fmt.Sprintf("Unknown routing strategy in %q", j.Name),
			fmt.Sprintf("Strategy %q is not one Vagabond implements. Valid strategies are %s.",
				ptr.Deref(j.Routing.Strategy), hclx.Join(job.Strategies()))))
	}

	if j.Routing.Tiers != nil && !ptr.Deref(j.Routing.Tiers).Valid() {
		diags = append(diags, hclx.Error(
			fmt.Sprintf("Unknown tier mode in %q", j.Name),
			fmt.Sprintf("Tiers %q is not a mode Vagabond implements. Valid modes are %s.",
				ptr.Deref(j.Routing.Tiers), hclx.Join(job.TierModes()))))
	}

	for i := range j.Routing.Constraints {
		constraint := &j.Routing.Constraints[i]

		diags = append(diags, validateAttribute(j.Name, "constraint", constraint.Attribute)...)
		diags = append(diags, validateOperator(j.Name, "constraint",
			constraint.Operator, constraint.Value)...)
	}

	for i := range j.Routing.Affinities {
		affinity := &j.Routing.Affinities[i]

		diags = append(diags, validateAttribute(j.Name, "affinity", affinity.Attribute)...)
		diags = append(diags, validateOperator(j.Name, "affinity",
			affinity.Operator, affinity.Value)...)

		if affinity.Weight != nil && ptr.Deref(affinity.Weight) <= 0 {
			diags = append(diags, hclx.Error(
				fmt.Sprintf("Invalid affinity weight in %q", j.Name),
				fmt.Sprintf("Weight %d does not raise a provider's score. "+
					"Use a positive weight, or remove the affinity.",
					ptr.Deref(affinity.Weight))))
		}
	}

	return diags
}

// validateAttribute accepts a published attribute or anything under the
// unchecked provider.meta. and node.label. prefixes; others match nothing.
func validateAttribute(jobName, kind, attribute string) hcl.Diagnostics {
	if plugin.Matchable(attribute) {
		return nil
	}

	detail := fmt.Sprintf("Attribute %q is not one Vagabond publishes about a "+
		"provider. Known attributes are %s. Anything under %q or %q is an "+
		"operator's own and is not checked.",
		attribute, hclx.Join(plugin.KnownAttributes()),
		plugin.MetaPrefix, plugin.NodeLabelPrefix)

	return hcl.Diagnostics{hclx.Error(
		fmt.Sprintf("Unknown %s attribute in %q", kind, jobName), detail)}
}

// validateOperator checks the comparison and its value: a presence operator
// takes none, and every other operator needs one.
func validateOperator(jobName, kind string, op job.Operator, value string) hcl.Diagnostics {
	if !op.Valid() {
		return hcl.Diagnostics{hclx.Error(
			fmt.Sprintf("Unknown %s operator in %q", kind, jobName),
			fmt.Sprintf("Operator %q is not one Vagabond implements. "+
				"Valid operators are %s.", op, hclx.Join(job.Operators())))}
	}

	if op.Presence() && value != "" {
		return hcl.Diagnostics{hclx.Error(
			fmt.Sprintf("Unexpected %s value in %q", kind, jobName),
			fmt.Sprintf("Operator %q asks only whether the attribute is published, "+
				"so the value %q is not used. Remove it, or use a comparison.",
				op, value))}
	}

	if !op.Presence() && value == "" {
		return hcl.Diagnostics{hclx.Error(
			fmt.Sprintf("Missing %s value in %q", kind, jobName),
			fmt.Sprintf("Operator %q compares against a value, and none was given.", op))}
	}

	return nil
}

// -------------------------------------------------------------------------
// TASKS
// -------------------------------------------------------------------------

// validateTasks checks that a job has tasks, that their names are distinct, and
// then each of them.
func validateTasks(j *job.Job) hcl.Diagnostics {
	var diags hcl.Diagnostics

	if len(j.Tasks) == 0 {
		return append(diags, hclx.Error(
			fmt.Sprintf("No tasks in %q", j.Name),
			"A job must declare at least one task; there is nothing to run otherwise."))
	}

	seen := make(map[string]bool, len(j.Tasks))

	for i := range j.Tasks {
		task := &j.Tasks[i]

		if seen[task.Name] {
			diags = append(diags, hclx.Error(
				fmt.Sprintf("Duplicate task name in %q", j.Name),
				fmt.Sprintf("Two tasks are named %q. Task names identify a task "+
					"in results and logs, so they must differ.", task.Name)))
		}

		seen[task.Name] = true

		diags = append(diags, validateTask(j.Name, task)...)
	}

	return diags
}

// validateTask checks one task.
func validateTask(jobName string, task *job.Task) hcl.Diagnostics {
	var diags hcl.Diagnostics

	if strings.TrimSpace(task.Name) == "" {
		diags = append(diags, hclx.Error(
			fmt.Sprintf("Missing task name in %q", jobName),
			"A task block must carry a name."))
	}

	diags = append(diags, validateDriver(jobName, task)...)
	diags = append(diags, validateConfig(jobName, task)...)
	diags = append(diags, validateExecution(jobName, task)...)
	diags = append(diags, validateResources(jobName, task)...)
	diags = append(diags, validateTimeout(jobName, task)...)
	diags = append(diags, validateRetry(jobName, task)...)
	diags = append(diags, validateTemplates(jobName, task)...)
	diags = append(diags, validateIdentities(jobName, task)...)
	diags = append(diags, validateSecrets(jobName, task)...)
	diags = append(diags, validateCache(jobName, task)...)

	return diags
}

// stub stands in for every template function, since parsing checks only that
// a function called is named, not how it is called.
func stub(...any) any { return nil }

// stubs stands a stub in for each function names, as rendering gives them. A
// template calling one they lack fails to parse.
func stubs(names []string) template.FuncMap {
	funcs := make(template.FuncMap, len(names))
	for _, name := range names {
		funcs[name] = stub
	}

	return funcs
}

// lackable are the template functions a task may lack, each with what a
// template calling one its task lacks is told, where the detail's verbs are
// the template's number and the function's name.
var lackable = []struct{ name, summary, detail string }{
	{job.SecretFunc, "Template reads Vault without a vault block",
		"Template %d calls %s, which reads Vault, but the task has no vault block to log in with. " +
			"Add a vault block, or remove the call."},
	{job.PayloadFunc, "Template reads a payload its job does not take",
		"Template %d calls %s, but the job takes no payload: it has no parameterized block, or its " +
			"parameterized block forbids one. Allow one there, or remove the call."},
}

// validateTemplates checks that each template parses with the functions its
// task allows and has one output. A vault block naming an empty role is
// refused too.
func validateTemplates(jobName string, task *job.Task) hcl.Diagnostics {
	var diags hcl.Diagnostics

	if task.Vault != nil && task.Vault.Role != nil && strings.TrimSpace(*task.Vault.Role) == "" {
		diags = append(diags, taskError(jobName, task, "Empty Vault role",
			"The vault block sets role to an empty string. Name a role, or leave role out to log in "+
				"as the auth method's default role."))
	}

	// The template that first wrote each file
	written := make(map[string]int)

	for i := range task.Templates {
		n := i + 1

		diags = append(diags, validateParse(jobName, task, n)...)
		diags = append(diags, validateOutput(jobName, task, n, written)...)
	}

	return diags
}

// validateParse checks that template n parses with the functions its task
// allows. One that parses only once a lackable function is allowed calls it
// where the task lacks it, which is said plainly rather than as a parse error.
func validateParse(jobName string, task *job.Task, n int) hcl.Diagnostics {
	tmpl := &task.Templates[n-1]
	allowed := task.TemplateFuncs()

	_, err := tmpl.Parse(n, stubs(allowed))
	if err == nil {
		return nil
	}

	for _, f := range lackable {
		if slices.Contains(allowed, f.name) {
			continue
		}

		funcs := stubs(allowed)
		funcs[f.name] = stub

		if _, lacked := tmpl.Parse(n, funcs); lacked == nil {
			return hcl.Diagnostics{taskError(jobName, task, f.summary, fmt.Sprintf(f.detail, n, f.name))}
		}
	}

	return hcl.Diagnostics{taskError(jobName, task, "Invalid template",
		fmt.Sprintf("Template %d does not parse: %s.", n, err))}
}

// validateOutput checks where template n renders: into the environment, or
// into a file under local/ or secrets/ that no earlier template in written
// writes, with octal permission bits within 0777.
func validateOutput(jobName string, task *job.Task, n int, written map[string]int) hcl.Diagnostics {
	tmpl := &task.Templates[n-1]

	switch {
	case tmpl.Env && tmpl.Destination != nil:
		return hcl.Diagnostics{taskError(jobName, task, "Template with two outputs",
			fmt.Sprintf("Template %d sets both env = true and destination. A template renders into "+
				"the environment or into a file, so set one.", n))}
	case tmpl.Env && tmpl.Perms != nil:
		return hcl.Diagnostics{taskError(jobName, task, "Template perms without a file",
			fmt.Sprintf("Template %d sets perms but renders into the environment, so it writes no file.", n))}
	case tmpl.Env:
		return nil
	case tmpl.Destination == nil:
		return hcl.Diagnostics{taskError(jobName, task, "Template without output",
			fmt.Sprintf("Template %d sets neither env = true nor destination, so it renders nowhere.", n))}
	}

	var diags hcl.Diagnostics

	file, ok := tmpl.Path()
	first, taken := written[file]

	switch {
	case !ok:
		diags = append(diags, taskError(jobName, task, "Invalid template destination",
			fmt.Sprintf("Template %d writes %q. A destination is a file under local/ or secrets/, "+
				"as secrets/app.conf, which the task sees at /secrets/app.conf.", n, *tmpl.Destination)))
	case taken:
		diags = append(diags, taskError(jobName, task, "Duplicate template destination",
			fmt.Sprintf("Templates %d and %d both write %s.", first, n, file)))
	default:
		written[file] = n
	}

	if _, ok := tmpl.Mode(); !ok {
		diags = append(diags, taskError(jobName, task, "Invalid template perms",
			fmt.Sprintf("Template %d sets perms %q. Write permission bits in octal, at most \"0777\", "+
				"as \"0600\".", n, *tmpl.Perms)))
	}

	return diags
}

// validateDriver enforces the closed driver vocabulary, for the same reason
// validateJobType does.
func validateDriver(jobName string, task *job.Task) hcl.Diagnostics {
	if task.Driver.Valid() {
		return nil
	}

	return hcl.Diagnostics{taskError(jobName, task, "Unknown driver",
		fmt.Sprintf("Driver %q is not an execution contract Vagabond implements. "+
			"Valid drivers are %s.", task.Driver, hclx.Join(job.Drivers())))}
}

// validateConfig checks what the driver contract implies, that a container
// task's config names an image, which, written out in full, is an image
// reference every node and platform could pull. One built from metadata is
// checked once resolved, by whatever pulls it; anything more is the plugin's to
// reject.
func validateConfig(jobName string, task *job.Task) hcl.Diagnostics {
	if task.Driver != job.DriverContainer {
		return nil
	}

	missing := hcl.Diagnostics{taskError(jobName, task, "Missing image",
		"A container task runs an image, so its config block must set one.")}

	if task.Config == nil || task.Config.Body == nil {
		return missing
	}

	attrs, diags := task.Config.Body.JustAttributes()
	if diags.HasErrors() {
		return diags
	}

	attr, ok := attrs[job.ConfigImage]
	if !ok {
		return missing
	}

	// Admission reads the image to pick providers, before any submit fetches a secret
	if slices.ContainsFunc(attr.Expr.Variables(), func(ref hcl.Traversal) bool { return ref.RootName() == job.SecretVar }) {
		return hcl.Diagnostics{taskError(jobName, task, "Secret in image",
			"The image reads a secret, but providers are chosen by the image before any secret is fetched. "+
				"Name the image without one.")}
	}

	// Metadata stands as its own reference until dispatch, so only a whole image can be read here.
	if len(attr.Expr.Variables()) > 0 {
		return nil
	}

	image, diags := task.Image()
	if diags.HasErrors() {
		return diags
	}

	if _, err := reference.ParseDockerRef(image); err != nil {
		return hcl.Diagnostics{taskError(jobName, task, "Invalid image",
			fmt.Sprintf("%q is not an image reference: %s.", image, err))}
	}

	return nil
}

// validateExecution checks the environment a task requires.
func validateExecution(jobName string, task *job.Task) hcl.Diagnostics {
	if task.Execution == nil || task.Execution.Architecture == nil {
		return nil
	}

	arch := ptr.Deref(task.Execution.Architecture)
	if arch.Valid() {
		return nil
	}

	return hcl.Diagnostics{taskError(jobName, task, "Unknown architecture",
		fmt.Sprintf("Architecture %q is not one Vagabond schedules against. "+
			"Valid architectures are %s.", arch, hclx.Join(job.Arches())))}
}

// validateResources checks that requested resources are positive. Zero is
// rejected, since omitting the value already means no preference.
func validateResources(jobName string, task *job.Task) hcl.Diagnostics {
	if task.Resources == nil {
		return nil
	}

	var diags hcl.Diagnostics

	if task.Resources.CPU != nil && ptr.Deref(task.Resources.CPU) <= 0 {
		diags = append(diags, taskError(jobName, task, "Invalid CPU request",
			fmt.Sprintf("CPU is %d. Request a positive number of millicores, "+
				"where 1000 is one vCPU, or omit it to state no requirement.",
				ptr.Deref(task.Resources.CPU))))
	}

	if task.Resources.Memory != nil && ptr.Deref(task.Resources.Memory) <= 0 {
		diags = append(diags, taskError(jobName, task, "Invalid memory request",
			fmt.Sprintf("Memory is %d. Request a positive number of MiB, or omit it "+
				"to state no requirement.", ptr.Deref(task.Resources.Memory))))
	}

	return diags
}

// validateTimeout checks that a declared timeout parses and is nonzero. Parsing
// happens here because gohcl leaves a Duration as the text the file carried.
func validateTimeout(jobName string, task *job.Task) hcl.Diagnostics {
	if task.Timeout == nil {
		return nil
	}

	timeout := ptr.Deref(task.Timeout)

	parsed, err := timeout.Std()
	if err != nil {
		return hcl.Diagnostics{taskError(jobName, task, "Invalid timeout", durationDetail("Timeout", timeout))}
	}

	if parsed == 0 {
		return hcl.Diagnostics{taskError(jobName, task, "Invalid timeout",
			"A timeout of zero bounds nothing. Give the task a duration, or omit "+
				"the attribute to leave it unbounded.")}
	}

	return nil
}

// -------------------------------------------------------------------------
// RETRY
// -------------------------------------------------------------------------

// validateRetry checks the retry policy and its backoff.
func validateRetry(jobName string, task *job.Task) hcl.Diagnostics {
	if task.Retry == nil {
		return nil
	}

	var diags hcl.Diagnostics

	if task.Retry.Attempts != nil && ptr.Deref(task.Retry.Attempts) < 0 {
		diags = append(diags, taskError(jobName, task, "Invalid retry attempts",
			fmt.Sprintf("Attempts is %d. Use zero to forbid retrying, or a positive "+
				"number to allow it.", ptr.Deref(task.Retry.Attempts))))
	}

	return append(diags, validateBackoff(jobName, task)...)
}

// validateBackoff checks that the delays between attempts make sense.
func validateBackoff(jobName string, task *job.Task) hcl.Diagnostics {
	backoff := task.Retry.Backoff
	if backoff == nil {
		return nil
	}

	var diags hcl.Diagnostics

	initial, initialOK := checkDuration(jobName, task, "backoff initial", backoff.Initial, &diags)
	maximum, maxOK := checkDuration(jobName, task, "backoff max", backoff.Max, &diags)

	// A maximum below the initial delay is never reached
	if initialOK && maxOK && maximum < initial {
		diags = append(diags, taskError(jobName, task, "Invalid backoff",
			fmt.Sprintf("Backoff max %q is below initial %q, so the maximum is "+
				"never reached.", ptr.Deref(backoff.Max), ptr.Deref(backoff.Initial))))
	}

	return diags
}

// -------------------------------------------------------------------------
// HELPERS
// -------------------------------------------------------------------------

// checkDuration parses an optional duration, reporting it and returning whether
// the value is usable.
func checkDuration(
	jobName string,
	task *job.Task,
	field string,
	value *job.Duration,
	diags *hcl.Diagnostics,
) (parsed int64, ok bool) {
	if value == nil {
		return 0, false
	}

	duration, err := ptr.Deref(value).Std()
	if err != nil {
		*diags = append(*diags, taskError(jobName, task, "Invalid "+field, durationDetail("Value", ptr.Deref(value))))

		return 0, false
	}

	return int64(duration), true
}

// taskError is an error diagnostic about the named task of the named job, its
// summary saying which.
func taskError(jobName string, task *job.Task, summary, detail string) *hcl.Diagnostic {
	return hclx.Error(fmt.Sprintf("%s in %q task %q", summary, jobName, task.Name), detail)
}

// durationDetail says what is wrong with a duration that did not pass, named
// as noun: one written as no duration at all, or one that is negative.
func durationDetail(noun string, value job.Duration) string {
	if d, err := time.ParseDuration(string(value)); err == nil && d < 0 {
		return fmt.Sprintf("%s %q is negative. Write a duration from now, as 15m, 90s, or 1h30m.", noun, value)
	}

	return fmt.Sprintf("%s %q is not a duration. Write one as 15m, 90s, or 1h30m.", noun, value)
}

// jobNames lists the jobs a file declares, for a message about there being too
// many of them.
func jobNames(jobs []job.Job) []string {
	names := make([]string, 0, len(jobs))
	for i := range jobs {
		names = append(names, fmt.Sprintf("%q", jobs[i].Name))
	}

	return names
}
