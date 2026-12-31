// -------------------------------------------------------------------------------
// containerd Executor
//
// Author: Alex Freidah
//
// Runs workloads as containers on the node's containerd, in their own
// namespace, each hardened, in a user namespace of its own, and with a network
// of its own unless the agent runs them on the node's network. The container
// ID is the execution ID, output goes to a log file containerd writes itself,
// its front freed past the cap, and everything the executor needs to know
// about a workload is on the container as labels, or beside its files for a
// cache it saves, so an agent that restarts finds its workloads, their state,
// their timeouts, addresses, user ID ranges and caches where it left them.
// -------------------------------------------------------------------------------

package executor

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/containerd/containerd/v2/client"
	"github.com/containerd/containerd/v2/pkg/cio"
	"github.com/containerd/containerd/v2/pkg/oci"
	"github.com/containerd/errdefs"
	specs "github.com/opencontainers/runtime-spec/specs-go"
	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"

	"github.com/afreidah/vagabond/internal/agent/cache"
	"github.com/afreidah/vagabond/internal/agentrpc"
	"github.com/afreidah/vagabond/internal/backoff"
	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/telemetry"
)

// -------------------------------------------------------------------------
// CONSTANTS
// -------------------------------------------------------------------------

// Labels a workload's container carries, so its state survives the agent.
const (
	labelStarted   = "vagabond.started"
	labelTimeout   = "vagabond.timeout"
	labelCancelled = "vagabond.cancelled"
	labelCPU       = "vagabond.cpu"
	labelMemory    = "vagabond.memory"
	labelPrivate   = "vagabond.private"
	labelAddress   = "vagabond.address"
	labelIDRange   = "vagabond.idrange"
)

// stopGrace is how long a stopped workload gets between SIGTERM and SIGKILL.
const stopGrace = 10 * time.Second

// How often logs are cut back to the cap, and how much of one a read takes.
const (
	logTrim = 10 * time.Second
	logRead = 64 << 10
)

// The directories under the data directory: workloads' output, and the files
// their templates rendered, a directory each.
const (
	logsDir  = "logs"
	filesDir = "files"
)

// Under a workload's own directory: its restored cache, and how it restores
// and saves it, read back at release.
const (
	cacheDir      = "cache"
	cacheTransfer = "cache.pb"
)

var (
	// ErrUnknown reports an execution this executor holds no workload for.
	ErrUnknown = errors.New("no such workload")

	// ErrInvalid reports a workload no node could run, such as one whose image
	// reference does not parse or names an image its registry does not have.
	ErrInvalid = errors.New("invalid workload")
)

// -------------------------------------------------------------------------
// TYPES
// -------------------------------------------------------------------------

// Config is where the executor runs workloads. Cgroup is the parent every
// workload's cgroup is created under. MaxLogBytes is how much of each
// workload's output is kept, execution.DefaultMaxLogBytes when zero, and
// ImageRetention how long an image no workload uses is kept, forever when
// zero. Telemetry logs what goes wrong in the background, discarded when nil.
// CapAdd adds capabilities to the few every workload keeps, NoUserNS runs
// workloads without a user namespace of their own, and ReadOnlyRoot makes
// their root read-only with /tmp writable. Caches restores and saves
// workloads' caches; without it every workload runs without its cache.
type Config struct {
	Socket         string
	Namespace      string
	DataDir        string
	Cgroup         string
	MaxLogBytes    int64
	ImageRetention time.Duration
	Network        NetworkConfig
	CapAdd         []string
	NoUserNS       bool
	ReadOnlyRoot   bool
	Caches         *cache.Store
	Telemetry      *telemetry.Telemetry
}

// Containerd runs workloads on one containerd. net is nil when workloads share
// the node's network. taking holds the user ID ranges of containers being
// made, which no label shows yet.
type Containerd struct {
	containerd *namespace
	cfg        Config
	net        *network
	caps       []string
	mu         sync.Mutex
	watched    map[string]bool
	untrim     context.CancelFunc
	ranges     sync.Mutex
	taking     map[int]bool
}

