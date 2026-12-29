// -------------------------------------------------------------------------------
// vagabond agent
//
// Author: Alex Freidah
//
// Runs the agent on a node eligible for execution until interrupted. The same
// command runs on bare metal and in a container; what differs is only what the
// environment gives it, and a missing piece fails here, before the node
// registers, rather than at the first workload.
// -------------------------------------------------------------------------------

package cli

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/posener/complete"

	"github.com/afreidah/vagabond/internal/agent"
	"github.com/afreidah/vagabond/internal/agent/cache"
	"github.com/afreidah/vagabond/internal/agent/executor"
	"github.com/afreidah/vagabond/internal/agent/fingerprint"
	"github.com/afreidah/vagabond/internal/config"
	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/telemetry"
	"github.com/afreidah/vagabond/internal/tlsconfig"
	"github.com/afreidah/vagabond/internal/version"
)

// -------------------------------------------------------------------------
// CONSTANTS
// -------------------------------------------------------------------------

// Defaults for where the agent finds containerd and keeps workload output, and
// the containerd namespaces its containers and its microVMs' snapshots live in.
const (
	defaultContainerd    = "/run/containerd/containerd.sock"
	defaultDataDir       = "/var/lib/vagabond"
	workloadNamespace    = "vagabond"
	firecrackerNamespace = "vagabond-firecracker"
)

// -------------------------------------------------------------------------
// COMMAND
// -------------------------------------------------------------------------

// AgentCommand implements `vagabond agent`.
type AgentCommand struct {
	*Meta

	server, pool, name, socket, dataDir, cgroupParent string
	labels                                            metaFlags
	caps                                              fingerprint.Caps
	certs                                             tlsFlags
	firecracker, noUserNS, readOnlyRoot               bool
	vmm                                               executor.DaemonConfig
	maxLogMiB, cacheMaxMiB                            int
	imageRetention                                    time.Duration
	telOpts                                           telemetry.Options
	network                                           executor.NetworkConfig
	capAdd                                            []string
}

// Synopsis returns the one-line description shown in help listings.
func (c *AgentCommand) Synopsis() string {
	return "Run the agent that executes workloads on this node"
}

// Help returns the full usage text.
func (c *AgentCommand) Help() string {
	text := `
Usage: vagabond agent [options]

  Runs the agent on this node: dials the server, registers the node into a
  pool, and runs the workloads the server sends it on the node's containerd,
  and with -firecracker in Firecracker microVMs, through a vagabond-firecracker
  it starts itself, until interrupted. Workloads keep running if the agent
  stops, and it finds them again when it starts.

  Requires cgroup v2, access to containerd's socket, and permission to create
  cgroups under its own: Delegate=yes under systemd, or --cgroupns=host with
  /sys/fs/cgroup writable in a container. -firecracker also requires root,
  /dev/kvm, containerd's devmapper snapshotter, and in a container the host's
  PID namespace and /dev.

  Capacity is the smallest of the host's CPU and memory, the limits on the
  agent's cgroup, and -cpu and -memory.

Agent Options:

  -server <addr>[,<addr>...]
    The servers' agent addresses, comma-separated. The agent connects to one
    at a time, and when it loses that one, tries each in turn, starting with
    the one it last reached. A DNS name for several servers works too.
    Defaults to 127.0.0.1:4748.

  -pool <name>
    The pool the node joins. Defaults to "default".

  -name <name>
    The node's name. Defaults to the certificate's common name with TLS, and
    to the hostname without. With TLS it must match the certificate.

  -label <key>=<value>
    A label on the node, repeatable.

  -cpu <millicores>, -memory <MiB>
    Caps on what the agent may use.

  -containerd <path>
    containerd's socket. Defaults to /run/containerd/containerd.sock.

  -firecracker
    Run workloads in Firecracker microVMs as well as in containers, through a
    vagabond-firecracker the agent starts, keeping its state and jails under
    <data-dir>/firecracker. The agent stops when it exits. Off by default.

  -firecracker-uid <uid>, -firecracker-gid <gid>
    The user and group Firecracker runs as, given to nothing else on the node.
    Default 990.

  -firecracker-uplink <interface>
    The interface microVM traffic leaves through. Defaults to the default
    route's.

  -data-dir <path>
    Where workload output is kept. Defaults to /var/lib/vagabond; in a
    container it must be the same path inside and out.

  -max-log-mib <MiB>
    How much of each workload's output the node keeps, its front dropped past
    it. At least the server's max_log_mib, or the server keeps less. Default 16.

  -cache-max-mib <MiB>
    How much of the caches it restores and saves the node keeps under
    <data-dir>/caches, so the next workload restoring one skips the download.
    The least recently used copies go past it; 0 keeps only the copy last
    used. Default 5120.

  -image-retention <duration>
    How long an image no workload has used is kept before it is removed, such
    as 168h or 30m; 0 keeps every image. Defaults to 168h.

  -tls-ca <path>, -tls-cert <path>, -tls-key <path>
    Mutual TLS with a server that has agent_tls: the CA file or directory the
    server's certificate chains to, and this agent's certificate and key. All
    three or none. SIGHUP reads the certificate and key again.

  -tls-server-name <name>
    The name every server's certificate must carry. Defaults to the host part
    of each address in -server.

  -cgroup-parent <path>
    A cgroup to create workloads under, prepared by the operator, in place of
    the agent's own.

  -host-network
    Run containers on the node's own network, reaching everything the node
    reaches. Off by default: each container gets its own network, which
    cannot reach the node or its private networks unless the task sets
    network.private.

  -container-pool <cidr>
    The range containers take their addresses from. Must not overlap a
    network the node routes to. Defaults to 172.30.0.0/16.

  -dns <address>
    The name server microVMs, and containers whose task does not set
    network.private, resolve through. Defaults to 1.1.1.1.

  -cni-path <dir>
    Where the CNI plugins ptp, host-local and loopback are. Defaults to
    /opt/cni/bin, where the image has them.

  -cap-add <capability>
    A capability containers get beyond the few they keep, such as NET_RAW,
    repeatable.

  -no-userns
    Run containers without a user namespace of their own, so root in a
    container is root on the node. Off by default; without it the agent
    needs containerd 2.0 or newer on Linux 5.19 or newer.

  -read-only-root
    Make each container's root filesystem read-only, with /tmp writable.
    Off by default.

  -log-level <level>
    debug, info, warn or error. Defaults to info. vagabond-firecracker logs at
    the same level.

  -log-json
    Write each log line as JSON, for a log collector, in place of text.
    vagabond-firecracker's own lines stay text.
` + telemetryHelp

	return strings.TrimSpace(text)
}

