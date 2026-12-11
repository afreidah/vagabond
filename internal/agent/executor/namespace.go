// -------------------------------------------------------------------------------
// containerd Namespace
//
// Author: Alex Freidah
//
// An executor's own namespace on the node's containerd, the same for both
// executors: the connection, the containers made from workloads' images, and
// the removal of images no workload has used within the retention. Every
// submission pulls its image, and a pull rewrites the image's record even when
// the image is already there, so the record's update time is its last use.
// -------------------------------------------------------------------------------

package executor

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/containerd/containerd/v2/client"
	"github.com/containerd/containerd/v2/core/images"
	"github.com/containerd/containerd/v2/core/snapshots"
	"github.com/containerd/containerd/v2/pkg/oci"
	"github.com/containerd/errdefs"
	"github.com/distribution/reference"

	"github.com/afreidah/vagabond/internal/agentrpc"
	"github.com/afreidah/vagabond/internal/backoff"
	"github.com/afreidah/vagabond/internal/telemetry"
)

// -------------------------------------------------------------------------
// CONSTANTS
// -------------------------------------------------------------------------

// DefaultImageRetention is how long an image no workload uses is kept: a
// week, so the image of a job that runs weekly is still there for its next run.
const DefaultImageRetention = 7 * 24 * time.Hour

// pruneEvery is how often images past the retention are looked for.
const pruneEvery = time.Hour

// -------------------------------------------------------------------------
// TYPES
// -------------------------------------------------------------------------

// namespace is a client on one containerd namespace, which removes the images
// in it that no workload has used within retention, or none when it is zero.
// A create holds pulling for reading from its pull until its container names
// the image, and a prune holds it for writing, so no image is removed between
// the two.
type namespace struct {
	*client.Client
	retention time.Duration
	pulling   sync.RWMutex
	stop      context.CancelFunc
}

// rootfs is how a container's root filesystem is made: by snapshotter,
// containerd's default when empty, with opts.
type rootfs struct {
	snapshotter string
	opts        []snapshots.Opt
}

// -------------------------------------------------------------------------
// CONSTRUCTOR
// -------------------------------------------------------------------------

// connect opens a client on the namespace name of the containerd at socket,
// and starts removing its images unused past retention, logged through tel,
// until Close.
func connect(socket, name string, retention time.Duration, tel *telemetry.Telemetry) (*namespace, error) {
	cl, err := client.New(socket, client.WithDefaultNamespace(name))
	if err != nil {
		return nil, fmt.Errorf("connecting to containerd at %s: %w", socket, err)
	}

	ctx, stop := context.WithCancel(context.Background())
	ns := &namespace{Client: cl, retention: retention, stop: stop}

	go ns.sweep(ctx, pruneEvery, tel)

	return ns, nil
}

// -------------------------------------------------------------------------
// CONTAINERS
// -------------------------------------------------------------------------

// create pulls w's image, unpacked into root's snapshotter, and makes a
// container for it under id, naming the image: a snapshot of the image as its
// root filesystem, made as root says, and a spec of the image's process with
// w's overrides, then spec. A bad image reference, or an image its registry
// does not have, is ErrInvalid. Nothing is left behind when it fails, the
// snapshot made before the container included, which would otherwise stop a
// retry.
func (ns *namespace) create(
	ctx context.Context, id string, w *agentrpc.Workload, root rootfs, spec []oci.SpecOpts, opts ...client.NewContainerOpts,
) (client.Container, error) {
	ref, err := reference.ParseDockerRef(w.GetImage())
	if err != nil {
		return nil, fmt.Errorf("%w: image %q: %w", ErrInvalid, w.GetImage(), err)
	}

	// Held until the container names the image, so a prune cannot remove it in between
	ns.pulling.RLock()
	defer ns.pulling.RUnlock()

	image, err := ns.Pull(ctx, ref.String(), client.WithPullUnpack, client.WithPullSnapshotter(root.snapshotter))

	// A registry without the image says so to every node alike
	switch {
	case errdefs.IsNotFound(err):
		return nil, fmt.Errorf("%w: pulling %s: %w", ErrInvalid, ref, err)
	case err != nil:
		return nil, fmt.Errorf("pulling %s: %w", ref, err)
	}

	container, err := ns.NewContainer(ctx, id, append([]client.NewContainerOpts{
		client.WithImage(image),
		client.WithSnapshotter(root.snapshotter),
		client.WithNewSnapshot(id, image, root.opts...),
		client.WithNewSpec(append(process(image, w), spec...)...),
	}, opts...)...)
	if err != nil {
		_ = ns.SnapshotService(root.snapshotter).Remove(context.WithoutCancel(ctx), id)

		return nil, fmt.Errorf("creating the container: %w", err)
	}

	return container, nil
}

