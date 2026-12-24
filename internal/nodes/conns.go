// -------------------------------------------------------------------------------
// Node Connections
//
// Author: Alex Freidah
//
// Tracks every agent node this server can use: the ones connected to it, and
// the ones connected to the other servers it has joined. For each node it
// keeps the agent's latest report and a client for calling it. It also counts
// how much room each local node has left, including room reserved for
// workloads the node hasn't reported yet. Room on another server's node is
// reserved by asking that server, so only one server ever counts a node.
// -------------------------------------------------------------------------------

package nodes

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/status"

	"github.com/afreidah/vagabond/internal/agentrpc"
	"github.com/afreidah/vagabond/internal/events"
	"github.com/afreidah/vagabond/internal/telemetry"
)

// reservationTTL limits how long a reservation lasts if the node never reports
// the workload, so one lost to a failed call can't hold room forever.
const reservationTTL = 2 * time.Minute

// -------------------------------------------------------------------------
// TYPES
// -------------------------------------------------------------------------

// Conn is one node. Session identifies the agent's connection, which changes
// when the agent reconnects. For a node connected to another server, Server
// is that server's name and Session sends everything through it. holder is
// the client for that server, and free is the room it last reported. Both are
// unset for local nodes.
type Conn struct {
	Node        *agentrpc.NodeRegisterRequest
	Executions  agentrpc.AgentExecutionsClient
	Address     string
	Established time.Time
	Session     *agentrpc.Session
	Server      string

	holder agentrpc.PeerClient
	free   *agentrpc.Resources
}

// Conns holds the nodes connected to this server, the room reserved on them,
// and the nodes each other server last reported. peers is keyed by the
// address the other server was dialled at, then by node name.
//
// changed is closed, and replaced with a new channel, each time a local node
// or its room changes. Every stream to another server waits on it and sends
// the node list again when it closes. events is where this server's events
// come from and where other servers' events go; it is nil until the server
// shares its events with ShareEvents.
type Conns struct {
	now func() time.Time
	tel *telemetry.Telemetry

	mu       sync.Mutex
	conns    map[string]*Conn
	reserved map[string]reservation
	peers    map[string]map[string]*Conn
	changed  chan struct{}
	events   Events
}

// Events is how this server and the servers it has joined trade events. Feed
// returns the events this server writes, to send to the others, and Relay
// passes on the events another server sent.
type Events interface {
	Feed(ctx context.Context) <-chan events.Event
	Relay(evs ...events.Event)
}

// reservation is room set aside on a node for an execution the node hasn't
// reported yet.
type reservation struct {
	node string
	need *agentrpc.Resources
	at   time.Time
}

// -------------------------------------------------------------------------
// CONSTRUCTOR
// -------------------------------------------------------------------------

// New returns an empty set of nodes. It logs agents and servers connecting
// and leaving through tel, and traces calls made to them, or does neither
// when tel is nil.
func New(tel *telemetry.Telemetry) *Conns {
	return &Conns{
		now: time.Now, tel: tel.Named("nodes"),
		conns: make(map[string]*Conn), reserved: make(map[string]reservation),
		peers: make(map[string]map[string]*Conn), changed: make(chan struct{}),
	}
}

// ShareEvents has the streams to other servers carry events as well as
// nodes: this server's own events go out, and theirs are relayed into ev.
// Call it before joining or serving peers.
func (c *Conns) ShareEvents(ev Events) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.events = ev
}

// -------------------------------------------------------------------------
// CHANGES
// -------------------------------------------------------------------------

// Report records what a node reported on session. The first report adds the
// node, and later ones on the same session update it. A report on a new
// session means the agent reconnected, so it replaces the old connection and
// closes it. A workload the node reports is already counted in its numbers,
// so its reservation is dropped. It returns true when the node wasn't
// connected to this server before.
func (c *Conns) Report(node *agentrpc.NodeRegisterRequest, session *agentrpc.Session) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	defer c.touch()

	for _, h := range node.GetHeld() {
		delete(c.reserved, h.GetExecutionId())
	}

	name := node.GetName()
	old, known := c.conns[name]

	// Replaced, not modified, since readers hold the old entry unlocked.
	if known && old.Session == session {
		updated := *old
		updated.Node = node
		c.conns[name] = &updated

		return false
	}

	if known {
		_ = old.Session.Close()
	}

	c.conns[name] = &Conn{
		Node:        node,
		Executions:  agentrpc.NewAgentExecutionsClient(session.Peer()),
		Address:     session.RemoteAddr().String(),
		Established: c.now(),
		Session:     session,
	}

	return !known
}

// Remove forgets the nodes connected on session, returning their names.
func (c *Conns) Remove(session *agentrpc.Session) []string {
	c.mu.Lock()
	defer c.mu.Unlock()

	var removed []string

	for name, conn := range c.conns {
		// A node already reconnected on a new session outlives its old one.
		if conn.Session == session {
			delete(c.conns, name)
			removed = append(removed, name)
		}
	}

	if len(removed) > 0 {
		c.touch()
	}

	return removed
}

// touch tells every stream to another server that the local nodes or their
// room changed, by closing the channel the streams wait on and making a new
// one for the next change. The caller holds mu.
func (c *Conns) touch() {
	close(c.changed)
	c.changed = make(chan struct{})
}

// -------------------------------------------------------------------------
// ROOM
// -------------------------------------------------------------------------

