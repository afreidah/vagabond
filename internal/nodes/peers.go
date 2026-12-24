// -------------------------------------------------------------------------------
// Peer Servers
//
// Author: Alex Freidah
//
// Lets servers that share a store use each other's nodes and hear of each
// other's changes. Each server dials every other server in its join list and
// watches it: the other server sends its nodes, again whenever they change,
// and each event it writes, which this server passes to its own waiters. When
// that connection drops, the other server's nodes are dropped with it. Room on
// another server's node is reserved by asking that server.
// Calls and tunnels to the node go through that server, which passes the
// bytes on to the node's own connection.
//
// Each server makes calls only on the connections it dialled, and answers on
// the ones other servers dialled. So two servers hold two connections between
// them, and neither has to agree with the other which one to keep.
// -------------------------------------------------------------------------------

package nodes

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/afreidah/vagabond/internal/agentrpc"
	"github.com/afreidah/vagabond/internal/backoff"
	"github.com/afreidah/vagabond/internal/events"
)

// -------------------------------------------------------------------------
// CONSTANTS
// -------------------------------------------------------------------------

// How often the join list is looked up again, and how long one call to
// another server may take.
const (
	resolveEvery    = 10 * time.Second
	peerCallTimeout = 5 * time.Second
)

// -------------------------------------------------------------------------
// ANSWERING
// -------------------------------------------------------------------------

// ServePeers accepts connections from other servers on listener until ctx is
// done. It answers their calls as the server named self, and passes the
// tunnels they open on to this server's nodes.
func (c *Conns) ServePeers(ctx context.Context, listener net.Listener, self string) error {
	return c.serve(ctx, listener, "peer", func(session *agentrpc.Session) {
		srv := agentrpc.NewServer(c.tel)
		agentrpc.RegisterPeerServer(srv, &peerEndpoint{conns: c, self: self})

		run(session, srv, c.relay)
	})
}

// relay opens a stream to one of this server's nodes, for another server to
// send its calls through.
func (c *Conns) relay(ctx context.Context, node string) (net.Conn, error) {
	c.mu.Lock()
	conn, ok := c.conns[node]
	c.mu.Unlock()

	if !ok {
		return nil, fmt.Errorf("node %s is not connected to this server", node)
	}

	return conn.Session.Open(ctx)
}

// peerEndpoint answers another server's calls as the server named self.
type peerEndpoint struct {
	agentrpc.UnimplementedPeerServer

	conns *Conns
	self  string
}

// Watch sends the server that called this server's nodes, then sends them
// again each time they change. In between, it sends each event this server
// writes. It ends when the caller hangs up, or when the caller reads too
// slowly to keep up with the events.
func (e *peerEndpoint) Watch(_ *agentrpc.Empty, stream agentrpc.Peer_WatchServer) error {
	feed := e.conns.feed(stream.Context())

	for {
		listed, changed := e.conns.listed(e.self)

		if err := stream.Send(&agentrpc.PeerChange{Change: &agentrpc.PeerChange_Nodes{Nodes: listed}}); err != nil {
			return err
		}

		if err := forward(stream, feed, changed); err != nil {
			return err
		}
	}
}

// listed returns this server's nodes with the room each has left, and the
// channel that closes when any of that changes.
func (c *Conns) listed(self string) (*agentrpc.PeerNodes, <-chan struct{}) {
	c.mu.Lock()
	defer c.mu.Unlock()

	out := &agentrpc.PeerNodes{Server: self}

	for _, conn := range c.conns {
		cpu, memory := c.free(conn)

		out.Nodes = append(out.Nodes, &agentrpc.PeerNode{
			Node: conn.Node, Address: conn.Address, Connected: timestamppb.New(conn.Established),
			Free: &agentrpc.Resources{Cpu: cpu, Memory: memory},
		})
	}

	return out, c.changed
}

// feed returns the events this server writes from now on, or nil when the
// server hasn't shared its events. A nil channel never delivers anything.
func (c *Conns) feed(ctx context.Context) <-chan events.Event {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.events == nil {
		return nil
	}

	return c.events.Feed(ctx)
}

