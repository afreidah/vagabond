// -------------------------------------------------------------------------------
// Job Plugins
//
// Author: Alex Freidah
//
// The programs a submitted job passes through before the server accepts it:
// where each plugin listens, how long a call may take, whether a call that
// gets no usable answer fails the submission, the namespaces it is never asked
// about, and the TLS the server calls it with. What each plugin does comes
// from the plugin itself, not from here.
// -------------------------------------------------------------------------------

package config

import (
	"fmt"
	"net"
	"time"

	"github.com/hashicorp/hcl/v2"

	"github.com/afreidah/vagabond/internal/hclx"
	"github.com/afreidah/vagabond/internal/job"
)

// -------------------------------------------------------------------------
// CONSTANTS
// -------------------------------------------------------------------------

// DefaultPluginTimeout bounds a call to a job plugin whose timeout is unset.
const DefaultPluginTimeout = 5 * time.Second

// What a call to a job plugin that gets no usable answer does to the
// submission: fails it, the default, or skips the plugin.
const (
	FailurePolicyFail   = "fail"
	FailurePolicyIgnore = "ignore"
)

// -------------------------------------------------------------------------
// TYPES
// -------------------------------------------------------------------------

// JobPluginBlock is one job plugin, called in the order the blocks are
// declared. Address is its gRPC host and port. Timeout bounds each call,
// FailurePolicy is one of the policies above, empty meaning fail, and jobs in
// SkipNamespaces are never sent to it. TLS is the certificate the server
// presents to it and the CA its certificate must chain to.
type JobPluginBlock struct {
	Name           string        `hcl:"name,label"`
	Address        string        `hcl:"address"`
	Timeout        *job.Duration `hcl:"timeout,optional"`
	FailurePolicy  string        `hcl:"failure_policy,optional"`
	SkipNamespaces []string      `hcl:"skip_namespaces,optional"`
	TLS            *TLSBlock     `hcl:"tls,block"`
}

// -------------------------------------------------------------------------
// QUERIES
// -------------------------------------------------------------------------

// CallTimeout returns how long one call to the plugin may take, the default
// when unset; validation has proved a set one parses.
func (p *JobPluginBlock) CallTimeout() time.Duration {
	return p.Timeout.StdOr(DefaultPluginTimeout)
}

// IgnoresFailure reports whether a call that gets no usable answer skips the
// plugin rather than failing the submission.
func (p *JobPluginBlock) IgnoresFailure() bool {
	return p.FailurePolicy == FailurePolicyIgnore
}

// -------------------------------------------------------------------------
// VALIDATION
// -------------------------------------------------------------------------

// validateJobPlugins reports plugins the server could not call, and a name two
// plugins share.
func (f *File) validateJobPlugins() hcl.Diagnostics {
	diags := duplicates(f.JobPlugins, func(p *JobPluginBlock) string { return p.Name }, "Duplicate job plugin",
		"Two job plugins are named %q. The name is what logs, metrics and refusals show for a call, so it must identify one.")

	for i := range f.JobPlugins {
		diags = append(diags, f.JobPlugins[i].validate()...)
	}

	return diags
}

// validate reports one plugin the server could not call, or should not: an
// address that is not a host and port, one beyond this machine without TLS, a
// timeout that is not above zero, or an unknown failure policy.
func (p *JobPluginBlock) validate() hcl.Diagnostics {
	owner := fmt.Sprintf("Job plugin %q", p.Name)

	var diags hcl.Diagnostics

	if host, port, err := net.SplitHostPort(p.Address); err != nil || host == "" || port == "" {
		diags = append(diags, hclx.Error("Invalid job plugin address", fmt.Sprintf("%s sets address to %q. "+
			"Write the host and port the plugin listens on, such as policy.internal:8443.", owner, p.Address)))
	} else if p.TLS == nil && !Loopback(p.Address) {
		diags = append(diags, hclx.Error("Job plugin without TLS", fmt.Sprintf("%s is at %s, beyond this "+
			"machine, and has no tls block. A plugin is sent every job submitted, secrets included, so one beyond "+
			"this machine is called over mutual TLS only. Add a tls block, or run the plugin on this machine.",
			owner, p.Address)))
	}

	if policy := p.FailurePolicy; policy != "" && policy != FailurePolicyFail && policy != FailurePolicyIgnore {
		diags = append(diags, hclx.Error("Unknown failure_policy", fmt.Sprintf("%s sets failure_policy to %q. "+
			"Valid policies are %s.", owner, policy, hclx.Join([]string{FailurePolicyFail, FailurePolicyIgnore}))))
	}

	return append(diags, positiveDuration(owner, "timeout", p.Timeout, "how long each call to the plugin may take")...)
}