// Reserve sets aside need on node for execution id, or returns why it can't.
// For a local node, the check and the reservation happen under one lock, so
// two placements can't both take the last room. For a node on another server,
// that server does the same check.
func (c *Conns) Reserve(ctx context.Context, node, id string, need *agentrpc.Resources) error {
	if holder := c.holder(node); holder != nil {
		_, err := holder.Reserve(ctx, &agentrpc.PeerReservation{Node: node, ExecutionId: id, Need: need})

		return peerError(err)
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	return c.reserve(node, id, need)
}

// reserve is Reserve for a local node. The caller holds mu.
func (c *Conns) reserve(node, id string, need *agentrpc.Resources) error {
	conn, ok := c.conns[node]
	if !ok {
		return fmt.Errorf("node %s is not connected", node)
	}

	cpu, memory := c.free(conn)
	if need.GetCpu() > cpu || need.GetMemory() > memory {
		return fmt.Errorf("node %s has %d millicores and %d MiB free; the task needs %d and %d",
			node, max(cpu, 0), max(memory, 0), need.GetCpu(), need.GetMemory())
	}

	c.reserved[id] = reservation{node: node, need: need, at: c.now()}
	c.touch()

	return nil
}

// Unreserve releases the room set aside for id on node. If the server holding
// the node can't be reached, the reservation expires there after
// reservationTTL.
func (c *Conns) Unreserve(ctx context.Context, node, id string) {
	if holder := c.holder(node); holder != nil {
		// Runs even when ctx was cancelled, as after a cancelled submit
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), peerCallTimeout)
		defer cancel()

		_, _ = holder.Unreserve(ctx, &agentrpc.PeerReservation{Node: node, ExecutionId: id})

		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	c.unreserve(id)
}

// unreserve is Unreserve for a local node. The caller holds mu.
func (c *Conns) unreserve(id string) {
	if _, ok := c.reserved[id]; ok {
		delete(c.reserved, id)
		c.touch()
	}
}

// Free returns the room node has left after reservations, in millicores and
// MiB. For a node on another server, it returns what that server last
// reported. It returns zero for a node that isn't connected anywhere, and can
// go below zero when more is reserved than is left.
func (c *Conns) Free(node string) (cpu, memory int64) {
	c.mu.Lock()
	defer c.mu.Unlock()

	conn, ok := c.lookup(node)

	switch {
	case !ok:
		return 0, 0
	case conn.holder != nil:
		return conn.free.GetCpu(), conn.free.GetMemory()
	}

	return c.free(conn)
}

// free is Free for a local node. The caller holds mu. Expired reservations
// are dropped here.
func (c *Conns) free(conn *Conn) (cpu, memory int64) {
	pending := make(map[string]*agentrpc.Resources)

	for id, r := range c.reserved {
		switch {
		case c.now().Sub(r.at) > reservationTTL:
			delete(c.reserved, id)
		case r.node == conn.Node.GetName():
			pending[id] = r.need
		}
	}

	return agentrpc.Free(conn.Node.GetCapacity(), conn.Node.GetHeld(), pending)
}

// holder returns the client for the server that node is connected to, or nil
// when the node is local or not connected anywhere.
func (c *Conns) holder(node string) agentrpc.PeerClient {
	c.mu.Lock()
	defer c.mu.Unlock()

	conn, ok := c.lookup(node)
	if !ok {
		return nil
	}

	return conn.holder
}

// peerError strips gRPC's status wrapping from another server's error, so a
// refusal reads the same as a local one.
func peerError(err error) error {
	if err == nil {
		return nil
	}

	return errors.New(status.Convert(err).Message())
}

// -------------------------------------------------------------------------
// READS
// -------------------------------------------------------------------------

// Get returns the node named name, whichever server it is connected to.
func (c *Conns) Get(name string) (*Conn, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.lookup(name)
}

// All returns every node on every server, sorted by name.
func (c *Conns) All() []*Conn {
	return c.filter(func(*Conn) bool { return true })
}

// Local returns only the nodes connected to this server, sorted by name.
func (c *Conns) Local() []*Conn {
	return c.filter(func(conn *Conn) bool { return conn.holder == nil })
}

// InPool returns the nodes in pool that run executor, sorted by name.
func (c *Conns) InPool(pool, executor string) []*Conn {
	return c.filter(func(conn *Conn) bool {
		return conn.Node.GetPool() == pool && conn.Node.Executor(executor) != nil
	})
}

// filter returns the nodes keep accepts, sorted by name.
func (c *Conns) filter(keep func(*Conn) bool) []*Conn {
	c.mu.Lock()
	defer c.mu.Unlock()

	names := make(map[string]bool, len(c.conns))
	for name := range c.conns {
		names[name] = true
	}

	for _, listed := range c.peers {
		for name := range listed {
			names[name] = true
		}
	}

	out := make([]*Conn, 0, len(names))

	for name := range names {
		if conn, _ := c.lookup(name); keep(conn) {
			out = append(out, conn)
		}
	}

	slices.SortFunc(out, func(a, b *Conn) int { return strings.Compare(a.Node.GetName(), b.Node.GetName()) })

	return out
}

// lookup finds the node named name. The caller holds mu. A local node comes
// first. If more than one other server lists the node, the newest connection
// wins, because an agent that just moved can still show up on its old server
// for about a second.
func (c *Conns) lookup(name string) (*Conn, bool) {
	if conn, ok := c.conns[name]; ok {
		return conn, true
	}

	var found *Conn

	for _, listed := range c.peers {
		if conn, ok := listed[name]; ok && (found == nil || conn.Established.After(found.Established)) {
			found = conn
		}
	}

	return found, found != nil
}