// forward sends each event from feed on stream until changed closes, then
// returns nil so the caller sends the node list again. It returns an error
// when the caller hung up, or when feed was closed because the caller fell
// too far behind.
func forward(stream agentrpc.Peer_WatchServer, feed <-chan events.Event, changed <-chan struct{}) error {
	for {
		select {
		case <-stream.Context().Done():
			return stream.Context().Err()
		case <-changed:
			return nil
		case e, ok := <-feed:
			if !ok {
				return status.Error(codes.ResourceExhausted, "fell too far behind this server's events")
			}

			if err := stream.Send(&agentrpc.PeerChange{Change: &agentrpc.PeerChange_Event{Event: peerEvent(&e)}}); err != nil {
				return err
			}
		}
	}
}

// Reserve sets aside room on one of this server's nodes. A refusal comes back
// as FailedPrecondition, with the reason as its message.
func (e *peerEndpoint) Reserve(_ context.Context, r *agentrpc.PeerReservation) (*agentrpc.Empty, error) {
	e.conns.mu.Lock()
	defer e.conns.mu.Unlock()

	if err := e.conns.reserve(r.GetNode(), r.GetExecutionId(), r.GetNeed()); err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}

	return &agentrpc.Empty{}, nil
}

// Unreserve releases room set aside on one of this server's nodes.
func (e *peerEndpoint) Unreserve(_ context.Context, r *agentrpc.PeerReservation) (*agentrpc.Empty, error) {
	e.conns.mu.Lock()
	defer e.conns.mu.Unlock()

	e.conns.unreserve(r.GetExecutionId())

	return &agentrpc.Empty{}, nil
}

// -------------------------------------------------------------------------
// JOINING
// -------------------------------------------------------------------------

// target is one server to dial: its address, and the host name its
// certificate must carry.
type target struct {
	addr, host string
}

// Join keeps a connection to every server in join until ctx is done. Each
// entry is host:port. Host names are looked up again every resolveEvery, so a
// DNS name can stand for all the servers. A server that answers with self is
// this server, and isn't dialled again. tlsConfig is nil when the servers
// talk without TLS, which is allowed on loopback only.
func (c *Conns) Join(ctx context.Context, self string, join []string, tlsConfig *tls.Config) error {
	for {
		for _, t := range c.resolve(ctx, join) {
			if c.claim(t.addr) {
				go c.follow(ctx, self, t, tlsConfig)
			}
		}

		if backoff.Sleep(ctx, resolveEvery) != nil {
			return nil
		}
	}
}

// resolve looks up every host in join and returns one target per address. A
// host that doesn't resolve is logged and tried again next time.
func (c *Conns) resolve(ctx context.Context, join []string) []target {
	var out []target

	for _, entry := range join {
		// The config already checked that each entry is host:port
		host, port, _ := net.SplitHostPort(entry)

		addrs, err := net.DefaultResolver.LookupHost(ctx, host)
		if err != nil {
			c.tel.WarnContext(ctx, "looking up a peer failed", "peer_addr", entry, "error", err)

			continue
		}

		for _, addr := range addrs {
			out = append(out, target{addr: net.JoinHostPort(addr, port), host: host})
		}
	}

	return out
}

// claim marks addr as dialled. It returns false when addr already is, or
// when it turned out to be this server.
func (c *Conns) claim(addr string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	if _, ok := c.peers[addr]; ok {
		return false
	}

	c.peers[addr] = map[string]*Conn{}

	return true
}

// follow connects to the server at t and watches it until the connection
// drops or ctx is done. Then it forgets that server's nodes, so the next round
// of Join dials it again. If the server turns out to be this one, its address
// stays claimed so it's never dialled again.
func (c *Conns) follow(ctx context.Context, self string, t target, tlsConfig *tls.Config) {
	if tlsConfig != nil {
		tlsConfig = tlsConfig.Clone()
		tlsConfig.ServerName = t.host
	}

	session, err := agentrpc.Dial(ctx, t.addr, tlsConfig, c.tel)
	if err != nil {
		c.tel.WarnContext(ctx, "connecting to a peer failed", "peer_addr", t.addr, "error", err)
		c.forget(t.addr)

		return
	}

	defer func() { _ = session.Close() }()

	itself, err := c.watch(ctx, self, t.addr, session)
	if itself {
		return
	}

	if ctx.Err() == nil {
		c.tel.WarnContext(ctx, "lost a peer", "peer_addr", t.addr, "error", err)
	}

	c.forget(t.addr)
}