// workloadLabels are a container's labels read back: when its task started,
// its timeout, whether Cancel stopped it, what it declared, whether it
// reaches the node's private networks from its address, and its user ID
// range, -1 for none.
type workloadLabels struct {
	started   time.Time
	timeout   time.Duration
	cancelled bool
	declared  *agentrpc.Resources
	private   bool
	address   netip.Addr
	idRange   int
}

// -------------------------------------------------------------------------
// CONSTRUCTOR
// -------------------------------------------------------------------------

// New checks the capabilities to add, connects to containerd, which starts
// removing unused images, makes the log and file directories, readies
// workloads' networks unless they share the node's, and starts cutting logs
// back to the cap.
func New(cfg *Config) (*Containerd, error) {
	caps, err := capabilities(cfg.CapAdd)
	if err != nil {
		return nil, err
	}

	tel := cfg.Telemetry.Named("executor")

	ns, err := connect(cfg.Socket, cfg.Namespace, cfg.ImageRetention, tel)
	if err != nil {
		return nil, err
	}

	for _, dir := range []string{logsDir, filesDir} {
		if err := os.MkdirAll(filepath.Join(cfg.DataDir, dir), 0o750); err != nil {
			_ = ns.Close()

			return nil, fmt.Errorf("creating the %s directory: %w", dir, err)
		}
	}

	var nw *network

	if !cfg.Network.Host {
		if nw, err = newNetwork(&cfg.Network, cfg.DataDir, cfg.Namespace); err != nil {
			_ = ns.Close()

			return nil, err
		}
	}

	ctx, untrim := context.WithCancel(context.Background())

	c := &Containerd{
		containerd: ns, cfg: *cfg, net: nw, caps: caps, untrim: untrim,
		watched: make(map[string]bool), taking: make(map[int]bool),
	}
	c.cfg.MaxLogBytes = cmp.Or(c.cfg.MaxLogBytes, execution.DefaultMaxLogBytes)
	c.cfg.Telemetry = tel

	go c.trim(ctx)

	return c, nil
}

// Close stops cutting logs back and removing images, and disconnects from
// containerd, and may be called again. Workloads keep running.
func (c *Containerd) Close() error {
	c.untrim()

	return c.containerd.Close()
}

// Info names the executor, once containerd answers and, unless user namespaces
// are off, can mount images ID-mapped. Its workloads take nothing of the node
// beyond what they declare, serve requests unless they share the node's
// network, where instances of one service would contend for its port, and
// keep caches when it has a store for them.
func (c *Containerd) Info(ctx context.Context) (*agentrpc.NodeExecutor, error) {
	if _, err := c.containerd.Version(ctx); err != nil {
		return nil, fmt.Errorf("containerd at %s does not answer: %w", c.cfg.Socket, err)
	}

	if !c.cfg.NoUserNS {
		if err := c.idMapped(ctx); err != nil {
			return nil, err
		}
	}

	return &agentrpc.NodeExecutor{
		Name: agentrpc.ExecutorContainerd, Serves: c.net != nil, Caches: c.cfg.Caches != nil,
	}, nil
}

// -------------------------------------------------------------------------
// RUNNING
// -------------------------------------------------------------------------

// Submit pulls the image and starts the workload under id, in a user ID range
// of its own, with its files and cache in place. A workload already under id
// is left as it is, since the ID is the idempotency key; one that fails to
// start leaves nothing behind, so a retry starts it afresh.
func (c *Containerd) Submit(ctx context.Context, id string, w *agentrpc.Workload) error {
	if held, err := c.submitted(ctx, id); held || err != nil {
		return err
	}

	n, release, err := c.takeRange(ctx)
	if err != nil {
		return err
	}

	defer release()

	labels := workloadLabels{
		timeout: w.GetTimeout().AsDuration(), declared: w.GetResources(), private: w.GetPrivateNetwork(), idRange: n,
	}

	container, err := c.containerd.create(ctx, id, w, rootfs{opts: snapshotFor(n)}, c.limits(id, w, n),
		client.WithContainerLabels(labels.encode(labelTimeout, labelCPU, labelMemory, labelPrivate, labelIDRange)),
	)
	if err != nil {
		return err
	}

	// Written once the container exists, so releasing it takes them too
	err = c.place(id, w.GetFiles(), n)
	if err == nil {
		err = c.restore(ctx, id, w.GetCache(), n)
	}

	if err == nil {
		err = c.start(ctx, container)
	}

	if err != nil {
		_ = c.Release(context.WithoutCancel(ctx), id)

		return err
	}

	c.watch(id, w.GetTimeout().AsDuration(), time.Now())

	return nil
}

