// -------------------------------------------------------------------------------
// containerd Provider Tests
//
// Author: Alex Freidah
//
// Real agents over TCP, with fake executors, served by the node set the
// provider reads: capabilities following the nodes in placement order, the
// room a reservation holds, a node that leaves mid-run, workloads a returning
// node is told to release, and output streamed back.
// -------------------------------------------------------------------------------

package pool

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/hcl/v2"
	"google.golang.org/protobuf/proto"

	"github.com/afreidah/vagabond/internal/agent"
	"github.com/afreidah/vagabond/internal/agent/agenttest"
	"github.com/afreidah/vagabond/internal/agent/executor"
	"github.com/afreidah/vagabond/internal/agent/executor/executortest"
	"github.com/afreidah/vagabond/internal/agent/fingerprint"
	"github.com/afreidah/vagabond/internal/agentrpc"
	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/nodes"
	"github.com/afreidah/vagabond/internal/plugin"
	"github.com/afreidah/vagabond/internal/testkit"
)

// -------------------------------------------------------------------------
// HARNESS
// -------------------------------------------------------------------------

// harness is a node set serving agents on a real port, and a provider over
// them named homelab.
type harness struct {
	conns   *nodes.Conns
	pool    *Provider
	address string
}

// newHarness serves agents into a node set, answering each registration with
// what answer says to release and cancel.
func newHarness(t *testing.T, answer nodes.Answer) *harness {
	t.Helper()

	listener := testkit.Loopback(t)
	conns := nodes.New(nil)

	go func() { _ = conns.Serve(t.Context(), listener, answer) }()

	return &harness{conns: conns, pool: provider(t, TypeContainerd, "", conns), address: listener.Addr().String()}
}

// provider builds homelab of providerType over conns from a config block's
// source, which may be empty.
func provider(t *testing.T, providerType, src string, conns *nodes.Conns) *Provider {
	t.Helper()

	var body hcl.Body

	if src != "" {
		body = testkit.Body(t, src)
	}

	p, diags := New("homelab", providerType, body, conns, nil)
	if diags.HasErrors() {
		t.Fatalf("New() = %s", diags.Error())
	}

	return p
}

// join runs an agent named name with the given memory in the pool until the
// returned function stops it.
func (h *harness) join(t *testing.T, name string, memory int64, exec *executortest.Fake) func() {
	t.Helper()

	stop := agenttest.Run(t, &agent.Config{Servers: []string{h.address}, Pool: "homelab", Name: name},
		fingerprint.Node{Architecture: "amd64", CPU: 8000, Memory: memory}, exec)

	testkit.Eventually(t, 5*time.Second, name+" to join", func() bool {
		_, ok := h.conns.Get(name)

		return ok
	})

	return stop
}

// task is a container task declaring memory MiB.
func task(t *testing.T, memory int) *job.Task {
	t.Helper()

	return &job.Task{
		Name:      "work",
		Driver:    job.DriverContainer,
		Config:    &job.RawBlock{Body: testkit.Body(t, `image = "alpine:3.20"`)},
		Resources: &job.Resources{CPU: new(500), Memory: new(memory)},
	}
}

// place reserves room on node and submits a task declaring memory MiB there,
// as dispatch does.
func (h *harness) place(t *testing.T, node string, memory int) execution.ID {
	t.Helper()

	return h.submit(t, node, task(t, memory))
}

// submit reserves room on node for work and submits it there, as dispatch
// does.
func (h *harness) submit(t *testing.T, node string, work *job.Task) execution.ID {
	t.Helper()

	id := testkit.NewID(t)
	on := h.pool.Target(node)

	if err := on.(plugin.Reserver).Reserve(t.Context(), id, work); err != nil {
		t.Fatalf("Reserve() = %v", err)
	}

	if _, err := on.Submit(t.Context(), id, work); err != nil {
		t.Fatalf("Submit() = %v", err)
	}

	return id
}

// members is the provider's live members by name, in order.
func (h *harness) members(t *testing.T) []string {
	t.Helper()

	caps, err := h.pool.LiveCapabilities()
	if err != nil {
		t.Fatalf("LiveCapabilities() = %v", err)
	}

	names := make([]string, 0, len(caps.Members))
	for i := range caps.Members {
		names = append(names, caps.Members[i].Name)
	}

	return names
}