// Run prepares the node and stays connected to the server until an interrupt
// or SIGTERM.
func (c *AgentCommand) Run(args []string) int {
	fs := c.flags()

	// An argument ends flag parsing, so the flags after one would be dropped unsaid
	if _, ok := c.parse(fs, args, noArgs, c.Help()); !ok {
		return ExitFailure
	}

	tlsConfig, pair, name, err := identify(&c.certs, c.name, flagSet(fs, "name"))
	if err != nil {
		return c.Errorf("%s", err)
	}

	if invalid := c.invalid(); invalid != "" {
		return c.Errorf("%s", invalid)
	}

	ctx, stop := interruptible()
	defer stop()

	tel, flush, err := c.startTelemetry(ctx, c.telOpts, "vagabond-agent")
	if err != nil {
		return c.Errorf("%s", err)
	}

	defer flush()

	node, err := fingerprint.Take(os.DirFS("/"), c.caps)
	if err != nil {
		return c.Errorf("Reading the node: %s", err)
	}

	parent := c.cgroupParent
	if parent == "" {
		if parent, err = agent.Delegate(node.Cgroup); err != nil {
			return c.Errorf("%s", err)
		}
	}

	exec, err := c.containers(tel, parent)
	if err != nil {
		return c.Errorf("%s", err)
	}

	defer func() { _ = exec.Close() }()

	execs := []agent.Executor{exec}

	// MicroVMs as well, through a vagabond-firecracker of the agent's own, whose
	// exit stops the agent rather than leave it running without them.
	if c.firecracker {
		c.vmm.Binary, c.vmm.Dir = "vagabond-firecracker", filepath.Join(c.dataDir, "firecracker")
		c.vmm.LogLevel = strings.ToLower(c.telOpts.Level.String())
		c.vmm.MaxLogMiB, c.vmm.DNS = c.maxLogMiB, c.network.DNS

		var (
			vm   *executor.Firecracker
			done func()
		)

		vmCfg := &executor.FirecrackerConfig{
			Containerd: c.socket, Namespace: firecrackerNamespace, Cgroup: parent,
			ImageRetention: c.imageRetention, Telemetry: tel,
		}

		if ctx, vm, done, err = startFirecracker(ctx, &c.vmm, c.ErrStream, vmCfg); err != nil {
			return c.Errorf("%s", err)
		}

		defer done()

		execs = append(execs, vm)
	}

	if err := exec.Recover(ctx); err != nil {
		return c.Errorf("Finding workloads from before: %s", err)
	}

	tel.Named("agent").InfoContext(ctx, "node read",
		"node", name, "pool", c.pool, "cpu", node.CPU, "memory", node.Memory, "cgroup", parent)

	// A renewed certificate is presented from the next connection on
	onHangup(ctx, func() { reloadCertificate(ctx, tel.Named("agent"), pair) }, pair)

	cfg := agent.Config{
		Servers: strings.Split(c.server, ","), Pool: c.pool, Name: name, Labels: c.labels, TLS: tlsConfig,
		Version: version.String(),
	}

	a, err := agent.New(ctx, &cfg, node, tel, execs...)
	if err != nil {
		return c.Errorf("%s", err)
	}

	tel.Handle("GET /v1/health", http.HandlerFunc(a.Health))

	if err := ended(ctx, a.Run(ctx)); err != nil {
		return c.Errorf("%s", err)
	}

	return ExitSuccess
}