// submitted reports whether a workload is already under id. A container that
// never got a task and was not cancelled is left by an agent that stopped
// while setting it up, and is removed so the workload starts afresh.
func (c *Containerd) submitted(ctx context.Context, id string) (bool, error) {
	container, task, err := c.load(ctx, id)

	switch {
	case errors.Is(err, ErrUnknown):
		return false, nil
	case err != nil:
		return false, err
	case task != nil:
		return true, nil
	}

	if labels := labelsOf(ctx, container); labels.cancelled || !labels.started.IsZero() {
		return true, nil
	}

	return false, c.Release(ctx, id)
}

// start creates the container's task writing to its log, attaches its network
// before anything runs in it, labels the container with when it started and
// its address, and starts it, unless a cancel landed while it was set up.
func (c *Containerd) start(ctx context.Context, container client.Container) error {
	task, err := container.NewTask(ctx, cio.LogFile(c.logPath(container.ID())))
	if err != nil {
		return fmt.Errorf("creating the task: %w", err)
	}

	labels, keys := workloadLabels{started: time.Now()}, []string{labelStarted}

	if c.net != nil {
		if labels.address, err = c.net.attach(ctx, container.ID(), task.Pid()); err != nil {
			return err
		}

		keys = append(keys, labelAddress)
	}

	if _, err := container.SetLabels(ctx, labels.encode(keys...)); err != nil {
		return fmt.Errorf("labelling the container: %w", err)
	}

	// Rewritten after the address label is set, so a private container is exempt before it runs
	if err := c.rules(ctx); err != nil {
		return err
	}

	// Read afresh: a cancel that came during set up only labelled the container
	if _, err := container.Info(ctx); err != nil {
		return fmt.Errorf("reading the labels of %s: %w", container.ID(), err)
	}

	// A cancelled container's task is killed before it runs, since a created task cannot be deleted
	if labelsOf(ctx, container).cancelled {
		if _, err := task.Delete(ctx, client.WithProcessKill); err != nil {
			return fmt.Errorf("deleting the cancelled task: %w", err)
		}

		return nil
	}

	if err := task.Start(ctx); err != nil {
		return fmt.Errorf("starting the task: %w", err)
	}

	return nil
}

// limits holds a workload to what it declared, under the executor's cgroup,
// hardened, in the user ID range idRange, with its files mounted. runc gives
// it a new network namespace unless the agent uses the node's network, where a
// workload in a user namespace gets the node's /sys. Isolated workloads
// resolve through the configured name server; private and host-network ones
// use the node's resolv.conf.
func (c *Containerd) limits(id string, w *agentrpc.Workload, idRange int) []oci.SpecOpts {
	opts := append([]oci.SpecOpts{oci.WithCgroup(filepath.Join(c.cfg.Cgroup, id)), oci.WithHostHostsFile}, c.hardening(idRange)...)

	if memory := w.GetResources().GetMemory(); memory > 0 {
		opts = append(opts, oci.WithMemoryLimit(uint64(memory)<<20)) //nolint:gosec // positive
	}

	if cpu := w.GetResources().GetCpu(); cpu > 0 {
		opts = append(opts, oci.WithCPUCFS(cpu*100, 100000))
	}

	if mounts := c.fileMounts(id, w.GetFiles()); len(mounts) > 0 {
		opts = append(opts, oci.WithMounts(mounts))
	}

	if mounts := c.cacheMounts(id, w.GetCache()); len(mounts) > 0 {
		opts = append(opts, oci.WithMounts(mounts))
	}

	switch {
	case c.net == nil && idRange >= 0:
		return append(opts, oci.WithHostNamespace(specs.NetworkNamespace), oci.WithHostResolvconf, withNodeSys)
	case c.net == nil:
		return append(opts, oci.WithHostNamespace(specs.NetworkNamespace), oci.WithHostResolvconf)
	case w.GetPrivateNetwork():
		return append(opts, oci.WithHostResolvconf)
	default:
		return append(opts, oci.WithMounts([]specs.Mount{readOnlyBind("/etc/resolv.conf", c.net.resolvConf)}))
	}
}