// process is a workload's process: the image's entrypoint, command,
// environment, working directory and user, with w's overrides on top.
func process(image client.Image, w *agentrpc.Workload) []oci.SpecOpts {
	opts := []oci.SpecOpts{oci.WithImageConfig(image)}

	switch {
	case len(w.GetCommand()) > 0:
		opts = append(opts, oci.WithProcessArgs(slices.Concat(w.GetCommand(), w.GetArgs())...))
	case len(w.GetArgs()) > 0:
		opts = append(opts, oci.WithImageConfigArgs(image, w.GetArgs()))
	}

	if len(w.GetEnv()) > 0 {
		env := make([]string, 0, len(w.GetEnv()))
		for k, v := range w.GetEnv() {
			env = append(env, k+"="+v)
		}

		opts = append(opts, oci.WithEnv(env))
	}

	if w.GetWorkingDir() != "" {
		opts = append(opts, oci.WithProcessCwd(w.GetWorkingDir()))
	}

	return opts
}

// delete deletes id's container and its snapshot. One already gone counts as
// deleted.
func (ns *namespace) delete(ctx context.Context, id string) error {
	container, err := ns.LoadContainer(ctx, id)
	if errdefs.IsNotFound(err) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("loading %s: %w", id, err)
	}

	if err := container.Delete(ctx, client.WithSnapshotCleanup); err != nil && !errdefs.IsNotFound(err) {
		return fmt.Errorf("deleting the container of %s: %w", id, err)
	}

	return nil
}

// -------------------------------------------------------------------------
// IMAGES
// -------------------------------------------------------------------------

// sweep prunes each interval until ctx ends, logging each image it removes
// through tel. With a retention of zero every image is kept, so it returns at
// once.
func (ns *namespace) sweep(ctx context.Context, interval time.Duration, tel *telemetry.Telemetry) {
	if ns.retention == 0 {
		return
	}

	for backoff.Sleep(ctx, interval) == nil {
		removed, err := ns.prune(ctx, time.Now())

		for _, name := range removed {
			tel.InfoContext(ctx, "removed an unused image", "image", name)
		}

		if err != nil {
			tel.WarnContext(ctx, "removing unused images failed", "error", err)
		}
	}
}

// prune removes each image no container names whose last pull was a retention
// or more before now, and returns their names. containerd frees each one's
// content and snapshots before its removal returns. An image that cannot be
// removed is reported, and the rest are still tried.
func (ns *namespace) prune(ctx context.Context, now time.Time) ([]string, error) {
	ns.pulling.Lock()
	defer ns.pulling.Unlock()

	containers, err := ns.Containers(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing containers: %w", err)
	}

	// An image a container names is kept however long ago it was pulled
	used := make(map[string]bool, len(containers))

	for _, container := range containers {
		info, _ := container.Info(ctx, client.WithoutRefreshedMetadata)
		used[info.Image] = true
	}

	list, err := ns.ImageService().List(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing images: %w", err)
	}

	var (
		removed []string
		errs    []error
	)

	for i := range list {
		name := list[i].Name
		if used[name] || now.Sub(list[i].UpdatedAt) < ns.retention {
			continue
		}

		if err := ns.ImageService().Delete(ctx, name, images.SynchronousDelete()); err != nil {
			errs = append(errs, fmt.Errorf("removing %s: %w", name, err))

			continue
		}

		removed = append(removed, name)
	}

	return removed, errors.Join(errs...)
}

// -------------------------------------------------------------------------
// LIFECYCLE
// -------------------------------------------------------------------------

// Close stops removing images and disconnects from containerd. The
// containers in the namespace, and their workloads, are left as they are.
func (ns *namespace) Close() error {
	ns.stop()

	return ns.Client.Close()
}
