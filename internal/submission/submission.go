// -------------------------------------------------------------------------------
// Job Plugins
//
// Author: Alex Freidah
//
// Every plugin taking the mutate hook, in order, each sent the job as the one
// before it left it, then every plugin taking the validate hook on the final
// job, all of them asked so a refusal lists every reason. A plugin that gets
// no usable answer fails the submission unless its policy skips it; a refusal,
// and a change that renames the job or does not load, always fail it.
// -------------------------------------------------------------------------------

package submission

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/hashicorp/hcl/v2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/afreidah/vagabond/internal/config"
	"github.com/afreidah/vagabond/internal/hclx"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/jobs"
	"github.com/afreidah/vagabond/internal/ptr"
	"github.com/afreidah/vagabond/internal/telemetry"
	"github.com/afreidah/vagabond/internal/tlsconfig"
	jobpluginv1 "github.com/afreidah/vagabond/jobplugin/v1"
)

// -------------------------------------------------------------------------
// CONSTANTS
// -------------------------------------------------------------------------

// Operation is what the submitter asked the server to do with a job.
type Operation = jobpluginv1.Operation

// The operations a job is submitted for. A plan is a dry run: nothing is
// registered or run.
const (
	Register = jobpluginv1.Operation_OPERATION_REGISTER
	Dispatch = jobpluginv1.Operation_OPERATION_DISPATCH
	Run      = jobpluginv1.Operation_OPERATION_RUN
	Plan     = jobpluginv1.Operation_OPERATION_PLAN
)

// The calls the server makes to a plugin, as its spans, metrics and log lines
// name them.
const (
	callDescribe = "describe"
	callMutate   = "mutate"
	callValidate = "validate"
)

// -------------------------------------------------------------------------
// TYPES
// -------------------------------------------------------------------------

// Request is how a job was submitted: the operation, the namespace it goes
// to, and who submitted it, their token's name or else their client
// certificate's, empty when the server knows neither. Registered is set for a
// job loaded from its registered version, which already carries the changes
// its plugins made when it was registered.
type Request struct {
	Operation  Operation
	Namespace  string
	Caller     string
	Registered bool
}

// Result is a submitted job as the plugins left it, the patches that changed
// it, in order, and the warnings the submitter is shown.
type Result struct {
	Job      *job.Job
	Patches  []jobs.Patch
	Warnings []string
}

// Plugins is the job plugins the configuration declares, in order.
type Plugins struct {
	plugins []*plugin
	tel     *telemetry.Telemetry
}

// plugin is one declared plugin, the connection that calls it, and what it
// said it takes when it last described itself, nil until it describes itself
// on its current connection.
type plugin struct {
	*config.JobPluginBlock

	conn   *grpc.ClientConn
	client jobpluginv1.JobPluginClient
	stop   context.CancelFunc

	mu        sync.Mutex
	described *jobpluginv1.DescribeResponse
}

// -------------------------------------------------------------------------
// CONSTRUCTOR
// -------------------------------------------------------------------------

// New connects to the plugins blocks declare, lazily, and returns the Pairs
// that reload their certificates. Close ends the connections.
func New(blocks []config.JobPluginBlock, tel *telemetry.Telemetry) (*Plugins, []*tlsconfig.Pair, error) {
	p := &Plugins{tel: tel.Named("submission")}

	var pairs []*tlsconfig.Pair

	for i := range blocks {
		k, pair, err := dial(&blocks[i], p.tel)
		if err != nil {
			_ = p.Close()

			return nil, nil, err
		}

		p.plugins = append(p.plugins, k)

		if pair != nil {
			pairs = append(pairs, pair)
		}
	}

	return p, pairs, nil
}

// dial makes the connection to the plugin block declares, over mutual TLS
// with its tls block, or in plain text without one, which validation allows
// only on loopback. The connection is made at the first call, and its
// watcher runs until the plugin is closed.
func dial(block *config.JobPluginBlock, tel *telemetry.Telemetry) (*plugin, *tlsconfig.Pair, error) {
	var (
		creds = insecure.NewCredentials()
		pair  *tlsconfig.Pair
	)

	if t := block.TLS; t != nil {
		cfg, loaded, err := tlsconfig.Client(t.CA, t.Cert, t.Key, "")
		if err != nil {
			return nil, nil, fmt.Errorf("job plugin %q tls: %w", block.Name, err)
		}

		creds, pair = credentials.NewTLS(cfg), loaded
	}

	conn, err := grpc.NewClient(block.Address, grpc.WithTransportCredentials(creds), tel.GRPCClient())
	if err != nil {
		return nil, nil, fmt.Errorf("job plugin %q: %w", block.Name, err)
	}

	ctx, stop := context.WithCancel(context.Background())
	k := &plugin{JobPluginBlock: block, conn: conn, client: jobpluginv1.NewJobPluginClient(conn), stop: stop}

	go k.watch(ctx)

	return k, pair, nil
}