// fileMounts mounts each part of the task directory the workload has files
// in, read-only, where it sees that part: local/ at /local, secrets/ at
// /secrets.
func (c *Containerd) fileMounts(id string, files []*agentrpc.File) []specs.Mount {
	var mounts []specs.Mount

	for _, dir := range job.TaskDirs {
		if slices.ContainsFunc(files, func(f *agentrpc.File) bool { return strings.HasPrefix(f.GetPath(), dir+"/") }) {
			mounts = append(mounts, readOnlyBind("/"+dir, c.filePath(id, dir), "nosuid", "nodev"))
		}
	}

	return mounts
}

// place writes a workload's files under its own directory for fileMounts to
// mount, each owned by root in user ID range n, so the workload's root owns
// it. A file outside local/ or secrets/ is invalid.
func (c *Containerd) place(id string, files []*agentrpc.File, n int) error {
	owner := int(rootID(n))

	for _, f := range files {
		if clean, ok := job.TaskPath(f.GetPath()); !ok || clean != f.GetPath() {
			return fmt.Errorf("%w: file %q is not under local/ or secrets/", ErrInvalid, f.GetPath())
		}

		path := c.filePath(id, f.GetPath())
		mode := fs.FileMode(f.GetMode()) & fs.ModePerm

		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return fmt.Errorf("creating the directory for %s: %w", f.GetPath(), err)
		}

		// Created at its mode or narrower, then given it exactly, since the umask may take bits
		if err := os.WriteFile(path, f.GetContent(), mode); err != nil {
			return fmt.Errorf("writing %s: %w", f.GetPath(), err)
		}

		if err := errors.Join(os.Chmod(path, mode), os.Chown(path, owner, owner)); err != nil {
			return fmt.Errorf("setting the mode and owner of %s: %w", f.GetPath(), err)
		}
	}

	return nil
}

// cacheMounts mounts each of a workload's cache directories where it keeps
// them, writable, none when the executor keeps no caches.
func (c *Containerd) cacheMounts(id string, wc *agentrpc.WorkloadCache) []specs.Mount {
	if wc == nil || c.cfg.Caches == nil {
		return nil
	}

	mounts := make([]specs.Mount, 0, len(wc.GetPaths()))

	for _, p := range wc.GetPaths() {
		mounts = append(mounts, specs.Mount{
			Destination: p, Type: "bind", Source: c.filePath(id, cacheDir, p),
			Options: []string{"rbind", "rw", "nosuid", "nodev"},
		})
	}

	return mounts
}

// restore fills a workload's cache directories, owned by root in user ID range
// n, and records how its cache is saved for Release to read back.
func (c *Containerd) restore(ctx context.Context, id string, wc *agentrpc.WorkloadCache, n int) error {
	if wc == nil || c.cfg.Caches == nil {
		return nil
	}

	root := int(rootID(n))
	if err := c.cfg.Caches.Restore(ctx, wc, c.filePath(id, cacheDir), root, root); err != nil {
		return err
	}

	transfer, err := proto.Marshal(wc)
	if err != nil {
		return err
	}

	return os.WriteFile(c.filePath(id, cacheTransfer), transfer, 0o600)
}

