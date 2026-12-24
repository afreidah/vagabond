// -------------------------------------------------------------------------------
// Peer Server Tests
//
// Author: Alex Freidah
//
// Tests servers joined over loopback, with a real agent connected to one of
// them. The other server sees the agent's node, reserves room on it through
// the server holding it, and reaches the node through that server. A server
// that dials itself stops, and a server's nodes leave the view when it goes.
// -------------------------------------------------------------------------------

package nodes

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/afreidah/vagabond/internal/agent"
	"github.com/afreidah/vagabond/internal/agent/agenttest"
	"github.com/afreidah/vagabond/internal/agent/executor/executortest"
	"github.com/afreidah/vagabond/internal/agent/fingerprint"
	"github.com/afreidah/vagabond/internal/agentrpc"
	"github.com/afreidah/vagabond/internal/events"
	"github.com/afreidah/vagabond/internal/testkit"
)

// -------------------------------------------------------------------------
// HELPERS
// -------------------------------------------------------------------------

// testServer is one server's nodes, the broker its events go through, where
// agents and other servers connect to it, and stop, which shuts both
// listeners and every session.
type testServer struct {
	conns  *Conns
	events *events.Broker
	agents string
	peers  string
	stop   context.CancelFunc
}

// startServer serves agents and peers for the server named name until stop
// is called or the test ends.
func startServer(t *testing.T, name string) *testServer {
	t.Helper()

	ctx, stop := context.WithCancel(t.Context())
	t.Cleanup(stop)

	agents, peers := testkit.Loopback(t), testkit.Loopback(t)
	s := &testServer{
		conns: New(nil), events: &events.Broker{}, agents: agents.Addr().String(), peers: peers.Addr().String(), stop: stop,
	}

	s.conns.ShareEvents(s.events)

	go func() { _ = s.conns.Serve(ctx, agents, nil) }()
	go func() { _ = s.conns.ServePeers(ctx, peers, name) }()

	return s
}

// joined starts servers a and b, connects an agent for box1 to a, and has b
// join both, itself included, the way a shared join list would. It returns
// once b sees box1.
func joined(t *testing.T) (a, b *testServer) {
	t.Helper()

	a, b = startServer(t, "a"), startServer(t, "b")

	agenttest.Run(t, &agent.Config{Servers: []string{a.agents}, Pool: "lab", Name: "box1"},
		fingerprint.Node{Architecture: "amd64", CPU: 4000, Memory: 8192}, &executortest.Fake{})

	go func() { _ = b.conns.Join(t.Context(), "b", []string{a.peers, b.peers}, nil) }()

	testkit.Eventually(t, 5*time.Second, "b to see box1", func() bool {
		_, ok := b.conns.Get("box1")

		return ok
	})

	return a, b
}

// -------------------------------------------------------------------------
// TESTS
// -------------------------------------------------------------------------

// The joining server lists the node as a's, with a's numbers, and doesn't
// count it among its own. A server that dials itself keeps the address
// claimed and lists nothing from it.
func TestPeers_ListsTheOtherServersNodes(t *testing.T) {
	a, b := joined(t)

	conn, _ := b.conns.Get("box1")
	if conn.Server != "a" || conn.Node.GetPool() != "lab" {
		t.Errorf("b lists box1 on %q in pool %q, want server a and pool lab", conn.Server, conn.Node.GetPool())
	}

	if cpu, memory := b.conns.Free("box1"); cpu != 4000 || memory != 8192 {
		t.Errorf("b.Free(box1) = %d, %d; want a's 4000, 8192", cpu, memory)
	}

	if len(b.conns.Local()) != 0 || len(a.conns.Local()) != 1 {
		t.Errorf("Local() = %d on a, %d on b; want box1 on a only", len(a.conns.Local()), len(b.conns.Local()))
	}

	if got := b.conns.InPool("lab", agentrpc.ExecutorContainerd); len(got) != 1 {
		t.Errorf("b.InPool(lab) = %d nodes, want box1", len(got))
	}

	b.conns.mu.Lock()
	self, claimed := b.conns.peers[b.peers]
	b.conns.mu.Unlock()

	if !claimed || len(self) != 0 {
		t.Errorf("b's own address: claimed %v with %d nodes, want claimed with none", claimed, len(self))
	}
}