// freeMemory is a node's free memory as admission sees it.
func (h *harness) freeMemory(t *testing.T, name string) int {
	t.Helper()

	caps, err := h.pool.LiveCapabilities()
	if err != nil {
		t.Fatalf("LiveCapabilities() = %v", err)
	}

	for i := range caps.Members {
		if caps.Members[i].Name == name {
			return *caps.Members[i].Capabilities.MaxResources.Memory
		}
	}

	t.Fatalf("no member %s", name)

	return 0
}

// -------------------------------------------------------------------------
// CONFIGURATION
// -------------------------------------------------------------------------

// The block is optional: the pool defaults to the label and placement to
// spread, and an unknown placement is refused.
func TestNew_Config(t *testing.T) {
	if p := provider(t, TypeContainerd, "", nodes.New(nil)); p.cfg.Pool != "homelab" || p.cfg.Placement != PlacementSpread {
		t.Errorf("defaults = %+v, want pool homelab and spread", p.cfg)
	}

	if p := provider(t, TypeFirecracker, "pool = \"lab\"\nplacement = \"pack\"", nodes.New(nil)); p.cfg.Pool != "lab" || p.cfg.Placement != PlacementPack {
		t.Errorf("config = %+v, want pool lab and pack", p.cfg)
	}

	for _, src := range []string{`placement = "random"`, `colour = "red"`, `idle = "0s"`, `idle = "soon"`} {
		if p, diags := New("homelab", TypeContainerd, testkit.Body(t, src), nodes.New(nil), nil); p != nil || !diags.HasErrors() {
			t.Errorf("New(%s) = %v, %s; want refused", src, p, diags.Error())
		}
	}
}

// -------------------------------------------------------------------------
// CAPABILITIES
// -------------------------------------------------------------------------

// An empty pool is an error, which marks it unhealthy; a node joining makes it
// a member at once.
func TestPool_CapabilitiesFollowNodes(t *testing.T) {
	h := newHarness(t, nil)

	if _, err := h.pool.LiveCapabilities(); err == nil {
		t.Error("an empty pool reported capabilities")
	}

	h.join(t, "box1", 4096, &executortest.Fake{})

	caps, err := h.pool.Capabilities(t.Context())
	if err != nil || len(caps.Members) != 1 || caps.Members[0].Name != "box1" || h.pool.Name() != "homelab" {
		t.Fatalf("Capabilities() of %s = %+v, %v; want box1 as a member", h.pool.Name(), caps, err)
	}

	member := &caps.Members[0].Capabilities
	if !slices.Contains(member.Architectures, job.ArchAMD64) || *member.MaxResources.Memory != 4096 ||
		member.Isolation != plugin.IsolationContainer || !member.Features.Has(plugin.FeatureFiles) {
		t.Errorf("member = %+v", member)
	}

	// Admission sizes an undeclared task as placement does.
	if member.DefaultResources != defaultResources {
		t.Errorf("default resources = %+v, want %+v", member.DefaultResources, defaultResources)
	}
}

// A node whose agent reports the executor unavailable is no member, and a
// pool with none left is an error naming why, which marks it unhealthy.
func TestPool_SkipsAnUnavailableExecutor(t *testing.T) {
	h := newHarness(t, nil)

	h.join(t, "box1", 4096, &executortest.Fake{})
	h.join(t, "box2", 4096, &executortest.Fake{})

	// As the agent reports it, on the session it registered on
	down := func(name string) {
		conn, _ := h.conns.Get(name)
		node := proto.CloneOf(conn.Node)
		node.Executors[0].Unavailable = "containerd does not answer"
		h.conns.Report(node, conn.Session)
	}

	down("box2")

	caps, err := h.pool.LiveCapabilities()
	if err != nil || len(caps.Members) != 1 || caps.Members[0].Name != "box1" {
		t.Fatalf("LiveCapabilities() = %+v, %v; want box1 alone", caps, err)
	}

	down("box1")

	if _, err := h.pool.LiveCapabilities(); err == nil || !strings.Contains(err.Error(), `no node in pool "homelab" has containerd available`) {
		t.Errorf("LiveCapabilities() with every node's executor unavailable = %v, want it unhealthy", err)
	}
}