// watch forgets what the plugin said it takes whenever its connection ends,
// so the next call asks again, perhaps of a plugin restarted with other
// hooks, on the connection that call makes. It returns when ctx ends.
func (k *plugin) watch(ctx context.Context) {
	for state := k.conn.GetState(); k.conn.WaitForStateChange(ctx, state); state = k.conn.GetState() {
		if state == connectivity.Ready {
			k.mu.Lock()
			k.described = nil
			k.mu.Unlock()
		}
	}
}

// Close ends every plugin's connection and its watcher. A nil p has none.
func (p *Plugins) Close() error {
	if p == nil {
		return nil
	}

	var errs []error

	for _, k := range p.plugins {
		k.stop()
		errs = append(errs, k.conn.Close())
	}

	return errors.Join(errs...)
}

// -------------------------------------------------------------------------
// SUBMITTING
// -------------------------------------------------------------------------

// Submit passes j, submitted as req says, through every plugin taking the
// mutate hook and then every plugin taking the validate hook, leaving out
// those that skip req's namespace. What the plugins refuse, and a change that
// does not load, come back as diagnostics; a plugin that got no usable answer
// under the fail policy, as an error. A nil p has no plugins.
func (p *Plugins) Submit(ctx context.Context, req Request, j *job.Job) (*Result, hcl.Diagnostics, error) {
	res := &Result{Job: j}

	plugins := p.applying(req.Namespace)
	if len(plugins) == 0 {
		return res, nil, nil
	}

	doc, diags := jobs.DocumentOf(j)
	if diags.HasErrors() {
		return nil, diags, nil
	}

	if mutates(req, j) {
		var err error
		if doc, diags, err = p.mutate(ctx, plugins, &req, doc, res); err != nil || diags.HasErrors() {
			return nil, diags, err
		}
	}

	sent, err := json.Marshal(doc)
	if err != nil {
		return nil, nil, fmt.Errorf("encoding job %s: %w", j.Name, err)
	}

	if diags, err = p.validate(ctx, plugins, &req, sent, res); err != nil || diags.HasErrors() {
		return nil, diags, err
	}

	return res, nil, nil
}

// applying is every plugin that does not skip namespace, in order.
func (p *Plugins) applying(namespace string) []*plugin {
	if p == nil {
		return nil
	}

	var plugins []*plugin

	for _, k := range p.plugins {
		if !slices.Contains(k.SkipNamespaces, namespace) {
			plugins = append(plugins, k)
		}
	}

	return plugins
}

// mutates reports whether j, submitted as req says, is sent to the mutate
// hook. A job is changed once, when it is registered, and its version keeps
// the change; a job taking metadata at dispatch is changed at each dispatch
// instead, since only then does it hold its final values.
func mutates(req Request, j *job.Job) bool {
	if j.Parameterized != nil {
		return req.Operation != Register
	}

	return !req.Registered
}

// mutate sends doc to every plugin taking the mutate hook for req's operation,
// in order, each sent the job as the one before it left it, and returns the
// job as the last left it, with res holding the loaded job and the patches.
func (p *Plugins) mutate(
	ctx context.Context, plugins []*plugin, req *Request, doc *jobs.Document, res *Result,
) (*jobs.Document, hcl.Diagnostics, error) {
	for _, k := range plugins {
		m, err := p.change(ctx, k, req, doc, res)
		if err != nil {
			return nil, nil, err
		}

		if m == nil {
			continue
		}

		if m.doc.Name != doc.Name || ptr.Deref(m.doc.Namespace) != ptr.Deref(doc.Namespace) {
			return nil, hcl.Diagnostics{hclx.Error(fmt.Sprintf("Job plugin %q moved the job", k.Name),
				"A job plugin may change a job, but not its name or its namespace.")}, nil
		}

		parsed, diags := m.doc.Load(fmt.Sprintf("job plugin %q", k.Name))
		if diags.HasErrors() {
			for _, d := range diags {
				d.Summary = fmt.Sprintf("Job plugin %q changed the job: %s", k.Name, d.Summary)
			}

			return nil, diags, nil
		}

		doc, res.Job, res.Patches = m.doc, &parsed.Spec.Jobs[0], append(res.Patches, m.patch)
	}

	return doc, nil, nil
}