// saveCache hands a workload that succeeded to the store to save its cache,
// when it restored one with a key not saved yet. A save that cannot start is
// logged, since a cache never decides how a run ended.
func (c *Containerd) saveCache(ctx context.Context, id string) {
	transfer, err := os.ReadFile(c.filePath(id, cacheTransfer))
	if err != nil || c.cfg.Caches == nil {
		return
	}

	var wc agentrpc.WorkloadCache
	if err := proto.Unmarshal(transfer, &wc); err != nil || wc.GetSaveUrl() == "" {
		return
	}

	if st, _, err := c.status(ctx, id); err != nil || st.State != execution.StateSucceeded {
		return
	}

	// Removed first, so a retried release never saves the same cache twice
	if err := os.Remove(c.filePath(id, cacheTransfer)); err != nil {
		return
	}

	if err := c.cfg.Caches.Keep(&wc, c.filePath(id, cacheDir)); err != nil {
		c.cfg.Telemetry.WarnContext(ctx, "saving cache failed", "cache_key", wc.GetKey(), "error", err)
	}
}

// Cancel stops a workload: a SIGTERM, then a SIGKILL after stopGrace if it has
// not exited. Cancelling one that already ended is not an error.
func (c *Containerd) Cancel(ctx context.Context, id string) error {
	container, task, err := c.load(ctx, id)
	if err != nil {
		return err
	}

	cancelled := workloadLabels{cancelled: true}

	if _, err := container.SetLabels(ctx, cancelled.encode(labelCancelled)); err != nil {
		return fmt.Errorf("labelling the container: %w", err)
	}

	if task == nil {
		return nil
	}

	return c.stop(ctx, task)
}

// stop sends SIGTERM and, from its own context, SIGKILL after the grace
// period.
func (c *Containerd) stop(ctx context.Context, task client.Task) error {
	exited, err := task.Wait(context.WithoutCancel(ctx))
	if err != nil {
		return fmt.Errorf("waiting on the task: %w", err)
	}

	if err := task.Kill(ctx, syscall.SIGTERM); err != nil && !errdefs.IsNotFound(err) {
		return fmt.Errorf("stopping the task: %w", err)
	}

	go func() {
		select {
		case <-exited:
		case <-time.After(stopGrace):
			_ = task.Kill(context.WithoutCancel(ctx), syscall.SIGKILL)
		}
	}()

	return nil
}

// Release deletes a workload and everything kept for it: its task, killing it
// if it still runs, its network address, its container and snapshot, and its
// log and files, once a cache it is to save is handed over. Parts already gone
// are skipped, and a workload the executor does not hold is released already.
func (c *Containerd) Release(ctx context.Context, id string) error {
	_, task, err := c.load(ctx, id)

	switch {
	case errors.Is(err, ErrUnknown):
		return nil
	case err != nil:
		return err
	}

	c.saveCache(ctx, id)

	if task != nil {
		if _, err := task.Delete(ctx, client.WithProcessKill); err != nil && !errdefs.IsNotFound(err) {
			return fmt.Errorf("deleting the task: %w", err)
		}
	}

	// Freed before the container goes, so a failure leaves it for the retry
	if c.net != nil {
		if err := c.net.detach(ctx, id); err != nil {
			return err
		}
	}

	if err := c.containerd.delete(ctx, id); err != nil {
		return err
	}

	// Either may be gone already, which RemoveAll does not count as failing
	if err := errors.Join(os.RemoveAll(c.logPath(id)), os.RemoveAll(c.filePath(id))); err != nil {
		return fmt.Errorf("removing the log and files: %w", err)
	}

	return nil
}

// -------------------------------------------------------------------------
// READING
// -------------------------------------------------------------------------

// Status reports where a workload stands.
func (c *Containerd) Status(ctx context.Context, id string) (*agentrpc.ExecutionStatus, error) {
	st, _, err := c.status(ctx, id)
	if err != nil {
		return nil, err
	}

	return agentrpc.StatusOf(&st), nil
}