// Room reserved through b is held by a, so a sees it gone and neither server
// can take it again. A refusal reads as a gave it, and releasing through b
// gives the room back on a.
func TestPeers_ReservesThroughTheHolder(t *testing.T) {
	a, b := joined(t)
	ctx := t.Context()

	if err := b.conns.Reserve(ctx, "box1", "first", &agentrpc.Resources{Cpu: 1000, Memory: 8192}); err != nil {
		t.Fatalf("b.Reserve() = %v", err)
	}

	if _, memory := a.conns.Free("box1"); memory != 0 {
		t.Errorf("a.Free(box1) memory = %d after b reserved all of it, want 0", memory)
	}

	if err := a.conns.Reserve(ctx, "box1", "second", &agentrpc.Resources{Memory: 1}); err == nil {
		t.Error("a.Reserve() on room b holds = nil, want refused")
	}

	err := b.conns.Reserve(ctx, "box1", "third", &agentrpc.Resources{Memory: 1})
	if err == nil || !strings.HasPrefix(err.Error(), "node box1 has 3000 millicores and 0 MiB free") {
		t.Errorf("b.Reserve() on a full node = %v, want a's refusal as a gave it", err)
	}

	b.conns.Unreserve(ctx, "box1", "first")

	if _, memory := a.conns.Free("box1"); memory != 8192 {
		t.Errorf("a.Free(box1) memory = %d after b released it, want 8192", memory)
	}
}

// Placements racing from both servers never take more room than the node
// has: two of the eight fit, whichever server asked.
func TestPeers_RacingReservationsFitTheNode(t *testing.T) {
	a, b := joined(t)

	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		fits int
	)

	for i := range 8 {
		on := []*Conns{a.conns, b.conns}[i%2]

		wg.Go(func() {
			if on.Reserve(t.Context(), "box1", testkit.NewID(t).String(), &agentrpc.Resources{Memory: 4096}) == nil {
				mu.Lock()
				fits++
				mu.Unlock()
			}
		})
	}

	wg.Wait()

	if fits != 2 {
		t.Errorf("%d of 8 reservations of 4096 MiB fit an 8192 MiB node, want 2", fits)
	}
}

// Calls and tunnels to box1 from b go through a to the agent: a call reaches
// the agent's executions, and a tunnel reaches its instances, which refuse
// one they don't run. a refuses to relay to a node it doesn't hold.
func TestPeers_RelaysToTheNode(t *testing.T) {
	a, b := joined(t)

	if _, err := a.conns.relay(t.Context(), "box2"); err == nil || !strings.Contains(err.Error(), "not connected to this server") {
		t.Errorf("relay() to a node a doesn't hold = %v, want refused", err)
	}

	conn, _ := b.conns.Get("box1")

	_, err := conn.Executions.Status(t.Context(), &agentrpc.ExecutionRequest{ExecutionId: "nowhere"})
	if status.Code(err) != codes.NotFound {
		t.Errorf("Status() through a = %v, want the agent's NotFound", err)
	}

	if _, err := conn.Session.Tunnel(t.Context(), "nowhere"); err == nil {
		t.Error("Tunnel() to an instance box1 doesn't run = nil, want the agent's refusal")
	}
}

// Room taken on a reaches b, because a sends its node list again each time it
// changes.
func TestPeers_SendsNodesAgainOnChange(t *testing.T) {
	a, b := joined(t)

	if err := a.conns.Reserve(t.Context(), "box1", "local", &agentrpc.Resources{Memory: 4096}); err != nil {
		t.Fatalf("a.Reserve() = %v", err)
	}

	testkit.Eventually(t, 5*time.Second, "b to see the room a reserved", func() bool {
		_, memory := b.conns.Free("box1")

		return memory == 4096
	})
}

// An event written on a reaches a waiter on b, through the stream b watches a
// on.
func TestPeers_CarriesEvents(t *testing.T) {
	a, b := joined(t)

	heard := b.events.Wake(t.Context(), func(e *events.Event) bool { return e.Key == "from-a" })
	a.events.Publish(events.Event{Index: 1, Topic: events.TopicJob, Key: "from-a"})

	select {
	case <-heard:
	case <-time.After(5 * time.Second):
		t.Fatal("b never heard of the event written on a")
	}
}

// When a goes away, b drops a's nodes and can no longer reserve on them.
func TestPeers_DropsAGoneServersNodes(t *testing.T) {
	a, b := joined(t)

	a.stop()

	testkit.Eventually(t, 5*time.Second, "box1 to leave b's view", func() bool {
		_, ok := b.conns.Get("box1")

		return !ok
	})

	if err := b.conns.Reserve(t.Context(), "box1", "late", &agentrpc.Resources{Memory: 1}); err == nil {
		t.Error("b.Reserve() on a gone server's node = nil, want refused")
	}
}