// containers is the executor running the node's containers under cgroup
// parent, with the store their caches are restored and saved through.
func (c *AgentCommand) containers(tel *telemetry.Telemetry, parent string) (*executor.Containerd, error) {
	caches, err := cache.New(filepath.Join(c.dataDir, "caches"), int64(c.cacheMaxMiB)<<20, tel)
	if err != nil {
		return nil, err
	}

	return executor.New(&executor.Config{
		Socket: c.socket, Namespace: workloadNamespace, DataDir: c.dataDir, Cgroup: parent,
		MaxLogBytes: int64(c.maxLogMiB) << 20, ImageRetention: c.imageRetention, Network: c.network, Telemetry: tel,
		CapAdd: c.capAdd, NoUserNS: c.noUserNS, ReadOnlyRoot: c.readOnlyRoot, Caches: caches,
	})
}

// invalid says what is wrong with a flag value the agent cannot run with, or
// is empty when every value is usable.
func (c *AgentCommand) invalid() string {
	switch {
	case c.maxLogMiB < 1:
		return fmt.Sprintf("Invalid -max-log-mib %d: a node keeps at least 1 MiB of each workload's output.", c.maxLogMiB)
	case c.cacheMaxMiB < 0:
		return fmt.Sprintf("Invalid -cache-max-mib %d: use 0 or more; 0 keeps only the copy last used.", c.cacheMaxMiB)
	case c.imageRetention < 0:
		return fmt.Sprintf("Invalid -image-retention %s: use a duration of 0 or more.", c.imageRetention)
	}

	// An address without a port would fail every dial the same way
	for addr := range strings.SplitSeq(c.server, ",") {
		if _, _, err := net.SplitHostPort(addr); err != nil {
			return fmt.Sprintf("Invalid -server address %q: use host:port, such as 10.0.0.5:4748.", addr)
		}
	}

	return ""
}

// flags registers what Run parses: the node's identity and caps, how its
// workloads run, the telemetry options and the TLS to the server.
func (c *AgentCommand) flags() *flag.FlagSet {
	host, _ := os.Hostname()

	fs := c.FlagSet("agent")
	fs.StringVar(&c.server, "server", config.DefaultAgentBind, "the server's agent address")
	fs.StringVar(&c.pool, "pool", "default", "the pool the node joins")
	fs.StringVar(&c.name, "name", host, "the node's name")
	fs.Var(&c.labels, "label", "a label on the node as key=value, repeatable")
	fs.Int64Var(&c.caps.CPU, "cpu", 0, "millicores the agent may use")
	fs.Int64Var(&c.caps.Memory, "memory", 0, "MiB the agent may use")
	fs.StringVar(&c.socket, "containerd", defaultContainerd, "containerd's socket")
	fs.BoolVar(&c.firecracker, "firecracker", false, "run workloads in Firecracker microVMs too")
	fs.IntVar(&c.vmm.UID, "firecracker-uid", 990, "the user Firecracker runs as")
	fs.IntVar(&c.vmm.GID, "firecracker-gid", 990, "the group Firecracker runs as")
	fs.StringVar(&c.vmm.Uplink, "firecracker-uplink", "", "the interface microVM traffic leaves through")
	fs.StringVar(&c.dataDir, "data-dir", defaultDataDir, "where workload output is kept")
	fs.IntVar(&c.maxLogMiB, "max-log-mib", int(execution.DefaultMaxLogBytes>>20), "MiB of each workload's output kept")
	fs.IntVar(&c.cacheMaxMiB, "cache-max-mib", int(cache.DefaultMaxBytes>>20), "MiB of cache copies the node keeps")
	fs.DurationVar(&c.imageRetention, "image-retention", executor.DefaultImageRetention, "how long an image no workload uses is kept")
	fs.StringVar(&c.cgroupParent, "cgroup-parent", "", "a cgroup to create workloads under")
	fs.BoolVar(&c.network.Host, "host-network", false, "run containers on the node's own network")
	fs.TextVar(&c.network.Pool, "container-pool", executor.DefaultContainerPool, "the range container addresses come from")
	fs.TextVar(&c.network.DNS, "dns", executor.DefaultDNS, "the name server isolated workloads resolve through")
	fs.StringVar(&c.network.CNIPath, "cni-path", executor.DefaultCNIPath, "where the CNI plugins are")
	fs.Func("cap-add", "a capability containers get beyond the default few, repeatable", func(capability string) error {
		c.capAdd = append(c.capAdd, capability)

		return nil
	})
	fs.BoolVar(&c.noUserNS, "no-userns", false, "run containers without a user namespace of their own")
	fs.BoolVar(&c.readOnlyRoot, "read-only-root", false, "make containers' root filesystems read-only")
	c.telOpts.Register(fs)
	c.certs.register(fs, tlsFlags{})

	return fs
}