// status reports where a workload stands, and its exit code once its task
// stopped. A container with no task was cancelled if Cancel labelled it,
// failed if its task went after it started, as when the host restarts, and is
// otherwise still being set up. A stopped task succeeded on exit zero, and was
// cancelled if Cancel stopped it.
func (c *Containerd) status(ctx context.Context, id string) (execution.Status, *int, error) {
	container, task, err := c.load(ctx, id)
	if err != nil {
		return execution.Status{}, nil, err
	}

	labels := labelsOf(ctx, container)
	out := execution.Status{State: execution.StateAccepted, ProviderID: id, UpdatedAt: time.Now(), StartedAt: labels.started}

	if task == nil {
		switch {
		case labels.cancelled:
			out.State = execution.StateCancelled
		case !labels.started.IsZero():
			out.State = execution.StateFailed
		}

		return out, nil, nil
	}

	status, err := task.Status(ctx)
	if err != nil {
		return execution.Status{}, nil, fmt.Errorf("reading the task: %w", err)
	}

	switch status.Status {
	case client.Created:
		out.State = execution.StateAccepted
	case client.Stopped:
		out.EndedAt = status.ExitTime
		out.State = terminal(status.ExitStatus, labels.cancelled)

		return out, new(int(status.ExitStatus)), nil
	default:
		out.State = execution.StateRunning
	}

	return out, nil, nil
}

// terminal maps how a stopped task ended to a terminal state.
func terminal(exit uint32, cancelled bool) execution.State {
	switch {
	case cancelled:
		return execution.StateCancelled
	case exit == 0:
		return execution.StateSucceeded
	default:
		return execution.StateFailed
	}
}

// Address is the address workload id's network namespace was given. One
// sharing the node's network has none of its own.
func (c *Containerd) Address(ctx context.Context, id string) (string, error) {
	container, _, err := c.load(ctx, id)
	if err != nil {
		return "", err
	}

	address := labelsOf(ctx, container).address
	if !address.IsValid() {
		return "", fmt.Errorf("workload %s shares the node's network and has no address of its own", id)
	}

	return address.String(), nil
}

// Result returns what a finished workload produced: its exit code, unset when
// its task went without one, and how long it ran. Its output is read through
// Logs.
func (c *Containerd) Result(ctx context.Context, id string) (*agentrpc.ExecutionResult, error) {
	st, exit, err := c.status(ctx, id)
	if err != nil {
		return nil, err
	}

	if !st.State.Terminal() {
		return nil, fmt.Errorf("workload %s has not finished", id)
	}

	return agentrpc.ResultOf(&execution.Result{Duration: execution.Elapsed(st.StartedAt, st.EndedAt), ExitCode: exit}), nil
}

// Logs copies a workload's output from byte offset on to w as it is written,
// until the workload ends, is released, or ctx ends. One it does not hold is
// ErrUnknown before anything is written, so the caller can ask another
// executor; one with no log yet has written nothing.
func (c *Containerd) Logs(ctx context.Context, id string, offset int64, w execution.LogWriter) error {
	if _, _, err := c.load(ctx, id); err != nil {
		return err
	}

	file, err := os.Open(c.logPath(id))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("opening the log of %s: %w", id, err)
	}

	defer func() { _ = file.Close() }()

	buf := make([]byte, logRead)

	return follow(ctx, offset, w, func(offset int64) (output, error) {
		out, err := c.readLog(file, offset, buf)
		if err != nil || len(out.data) > 0 {
			return out, err
		}

		st, _, err := c.status(ctx, id)
		if err != nil && !errors.Is(err, ErrUnknown) {
			return output{}, err
		}

		if err == nil && !st.State.Terminal() {
			return out, nil
		}

		// Ended or released: the open file still holds whatever it wrote last
		out, err = c.readLog(file, offset, buf)
		out.ended = len(out.data) == 0

		return out, err
	})
}

// readLog reads into buf what of an open log follows offset, from where its
// kept part begins when offset is before it. A read overtaken by the front
// being dropped, which may have taken what it read, gives only where the kept
// part now begins.
func (c *Containerd) readLog(file *os.File, offset int64, buf []byte) (output, error) {
	start, err := c.keptStart(file)
	if err != nil {
		return output{}, err
	}

	offset = max(offset, start)

	n, err := file.ReadAt(buf, offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return output{}, fmt.Errorf("reading %s: %w", file.Name(), err)
	}

	if now, err := c.keptStart(file); err != nil || now > offset {
		return output{offset: now}, err
	}

	return output{data: buf[:n], offset: offset}, nil
}

