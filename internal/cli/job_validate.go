// -------------------------------------------------------------------------------
// vagabond job validate
//
// Author: Alex Freidah
//
// Checks that a job file is well formed and means something, without contacting
// any provider. Validation is provider-independent by definition: whether
// anything can actually run the job is admission's question, and answering it
// needs a capability snapshot this command deliberately does not have. With
// -json it prints the job as it loaded, in the form jobs.Document defines.
// -------------------------------------------------------------------------------

package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"strings"

	"github.com/posener/complete"

	"github.com/afreidah/vagabond/internal/jobs"
	"github.com/afreidah/vagabond/internal/jobspec"
)

// JobValidateCommand implements `vagabond job validate`.
type JobValidateCommand struct {
	*Meta

	json bool
}

// Synopsis returns the one-line description shown in help listings.
func (c *JobValidateCommand) Synopsis() string {
	return "Check a job specification for errors"
}

// Help returns the full usage text.
func (c *JobValidateCommand) Help() string {
	text := `
Usage: vagabond job validate [options] <path>

  Checks whether a job file is a valid specification, reporting syntax errors
  and rule violations. Syntax problems are shown with the offending line; rule
  violations name the job and task they apply to.

  Reads from standard input when the path is "-".

  Validation never contacts a provider. Whether any provider can currently run
  the job is a separate question, answered by "vagabond job plan".

  Exits zero when the specification is valid, and non-zero otherwise.

Validate Options:

  -meta <key>=<value>
    Supply job metadata, repeatable. Values are substituted into the job before
    it is checked, so a specification that interpolates meta.version is
    validated as it would actually be submitted.

    A job declaring a required key is refused when its value is not supplied,
    rather than validating and then interpolating nothing at submission.

  -json
    Print a valid job as JSON instead of confirming it: the job file's names,
    with config, env and metadata evaluated. Secret metadata is included.
`

	return strings.TrimSpace(text)
}

// Run parses and validates the named specification, and prints it as JSON for
// -json.
func (c *JobValidateCommand) Run(args []string) int {
	paths, ok := c.parse(c.flags(), args, oneArg("<path>"), c.Help())
	if !ok {
		return ExitFailure
	}

	src, parsed, code := c.checkJob(paths[0], jobspec.Input{Meta: c.jobMeta})
	if code != ExitSuccess {
		return code
	}

	if c.json {
		return c.printDocument(src, parsed)
	}

	c.Ui.Output(fmt.Sprintf("%s is valid.", describe(paths[0])))

	return ExitSuccess
}

// printDocument writes the loaded job's JSON form to standard output,
// indented, with no HTML escaping, since a shell command's && reads better
// unescaped.
func (c *JobValidateCommand) printDocument(src []byte, parsed *jobspec.Parsed) int {
	doc, diags := jobs.DocumentOf(&parsed.Spec.Jobs[0])
	if _, code := c.checked(src, parsed, diags); code != ExitSuccess {
		return code
	}

	enc := json.NewEncoder(c.Stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)

	if err := enc.Encode(doc); err != nil {
		return c.Errorf("writing the job: %s", err)
	}

	return ExitSuccess
}

// flags registers what Run parses: -meta and -json, and no client options,
// since validating contacts nothing.
func (c *JobValidateCommand) flags() *flag.FlagSet {
	fs := c.FlagSet("job validate")
	c.metaFlag(fs)
	fs.BoolVar(&c.json, "json", false, "print the job as JSON")

	return fs
}

// AutocompleteArgs completes a job file.
func (c *JobValidateCommand) AutocompleteArgs() complete.Predictor {
	return jobFiles
}

// AutocompleteFlags completes the flags Run parses.
func (c *JobValidateCommand) AutocompleteFlags() complete.Flags {
	return completeFlags(c.flags(), nil)
}

// describe names the input for a success message, since "- is valid" reads
// oddly.
func describe(path string) string {
	if path == stdinPath {
		return "The specification"
	}

	return "Job specification " + path
}