// mutation is one plugin's change: its patch, and the job with it applied.
type mutation struct {
	patch jobs.Patch
	doc   *jobs.Document
}

// change asks k for its change to doc when k takes the mutate hook for req's
// operation, and returns it, nil when k changed nothing, was skipped, or does
// not take the hook. An answer that is not a patch, or one that does not
// apply to doc, is a call that got no usable answer.
func (p *Plugins) change(
	ctx context.Context, k *plugin, req *Request, doc *jobs.Document, res *Result,
) (*mutation, error) {
	takes, err := p.takes(ctx, k, jobpluginv1.Hook_HOOK_MUTATE, req, res)
	if !takes || err != nil {
		return nil, err
	}

	sent, err := json.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("encoding job %s: %w", doc.Name, err)
	}

	var warned []string

	m, err := call(ctx, p, k, callMutate, func(ctx context.Context) (*mutation, error) {
		answer, err := k.client.Mutate(ctx, hookRequest(req, sent))
		if err != nil {
			return nil, err
		}

		warned = answer.GetWarnings()

		return applied(k.Name, doc, answer.GetPatch())
	})

	res.Warnings = append(res.Warnings, warnings(k, warned)...)

	if err != nil {
		return nil, p.failed(ctx, k, callMutate, err, res)
	}

	return m, nil
}

// applied is plugin's patch ops and doc with it applied, nil for an empty
// patch.
func applied(plugin string, doc *jobs.Document, ops []byte) (*mutation, error) {
	if len(ops) == 0 {
		return nil, nil
	}

	patch, err := jobs.NewPatch(plugin, ops)
	if err != nil || string(patch.Ops) == "[]" {
		return nil, err
	}

	changed, err := doc.Apply(patch)
	if err != nil {
		return nil, err
	}

	return &mutation{patch: patch, doc: changed}, nil
}

// validate sends the job encoded as sent to every plugin taking the validate
// hook for req's operation, and returns what they refuse it for, each under
// its plugin's name. Every plugin is asked, so a refusal lists every reason.
func (p *Plugins) validate(
	ctx context.Context, plugins []*plugin, req *Request, sent []byte, res *Result,
) (hcl.Diagnostics, error) {
	var (
		diags hcl.Diagnostics
		errs  []error
	)

	for _, k := range plugins {
		violations, err := p.violations(ctx, k, req, sent, res)
		diags = append(diags, violations...)
		errs = append(errs, err)
	}

	return diags, errors.Join(errs...)
}

// violations asks k what it refuses the job encoded as sent for, when k takes
// the validate hook for req's operation, logging and counting a refusal.
func (p *Plugins) violations(
	ctx context.Context, k *plugin, req *Request, sent []byte, res *Result,
) (hcl.Diagnostics, error) {
	takes, err := p.takes(ctx, k, jobpluginv1.Hook_HOOK_VALIDATE, req, res)
	if !takes || err != nil {
		return nil, err
	}

	answer, err := call(ctx, p, k, callValidate, func(ctx context.Context) (*jobpluginv1.ValidateResponse, error) {
		return k.client.Validate(ctx, hookRequest(req, sent))
	})
	if err != nil {
		return nil, p.failed(ctx, k, callValidate, err, res)
	}

	res.Warnings = append(res.Warnings, warnings(k, answer.GetWarnings())...)

	var diags hcl.Diagnostics

	for _, v := range answer.GetViolations() {
		var detail string
		if v.GetCode() != "" {
			detail = fmt.Sprintf("The plugin's code for this refusal is %s.", v.GetCode())
		}

		diags = append(diags, hclx.Error(fmt.Sprintf("Refused by job plugin %q: %s", k.Name, v.GetMessage()), detail))
	}

	if len(diags) > 0 {
		p.tel.Metrics.JobPlugins.Refusals.WithLabelValues(k.Name).Inc()
		p.tel.InfoContext(ctx, "job plugin refused the job", "plugin", k.Name, "operation", req.Operation.String(),
			"namespace", req.Namespace, "job", res.Job.Name, "violations", len(diags))
	}

	return diags, nil
}