// keptStart is where the kept part of an open log begins: past MaxLogBytes, its
// front is dropped in whole chunks, as the server drops stored output.
func (c *Containerd) keptStart(file *os.File) (int64, error) {
	info, err := file.Stat()
	if err != nil {
		return 0, fmt.Errorf("reading the size of %s: %w", file.Name(), err)
	}

	return execution.KeepFrom(info.Size(), c.cfg.MaxLogBytes) * execution.LogChunk, nil
}

// trim cuts every workload's log back to the cap every logTrim until ctx ends,
// as the executor closes, so a workload printing without end cannot fill the
// disk.
func (c *Containerd) trim(ctx context.Context) {
	for backoff.Sleep(ctx, logTrim) == nil {
		// The pattern is fixed, so it cannot be malformed
		logs, _ := filepath.Glob(filepath.Join(c.cfg.DataDir, logsDir, "*.log"))

		for _, path := range logs {
			if err := c.trimLog(path); err != nil {
				c.cfg.Telemetry.WarnContext(ctx, "trimming a workload's output failed", "error", err)
			}
		}
	}
}

// trimLog frees the front of one log, before where its kept part begins, as a
// hole: its length stays, so offsets into it still count from the first byte
// the workload printed. A log released meanwhile is left alone.
func (c *Containerd) trimLog(path string) error {
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("opening %s: %w", path, err)
	}

	defer func() { _ = file.Close() }()

	start, err := c.keptStart(file)
	if err != nil || start == 0 {
		return err
	}

	err = unix.Fallocate(int(file.Fd()), unix.FALLOC_FL_PUNCH_HOLE|unix.FALLOC_FL_KEEP_SIZE, 0, start)
	if err != nil {
		return fmt.Errorf("freeing the first %d bytes of %s: %w", start, path, err)
	}

	return nil
}

// Held returns every workload the executor holds, with what it declared and
// whether it is still using it: running, or created and about to, and not once
// its task stopped or went.
func (c *Containerd) Held(ctx context.Context) ([]*agentrpc.Held, error) {
	containers, err := c.containerd.Containers(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing containers: %w", err)
	}

	held := make([]*agentrpc.Held, 0, len(containers))

	for _, container := range containers {
		labels := labelsOf(ctx, container)
		h := &agentrpc.Held{ExecutionId: container.ID(), Resources: labels.declared, Running: true}

		// No task is still being set up, or gone since it started; stopped is done.
		task, err := container.Task(ctx, nil)

		switch {
		case errdefs.IsNotFound(err):
			h.Running = labels.started.IsZero()
		case err == nil:
			status, err := task.Status(ctx)
			h.Running = err != nil || status.Status != client.Stopped
		}

		held = append(held, h)
	}

	return held, nil
}

// Recover restarts the timeout watch on every workload still running, and
// rewrites the firewall rules, which are gone if the node rebooted.
func (c *Containerd) Recover(ctx context.Context) error {
	containers, err := c.containerd.Containers(ctx)
	if err != nil {
		return fmt.Errorf("listing containers: %w", err)
	}

	for _, container := range containers {
		labels := labelsOf(ctx, container)
		c.watch(container.ID(), labels.timeout, labels.started)
	}

	return c.rules(ctx)
}

// rules rewrites the firewall rules for the container address pool, exempting
// from the private-network drops each container labelled as asking for them.
func (c *Containerd) rules(ctx context.Context) error {
	if c.net == nil {
		return nil
	}

	containers, err := c.containerd.Containers(ctx)
	if err != nil {
		return fmt.Errorf("listing containers: %w", err)
	}

	var private []netip.Addr

	for _, container := range containers {
		if labels := labelsOf(ctx, container); labels.private && labels.address.IsValid() {
			private = append(private, labels.address)
		}
	}

	return c.net.rules(ctx, private)
}

// -------------------------------------------------------------------------
// HELPERS
// -------------------------------------------------------------------------

