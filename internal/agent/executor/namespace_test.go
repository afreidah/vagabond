//go:build containerd

// -------------------------------------------------------------------------------
// containerd Namespace Tests
//
// Author: Alex Freidah
//
// Containers and image removal on the containerd the executor test environment
// starts, in a namespace of these tests' own, so a removal never takes an
// image another test is using. Time is moved by the now each prune is given.
// -------------------------------------------------------------------------------

package executor

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/containerd/containerd/v2/core/containers"
	"github.com/containerd/containerd/v2/core/images"
	"github.com/containerd/containerd/v2/pkg/oci"
	"github.com/containerd/errdefs"

	"github.com/afreidah/vagabond/internal/testkit"
)

// -------------------------------------------------------------------------
// HELPERS
// -------------------------------------------------------------------------

// imagesNamespace is where the image tests pull and remove images.
const imagesNamespace = "vagabond-test-images"

// testNamespace connects to the test environment's containerd in the image
// tests' namespace, keeping images for retention, or skips when there is none.
func testNamespace(t *testing.T, retention time.Duration) *namespace {
	t.Helper()

	ns, err := connect(newTestExecutor(t).cfg.Socket, imagesNamespace, retention, nil)
	if err != nil {
		t.Fatalf("connect() = %v", err)
	}

	t.Cleanup(func() { _ = ns.Close() })
	owned(t, ns, imagesNamespace)

	return ns
}

// owned creates the namespace name, ns's own, and deletes it when the test
// ends, with every image left in it once the test's containers are gone.
func owned(t *testing.T, ns *namespace, name string) {
	t.Helper()

	namespaces := ns.NamespaceService()
	if err := namespaces.Create(t.Context(), name, nil); err != nil && !errdefs.IsAlreadyExists(err) {
		t.Fatalf("creating namespace %s: %v", name, err)
	}

	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = ns.prune(ctx, time.Now().Add(ns.retention))
		_ = namespaces.Delete(ctx, name)
	})
}

// made makes a container of the test image under an ID starting with prefix,
// deleted when the test ends, and returns the image the container names.
func made(t *testing.T, ns *namespace, prefix string) (string, images.Image) {
	t.Helper()

	id := prefix + "-" + time.Now().Format("150405.000")

	container, err := ns.create(t.Context(), id, workload(0, "true"), rootfs{}, nil)
	if err != nil {
		t.Fatalf("create() = %v", err)
	}

	t.Cleanup(func() { _ = ns.delete(context.Background(), id) })

	info, err := container.Info(t.Context())
	if err != nil {
		t.Fatalf("reading the container: %v", err)
	}

	image, err := ns.ImageService().Get(t.Context(), info.Image)
	if err != nil {
		t.Fatalf("the image the container names, %q: %v", info.Image, err)
	}

	return id, image
}

// unused makes a container of the test image and deletes it again, leaving
// the image named by no container, and returns the image.
func unused(t *testing.T, ns *namespace, prefix string) images.Image {
	t.Helper()

	id, image := made(t, ns, prefix)
	if err := ns.delete(t.Context(), id); err != nil {
		t.Fatalf("delete() = %v", err)
	}

	return image
}

// -------------------------------------------------------------------------
// CONTAINERS
// -------------------------------------------------------------------------

// A container that cannot be made leaves no snapshot behind, so a retry
// under the same ID starts clean.
func TestNamespace_AFailedCreateLeavesNothing(t *testing.T) {
	ns := testNamespace(t, time.Hour)
	id := "exec-image-refused-" + time.Now().Format("150405.000")

	refuse := func(context.Context, oci.Client, *containers.Container, *oci.Spec) error {
		return errors.New("refused")
	}

	if _, err := ns.create(t.Context(), id, workload(0, "true"), rootfs{}, []oci.SpecOpts{refuse}); err == nil {
		_ = ns.delete(context.Background(), id)
		t.Fatal("create() = nil, want the spec's refusal")
	}

	if _, err := ns.SnapshotService("").Stat(t.Context(), id); !errdefs.IsNotFound(err) {
		t.Errorf("reading the snapshot after a failed create = %v, want NotFound", err)
	}
}

// A container whose task is still there is not deleted from under it.
func TestNamespace_DeleteRefusesAContainerWithATask(t *testing.T) {
	c := newTestExecutor(t)
	id := "exec-delete-running-" + time.Now().Format("150405.000")

	run(t, c, id, "sleep 30", 0)

	if err := c.containerd.delete(t.Context(), id); err == nil || !strings.Contains(err.Error(), "deleting the container") {
		t.Errorf("delete() of a running workload = %v, want it refused", err)
	}
}

// -------------------------------------------------------------------------
// IMAGES
// -------------------------------------------------------------------------

// An image pulled within the retention is kept, though no container names it.
func TestNamespace_KeepsARecentlyUsedImage(t *testing.T) {
	ns := testNamespace(t, time.Hour)

	unused(t, ns, "exec-image-recent")

	if removed, err := ns.prune(t.Context(), time.Now()); err != nil || len(removed) > 0 {
		t.Errorf("prune() = %v, %v; want nothing removed", removed, err)
	}
}

// An image a container names is kept however long ago it was pulled.
func TestNamespace_KeepsAnImageInUse(t *testing.T) {
	ns := testNamespace(t, time.Hour)

	made(t, ns, "exec-image-in-use")

	if removed, err := ns.prune(t.Context(), time.Now().Add(2*ns.retention)); err != nil || len(removed) > 0 {
		t.Errorf("prune() = %v, %v; want nothing removed", removed, err)
	}
}

// An image no container names and nothing has pulled within the retention is
// removed, and its content with it.
func TestNamespace_RemovesAnExpiredImage(t *testing.T) {
	ns := testNamespace(t, time.Hour)
	image := unused(t, ns, "exec-image-expired")

	removed, err := ns.prune(t.Context(), time.Now().Add(2*ns.retention))
	if err != nil || !slices.Equal(removed, []string{image.Name}) {
		t.Fatalf("prune() = %v, %v; want %s removed", removed, err, image.Name)
	}

	if _, err := ns.ImageService().Get(t.Context(), image.Name); !errdefs.IsNotFound(err) {
		t.Errorf("reading the image after prune = %v, want NotFound", err)
	}

	if _, err := ns.ContentStore().Info(t.Context(), image.Target.Digest); !errdefs.IsNotFound(err) {
		t.Errorf("reading its content after prune = %v, want NotFound", err)
	}
}

// The sweep removes an image once it has gone unused past the retention, on
// its own, and logs each one.
func TestNamespace_SweepLogsWhatItRemoves(t *testing.T) {
	ns := testNamespace(t, time.Nanosecond)
	image := unused(t, ns, "exec-image-swept")
	logs := sweeping(t, ns)

	testkit.Eventually(t, 30*time.Second, "the image removed", func() bool {
		return strings.Contains(logs.String(), "removed an unused image") && strings.Contains(logs.String(), image.Name)
	})
}