// watch reads the Watch stream of the server dialled at addr, keeping that
// server's nodes up to date and relaying its events, until the stream breaks.
// It returns true at once when the server turns out to be this one, named
// self.
func (c *Conns) watch(ctx context.Context, self, addr string, session *agentrpc.Session) (bool, error) {
	client := agentrpc.NewPeerClient(session.Peer())

	stream, err := client.Watch(ctx, &agentrpc.Empty{})
	if err != nil {
		return false, err
	}

	for joined := false; ; {
		change, err := stream.Recv()
		if err != nil {
			return false, err
		}

		if e := change.GetEvent(); e != nil {
			c.relayEvent(e)

			continue
		}

		// Anything else is the node list, which always comes first
		listed := change.GetNodes()
		if listed.GetServer() == self {
			return true, nil
		}

		if !joined {
			c.tel.InfoContext(ctx, "joined a peer", "peer_addr", addr, "peer_name", listed.GetServer())
			joined = true
		}

		c.update(ctx, addr, session, client, listed)
	}
}

// relayEvent passes on an event another server sent, to this server's
// waiters, when this server shares its events.
func (c *Conns) relayEvent(p *agentrpc.PeerEvent) {
	c.mu.Lock()
	ev := c.events
	c.mu.Unlock()

	if ev != nil {
		ev.Relay(events.Event{
			Index: p.GetIndex(), Topic: events.Topic(p.GetTopic()), Namespace: p.GetNamespace(),
			Job: p.GetJob(), Key: p.GetKey(), State: p.GetState(),
		})
	}
}

// peerEvent converts e to what a Watch stream carries: only the fields a
// waiter checks to decide whether the event concerns it.
func peerEvent(e *events.Event) *agentrpc.PeerEvent {
	return &agentrpc.PeerEvent{
		Index: e.Index, Topic: string(e.Topic), Namespace: e.Namespace, Job: e.Job, Key: e.Key, State: e.State,
	}
}

// update replaces what the server dialled at addr last listed. A node it
// listed before keeps its relayed session, a new node gets one, and the
// session of a node it no longer lists is closed.
func (c *Conns) update(
	ctx context.Context, addr string, via *agentrpc.Session, holder agentrpc.PeerClient, listed *agentrpc.PeerNodes,
) {
	c.mu.Lock()
	defer c.mu.Unlock()

	before := c.peers[addr]
	after := make(map[string]*Conn, len(listed.GetNodes()))

	for _, n := range listed.GetNodes() {
		name := n.GetNode().GetName()

		old, ok := before[name]
		if !ok {
			session, err := agentrpc.Relayed(via, name, c.tel)
			if err != nil {
				c.tel.WarnContext(ctx, "relaying to a peer's node failed", "node", name, "error", err)

				continue
			}

			old = &Conn{Session: session, Executions: agentrpc.NewAgentExecutionsClient(session.Peer())}
		}

		delete(before, name)

		after[name] = &Conn{
			Node: n.GetNode(), Executions: old.Executions, Address: n.GetAddress(),
			Established: n.GetConnected().AsTime(), Session: old.Session, Server: listed.GetServer(),
			holder: holder, free: n.GetFree(),
		}
	}

	for _, gone := range before {
		_ = gone.Session.Close()
	}

	c.peers[addr] = after
}

// forget drops the nodes of the server dialled at addr, and closes their
// relayed sessions.
func (c *Conns) forget(addr string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	for _, conn := range c.peers[addr] {
		_ = conn.Session.Close()
	}

	delete(c.peers, addr)
}