// A firecracker provider is made of the pool's nodes running firecracker
// alone. It publishes their isolation and room after the microVM's overhead
// and its share per GiB, charges both when it reserves, and names its executor
// to the node. 4048 MiB charges 4048 + 32 + 16, the whole node.
func TestPool_FirecrackerTakesItsNodesAndOverhead(t *testing.T) {
	h := newHarness(t, nil)
	vm := &executortest.Fake{Name: TypeFirecracker, Overhead: &agentrpc.Resources{Memory: 32}, OverheadPerGiB: 4}

	h.join(t, "box1", 4096, &executortest.Fake{})
	h.join(t, "box2", 4096, vm)

	micro := provider(t, TypeFirecracker, "", h.conns)

	caps, err := micro.LiveCapabilities()
	if err != nil || len(caps.Members) != 1 || caps.Members[0].Name != "box2" {
		t.Fatalf("LiveCapabilities() = %+v, %v; want box2 alone", caps, err)
	}

	member := &caps.Members[0].Capabilities
	if *member.MaxResources.Memory != 4048 || member.Isolation != plugin.IsolationVM {
		t.Errorf("member = %+v, want 4048 MiB of room and vm isolation", member)
	}

	id := testkit.NewID(t)
	on := micro.Target("box2")

	if err := on.(plugin.Reserver).Reserve(t.Context(), id, task(t, 4048)); err != nil {
		t.Fatalf("Reserve() = %v", err)
	}

	if _, memory := h.conns.Free("box2"); memory != 0 {
		t.Errorf("free after reserving 4048 MiB with its overhead = %d MiB, want 0", memory)
	}

	if _, err := on.Submit(t.Context(), id, task(t, 4048)); err != nil {
		t.Fatalf("Submit() = %v", err)
	}

	if got := vm.Workload(id.String()).GetExecutor(); got != TypeFirecracker {
		t.Errorf("the node was sent a workload for %q, want %q", got, TypeFirecracker)
	}
}

// A submission's rendered files reach the node with the workload, as they
// were rendered.
func TestPool_FilesReachTheNode(t *testing.T) {
	h := newHarness(t, nil)
	exec := &executortest.Fake{}
	h.join(t, "box1", 4096, exec)

	id := testkit.NewID(t)
	on := h.pool.Target("box1")
	rendered := task(t, 512).WithRendered(job.Rendered{
		Files: []job.RenderedFile{{Path: "secrets/ca.pem", Content: "pem", Mode: 0o600}},
	})

	if err := on.(plugin.Reserver).Reserve(t.Context(), id, rendered); err != nil {
		t.Fatalf("Reserve() = %v", err)
	}

	if _, err := on.Submit(t.Context(), id, rendered); err != nil {
		t.Fatalf("Submit() = %v", err)
	}

	files := exec.Workload(id.String()).GetFiles()
	if len(files) != 1 || files[0].GetPath() != "secrets/ca.pem" || string(files[0].GetContent()) != "pem" || files[0].GetMode() != 0o600 {
		t.Errorf("the node was sent files %v, want secrets/ca.pem as rendered", files)
	}
}

// A node whose executor keeps caches is a member that does, one whose does not
// is not, and a submission's resolved cache reaches the node as it resolved.
func TestPool_CachesReachTheNode(t *testing.T) {
	h := newHarness(t, nil)
	exec := &executortest.Fake{Caches: true}
	h.join(t, "box1", 4096, exec)
	h.join(t, "box2", 2048, &executortest.Fake{})

	caps, err := h.pool.LiveCapabilities()
	if err != nil || len(caps.Members) != 2 {
		t.Fatalf("LiveCapabilities() = %+v, %v; want two members", caps, err)
	}

	for i := range caps.Members {
		m := &caps.Members[i]
		if keeps := m.Capabilities.Features.Has(plugin.FeatureCaches); keeps != (m.Name == "box1") {
			t.Errorf("%s keeps caches = %t, want only box1 to", m.Name, keeps)
		}
	}

	transfer := &job.CacheTransfer{
		Paths: []string{"/go/pkg/mod"}, Key: "go-b", Restored: "go-a", RestoreURL: "http://s3/get", SaveURL: "http://s3/put",
	}

	id := h.submit(t, "box1", task(t, 512).WithCache(transfer))

	got := exec.Workload(id.String()).GetCache()
	if !slices.Equal(got.GetPaths(), transfer.Paths) || got.GetKey() != "go-b" || got.GetRestored() != "go-a" ||
		got.GetRestoreUrl() != "http://s3/get" || got.GetSaveUrl() != "http://s3/put" {
		t.Errorf("the node was sent cache %v, want %+v", got, transfer)
	}

	if other := exec.Workload(h.place(t, "box1", 512).String()).GetCache(); other != nil {
		t.Errorf("a task without a cache sent %v, want none", other)
	}
}