// failed is what a call to k that got no usable answer does: under the ignore
// policy k is skipped, with a warning logged and shown to the submitter, and
// otherwise the submission fails with the error.
func (p *Plugins) failed(ctx context.Context, k *plugin, name string, err error, res *Result) error {
	if !k.IgnoresFailure() {
		return fmt.Errorf("job plugin %q got no usable answer to its %s call: %w", k.Name, name, err)
	}

	p.tel.WarnContext(ctx, "job plugin skipped", "plugin", k.Name, "call", name, "error", err)
	res.Warnings = append(res.Warnings, fmt.Sprintf("Job plugin %q was skipped: its %s call got no usable "+
		"answer: %s", k.Name, name, err))

	return nil
}

// -------------------------------------------------------------------------
// DESCRIBING
// -------------------------------------------------------------------------

// takes reports whether k takes hook for req's operation: hook among its
// hooks, and the operation among its operations or none listed. A plugin
// that does not describe itself is failed as its policy says.
func (p *Plugins) takes(ctx context.Context, k *plugin, hook jobpluginv1.Hook, req *Request, res *Result) (bool, error) {
	d, err := p.describe(ctx, k)
	if err != nil {
		return false, p.failed(ctx, k, callDescribe, err, res)
	}

	ops := d.GetOperations()

	return slices.Contains(d.GetHooks(), hook) && (len(ops) == 0 || slices.Contains(ops, req.Operation)), nil
}

// describe returns what k said it takes, asking it when it has not described
// itself on its current connection, and logging what it said. A hook this
// server does not know is logged as a warning and otherwise ignored.
func (p *Plugins) describe(ctx context.Context, k *plugin) (*jobpluginv1.DescribeResponse, error) {
	k.mu.Lock()
	defer k.mu.Unlock()

	if k.described != nil {
		return k.described, nil
	}

	d, err := call(ctx, p, k, callDescribe, func(ctx context.Context) (*jobpluginv1.DescribeResponse, error) {
		return k.client.Describe(ctx, &jobpluginv1.DescribeRequest{})
	})
	if err != nil {
		return nil, err
	}

	p.tel.InfoContext(ctx, "job plugin described", "plugin", k.Name, "plugin_name", d.GetName(),
		"plugin_version", d.GetVersion(), "hooks", fmt.Sprint(d.GetHooks()), "operations", fmt.Sprint(d.GetOperations()))

	for _, hook := range d.GetHooks() {
		if hook != jobpluginv1.Hook_HOOK_MUTATE && hook != jobpluginv1.Hook_HOOK_VALIDATE {
			p.tel.WarnContext(ctx, "job plugin named a hook this server does not take", "plugin", k.Name,
				"hook", hook.String())
		}
	}

	k.described = d

	return d, nil
}

// -------------------------------------------------------------------------
// CALLS
// -------------------------------------------------------------------------

// call makes one call to k, named name, within k's timeout, under a span and
// counted.
func call[T any](ctx context.Context, p *Plugins, k *plugin, name string, fn func(context.Context) (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(ctx, k.CallTimeout())
	defer cancel()

	op := telemetry.Op{Name: "job_plugin." + name, Peer: k.Name, Record: p.record(k.Name, name)}

	return telemetry.Run(ctx, p.tel, op, fn)
}

// record counts one call named name to plugin: how long it took, and whether
// it got no usable answer.
func (p *Plugins) record(plugin, name string) func(time.Duration, error) {
	return func(took time.Duration, err error) {
		p.tel.Metrics.JobPlugins.Calls.WithLabelValues(plugin, name).Observe(took.Seconds())

		if err != nil {
			p.tel.Metrics.JobPlugins.CallErrors.WithLabelValues(plugin, name).Inc()
		}
	}
}

// hookRequest is what a hook is sent for req: the job encoded as sent.
func hookRequest(req *Request, sent []byte) *jobpluginv1.HookRequest {
	return &jobpluginv1.HookRequest{Operation: req.Operation, Namespace: req.Namespace, Caller: req.Caller, Job: sent}
}

// warnings is what k warned of, each under its name.
func warnings(k *plugin, said []string) []string {
	out := make([]string, 0, len(said))

	for _, w := range said {
		out = append(out, fmt.Sprintf("Job plugin %q: %s", k.Name, w))
	}

	return out
}