// AutocompleteArgs completes nothing, since the command takes no argument.
func (c *AgentCommand) AutocompleteArgs() complete.Predictor {
	return complete.PredictNothing
}

// AutocompleteFlags completes the flags Run parses.
func (c *AgentCommand) AutocompleteFlags() complete.Flags {
	return completeFlags(c.flags(), nil)
}

// errExitedZero is the daemon's exit when it ended cleanly, which the agent
// did not ask of it.
var errExitedZero = errors.New("exit status 0")

// startFirecracker starts the agent's vagabond-firecracker and an executor on
// it, configured as cfg with the daemon's socket, and returns ctx ended when
// the daemon exits, with a function that closes the executor and stops the
// daemon.
func startFirecracker(
	ctx context.Context, vmm *executor.DaemonConfig, logs io.Writer, cfg *executor.FirecrackerConfig,
) (context.Context, *executor.Firecracker, func(), error) {
	daemon, err := executor.StartDaemon(ctx, vmm, logs)
	if err != nil {
		return ctx, nil, nil, err
	}

	ctx, cancel := context.WithCancelCause(ctx)

	go func() {
		select {
		case <-daemon.Done():
			cancel(fmt.Errorf("vagabond-firecracker exited: %w", cmp.Or(daemon.Err(), errExitedZero)))
		case <-ctx.Done():
		}
	}()

	cfg.Socket = daemon.Socket

	vm, err := executor.NewFirecracker(cfg)
	if err != nil {
		cancel(nil)
		_ = daemon.Stop()

		return ctx, nil, nil, err
	}

	return ctx, vm, func() {
		_ = vm.Close()
		cancel(nil)
		_ = daemon.Stop()
	}, nil
}

// ended is what ended the agent: Run's own error, or the daemon's exit that
// ended its context, but not a signal.
func ended(ctx context.Context, err error) error {
	if cause := context.Cause(ctx); err == nil && !errors.Is(cause, context.Canceled) {
		return cause
	}

	return err
}

// -------------------------------------------------------------------------
// TLS
// -------------------------------------------------------------------------

// identify builds the agent's TLS, with the Pair that reloads its certificate,
// and settles the node's name: with TLS it is the certificate's common name,
// the name the server knows the agent by, which a given -name must match.
func identify(certs *tlsFlags, name string, nameGiven bool) (*tls.Config, *tlsconfig.Pair, string, error) {
	tlsConfig, pair, err := agentTLS(certs)
	if err != nil || tlsConfig == nil {
		return tlsConfig, nil, name, err
	}

	identity := pair.Name()

	switch {
	case identity == "":
		return nil, nil, "", errors.New("the agent's certificate has no common name")
	case nameGiven && name != identity:
		return nil, nil, "", fmt.Errorf("-name %q does not match the certificate's common name %q", name, identity)
	}

	return tlsConfig, pair, identity, nil
}

// reloadCertificate reads the agent's certificate and key again for its next
// connection, logging whether they took; a pair that fails keeps the one before.
func reloadCertificate(ctx context.Context, tel *telemetry.Telemetry, pair *tlsconfig.Pair) {
	if err := pair.Reload(); err != nil {
		tel.WarnContext(ctx, "reloading the certificate failed", "error", err)

		return
	}

	tel.InfoContext(ctx, "reloaded the certificate")
}

// agentTLS builds the agent's TLS for dialling its servers, or nil when no
// -tls flag is set. The CA, certificate and key come together or not at all,
// since the agent listener always verifies agents. Without -tls-server-name,
// each server's certificate must carry the host the agent dialled.
func agentTLS(certs *tlsFlags) (*tls.Config, *tlsconfig.Pair, error) {
	switch {
	case !certs.set():
		return nil, nil, nil
	case certs.ca == "" && certs.cert == "" && certs.key == "":
		return nil, nil, errors.New("-tls-server-name needs -tls-ca, -tls-cert and -tls-key")
	case certs.ca == "" || certs.cert == "" || certs.key == "":
		return nil, nil, errors.New("-tls-ca, -tls-cert and -tls-key go together: set all three or none")
	}

	return certs.config()
}

// flagSet reports whether name was given on the command line, as opposed to
// left at its default.
func flagSet(flags *flag.FlagSet, name string) bool {
	set := false

	flags.Visit(func(f *flag.Flag) {
		if f.Name == name {
			set = true
		}
	})

	return set
}