// Members are listed most free memory first under spread, least under pack.
func TestPool_PlacementOrdersNodes(t *testing.T) {
	h := newHarness(t, nil)
	h.join(t, "small", 2048, &executortest.Fake{})
	h.join(t, "big", 8192, &executortest.Fake{})

	if got := h.members(t); !slices.Equal(got, []string{"big", "small"}) {
		t.Errorf("spread members = %v, want big first", got)
	}

	h.pool.cfg.Placement = PlacementPack

	if got := h.members(t); !slices.Equal(got, []string{"small", "big"}) {
		t.Errorf("pack members = %v, want small first", got)
	}
}

// A full node publishes zero room, a limit admission enforces, not an absent
// one it would read as unlimited.
func TestPool_FullNodePublishesZeroRoom(t *testing.T) {
	h := newHarness(t, nil)
	h.join(t, "box1", 4096, &executortest.Fake{})

	h.place(t, "box1", 4096)

	caps, err := h.pool.LiveCapabilities()
	if err != nil {
		t.Fatalf("LiveCapabilities() = %v", err)
	}

	room := caps.Members[0].Capabilities.MaxResources
	if room.Memory == nil || *room.Memory != 0 {
		t.Errorf("room = %+v; want a memory limit of zero", room)
	}
}

// -------------------------------------------------------------------------
// ROOM
// -------------------------------------------------------------------------

// A reservation takes room until the node reports the workload, which then
// takes it until released; a node without the room, or not connected, is
// ErrNoRoom.
func TestPool_RoomIsTakenAndReturned(t *testing.T) {
	h := newHarness(t, nil)
	h.join(t, "box1", 4096, &executortest.Fake{})

	id := h.place(t, "box1", 3072)

	if free := h.freeMemory(t, "box1"); free != 1024 {
		t.Errorf("free after placing = %d MiB, want 1024", free)
	}

	refused := []string{"box1", "gone"}
	for _, node := range refused {
		err := h.pool.Target(node).(plugin.Reserver).Reserve(t.Context(), testkit.NewID(t), task(t, 2048))
		if !errors.Is(err, plugin.ErrNoRoom) {
			t.Errorf("Reserve() on %s = %v, want ErrNoRoom", node, err)
		}
	}

	if err := h.pool.Target("box1").(plugin.Releaser).Release(t.Context(), id); err != nil {
		t.Fatalf("Release() = %v", err)
	}

	testkit.Eventually(t, 5*time.Second, "the room to come back", func() bool { return h.freeMemory(t, "box1") == 4096 })
}

// A node that refuses a submission, here for room its own count lacks, gives
// the reservation back, and so does a task that names no image, which fails
// as internal before anything is sent.
func TestPool_RefusedSubmissionUnreserves(t *testing.T) {
	h := newHarness(t, nil)
	h.join(t, "box1", 4096, &executortest.Fake{})

	on := h.pool.Target("box1")

	noImage := task(t, 1024)
	noImage.Config = &job.RawBlock{Body: hcl.EmptyBody()}

	submissions := map[string]struct {
		task     *job.Task
		internal bool
	}{
		"past the node's size": {task(t, 8192), false},
		"with no image":        {noImage, true},
	}

	for name, s := range submissions {
		id := testkit.NewID(t)

		if err := on.(plugin.Reserver).Reserve(t.Context(), id, task(t, 1024)); err != nil {
			t.Fatalf("Reserve() = %v", err)
		}

		_, err := on.Submit(t.Context(), id, s.task)
		if err == nil || plugin.Reroutable(err) == s.internal {
			t.Errorf("Submit() %s = %v, want internal %t", name, err, s.internal)
		}

		if free := h.freeMemory(t, "box1"); free != 4096 {
			t.Errorf("free after the submission %s = %d MiB, want all of it", name, free)
		}
	}
}