// load returns a workload's container and its task, the task nil when none was
// created. An unknown workload is ErrUnknown.
func (c *Containerd) load(ctx context.Context, id string) (client.Container, client.Task, error) {
	container, err := c.containerd.LoadContainer(ctx, id)
	if errdefs.IsNotFound(err) {
		return nil, nil, fmt.Errorf("%w: %s", ErrUnknown, id)
	}

	if err != nil {
		return nil, nil, fmt.Errorf("loading %s: %w", id, err)
	}

	task, err := container.Task(ctx, nil)
	if errdefs.IsNotFound(err) {
		return container, nil, nil
	}

	if err != nil {
		return nil, nil, fmt.Errorf("loading the task of %s: %w", id, err)
	}

	return container, task, nil
}

// labelsOf reads a container's labels from its record as the listing or load
// that returned it fetched them, which costs no call. A value that does not
// parse reads as unset.
func labelsOf(ctx context.Context, container client.Container) workloadLabels {
	info, _ := container.Info(ctx, client.WithoutRefreshedMetadata)
	labels := info.Labels

	out := workloadLabels{
		cancelled: labels[labelCancelled] == "true", private: labels[labelPrivate] == "true", declared: &agentrpc.Resources{},
	}
	out.address, _ = netip.ParseAddr(labels[labelAddress])

	// A container made before user namespaces, or without one, holds no range
	var err error
	if out.idRange, err = strconv.Atoi(labels[labelIDRange]); err != nil {
		out.idRange = -1
	}
	out.started, _ = time.Parse(time.RFC3339Nano, labels[labelStarted])
	out.timeout, _ = time.ParseDuration(labels[labelTimeout])
	out.declared.Cpu, _ = strconv.ParseInt(labels[labelCPU], 10, 64)
	out.declared.Memory, _ = strconv.ParseInt(labels[labelMemory], 10, 64)

	return out
}

// encode renders the named labels from l, each formatted the one way
// labelsOf parses it, so a write sets only what that moment knows.
func (l *workloadLabels) encode(keys ...string) map[string]string {
	out := make(map[string]string, len(keys))

	for _, key := range keys {
		switch key {
		case labelStarted:
			out[key] = l.started.UTC().Format(time.RFC3339Nano)
		case labelTimeout:
			out[key] = l.timeout.String()
		case labelCancelled:
			out[key] = strconv.FormatBool(l.cancelled)
		case labelCPU:
			out[key] = strconv.FormatInt(l.declared.GetCpu(), 10)
		case labelMemory:
			out[key] = strconv.FormatInt(l.declared.GetMemory(), 10)
		case labelPrivate:
			out[key] = strconv.FormatBool(l.private)
		case labelAddress:
			out[key] = l.address.String()
		case labelIDRange:
			out[key] = strconv.Itoa(l.idRange)
		}
	}

	return out
}

// watch stops a workload that runs past its timeout, measured from when it
// started. One watcher per workload, and none without a timeout.
func (c *Containerd) watch(id string, timeout time.Duration, started time.Time) {
	if timeout <= 0 || started.IsZero() {
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.watched[id] {
		return
	}

	c.watched[id] = true

	go func() {
		defer func() {
			c.mu.Lock()
			delete(c.watched, id)
			c.mu.Unlock()
		}()

		ctx := context.Background()

		_, task, err := c.load(ctx, id)
		if err != nil || task == nil {
			return
		}

		exited, err := task.Wait(ctx)
		if err != nil {
			return
		}

		select {
		case <-exited:
		case <-time.After(time.Until(started.Add(timeout))):
			_ = c.stop(ctx, task)
		}
	}()
}

// logPath is where a workload's output is written.
func (c *Containerd) logPath(id string) string {
	return filepath.Join(c.cfg.DataDir, logsDir, id+".log")
}

// filePath is where a workload's files are written, its directory with no
// elem, or what elem names under it.
func (c *Containerd) filePath(id string, elem ...string) string {
	return filepath.Join(append([]string{c.cfg.DataDir, filesDir, id}, elem...)...)
}