// A workload the node finds no node could run, such as one with an image
// reference that does not parse, fails as internal rather than moving on.
func TestPool_AWorkloadNoNodeCouldRunStays(t *testing.T) {
	h := newHarness(t, nil)
	h.join(t, "box1", 4096, &executortest.Fake{Pull: func(context.Context, string) error {
		return fmt.Errorf("%w: image %q", executor.ErrInvalid, "Not A Reference")
	}})

	_, err := h.pool.Target("box1").Submit(t.Context(), testkit.NewID(t), task(t, 1024))
	if failure, ok := errors.AsType[*plugin.Error](err); !ok || failure.Class != plugin.ClassInternal {
		t.Errorf("Submit() = %v, want an internal failure", err)
	}
}

// -------------------------------------------------------------------------
// EXECUTIONS
// -------------------------------------------------------------------------

// A node that leaves mid-run cannot answer for its executions, which leaves
// them lost to the runner; releasing one waits for the node to return.
func TestPool_NodeLeavingMidRun(t *testing.T) {
	h := newHarness(t, nil)
	stop := h.join(t, "box1", 4096, &executortest.Fake{})

	id := h.place(t, "box1", 1024)
	on := h.pool.Target("box1")

	st, err := on.Status(t.Context(), id)
	if err != nil || st.State != execution.StateRunning || st.ProviderID != id.String() {
		t.Fatalf("Status() = %+v, %v; want running", st, err)
	}

	stop()
	testkit.Eventually(t, 5*time.Second, "box1 to leave", func() bool { _, ok := h.conns.Get("box1"); return !ok })

	if _, err := on.Status(t.Context(), id); !plugin.Reroutable(err) {
		t.Errorf("Status() of a gone node = %v, want an infrastructure failure", err)
	}

	if _, err := on.Result(t.Context(), id); !plugin.Reroutable(err) {
		t.Errorf("Result() of a gone node = %v, want an infrastructure failure", err)
	}

	if err := on.Cancel(t.Context(), id); !plugin.Reroutable(err) {
		t.Errorf("Cancel() of a gone node = %v, want an infrastructure failure", err)
	}

	if err := on.(plugin.Releaser).Release(t.Context(), id); err != nil {
		t.Errorf("Release() of a gone node = %v, want it left to the node", err)
	}
}

// A node registering with workloads the server has no use for is told to
// release them, and with ones past a drain deadline to cancel them, and does;
// the rest it keeps running. One it cannot cancel, named first, does not stop
// the others.
func TestPool_AnswersAreApplied(t *testing.T) {
	answer := func(_ context.Context, report *agentrpc.NodeRegisterRequest) *agentrpc.NodeRegisterResponse {
		out := &agentrpc.NodeRegisterResponse{Cancel: []string{"gone"}}

		for _, h := range report.GetHeld() {
			switch id := h.GetExecutionId(); {
			case strings.HasPrefix(id, "old-"):
				out.Release = append(out.Release, id)
			case strings.HasPrefix(id, "late-"):
				out.Cancel = append(out.Cancel, id)
			}
		}

		return out
	}

	h := newHarness(t, answer)
	exec := &executortest.Fake{}

	for _, id := range []string{"old-1", "late-1", "kept"} {
		_ = exec.Submit(t.Context(), id, &agentrpc.Workload{})
	}

	h.join(t, "box1", 4096, exec)

	testkit.Eventually(t, 5*time.Second, "old-1 to be released", func() bool { return exec.Workload("old-1") == nil })
	testkit.Eventually(t, 5*time.Second, "late-1 to be cancelled", func() bool {
		st, err := exec.Status(t.Context(), "late-1")

		return err == nil && st.GetState() == string(execution.StateCancelled)
	})

	if st, err := exec.Status(t.Context(), "kept"); err != nil || st.GetState() != string(execution.StateRunning) {
		t.Errorf("kept = %v, %v; want it still running", st, err)
	}
}

// Results and cancellation reach the node; output is captured from it, the
// stream ending with the workload, and a capture made again adds only what
// the log lacks. A node that no longer holds the execution answers unknown,
// and a log that fails is internal.
func TestPool_Executions(t *testing.T) {
	h := newHarness(t, nil)
	exec := &executortest.Fake{Output: "hello world\n"}
	h.join(t, "box1", 4096, exec)

	id := h.place(t, "box1", 1024)
	on := h.pool.Target("box1")

	if err := on.Cancel(t.Context(), id); err != nil {
		t.Fatalf("Cancel() = %v", err)
	}

	if res, err := on.Result(t.Context(), id); err != nil || res.ExitCode == nil || *res.ExitCode != 0 {
		t.Errorf("Result() = %+v, %v; want exit code 0", res, err)
	}

	capturer := on.(plugin.LogCapturer)

	logs := &plugin.MemoryLog{}

	if err := capturer.CaptureLogs(t.Context(), id, logs, plugin.Finished()); err != nil || logs.String() != "hello world\n" {
		t.Errorf("CaptureLogs() = %q, %v; want the node's output", logs.String(), err)
	}

	resumed := &plugin.MemoryLog{}
	_, _ = resumed.Write([]byte("hello "))

	if err := capturer.CaptureLogs(t.Context(), id, resumed, plugin.Finished()); err != nil || resumed.String() != "hello world\n" {
		t.Errorf("CaptureLogs() of a log holding the start = %q, %v; want the rest added", resumed.String(), err)
	}

	err := capturer.CaptureLogs(t.Context(), id, &plugin.BrokenLog{}, plugin.Finished())
	if failure, ok := errors.AsType[*plugin.Error](err); !ok || failure.Class != plugin.ClassInternal {
		t.Errorf("CaptureLogs() into a failing log = %v, want an internal failure", err)
	}

	// The node lets the workload go while its record still names the node.
	_ = exec.Release(t.Context(), id.String())

	if err := capturer.CaptureLogs(t.Context(), id, &plugin.MemoryLog{}, plugin.Finished()); !errors.Is(err, plugin.ErrUnknownExecution) {
		t.Errorf("CaptureLogs() of a released workload = %v, want ErrUnknownExecution", err)
	}

	if _, err := on.Status(t.Context(), id); !errors.Is(err, plugin.ErrUnknownExecution) {
		t.Errorf("Status() of a released workload = %v, want ErrUnknownExecution", err)
	}

	gone := h.pool.Target("gone").(plugin.LogCapturer)
	if err := gone.CaptureLogs(t.Context(), id, &plugin.MemoryLog{}, plugin.Finished()); !plugin.Reroutable(err) {
		t.Errorf("CaptureLogs() on a node not connected = %v, want an infrastructure failure", err)
	}
}

// The node's stream ends with the workload, and the capture then waits for
// the run to be seen over, or its context to end.
func TestPool_CaptureWaitsForTheEnd(t *testing.T) {
	h := newHarness(t, nil)
	h.join(t, "box1", 4096, &executortest.Fake{Output: "done\n"})

	id := h.place(t, "box1", 1024)

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()

	logs := &plugin.MemoryLog{}

	err := h.pool.Target("box1").(plugin.LogCapturer).CaptureLogs(ctx, id, logs, make(chan struct{}))
	if !errors.Is(err, context.DeadlineExceeded) || logs.String() != "done\n" {
		t.Errorf("CaptureLogs() = %q, %v; want the output, then the context's end", logs.String(), err)
	}
}

// Output a node kept only the end of is captured from where that end begins,
// placed there.
func TestPool_OutputKeptOnlyFromItsEnd(t *testing.T) {
	h := newHarness(t, nil)
	exec := &executortest.Fake{Output: "dropped|the end\n", Start: int64(len("dropped|"))}
	h.join(t, "box1", 4096, exec)

	id := h.place(t, "box1", 1024)
	logs := &plugin.MemoryLog{}

	err := h.pool.Target("box1").(plugin.LogCapturer).CaptureLogs(t.Context(), id, logs, plugin.Finished())
	if err != nil || logs.String() != "the end\n" || logs.Start() != exec.Start {
		t.Errorf("CaptureLogs() = %q from %d, %v; want the end from %d", logs.String(), logs.Start(), err, exec.Start)
	}
}
