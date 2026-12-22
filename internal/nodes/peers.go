// -------------------------------------------------------------------------------
// Peer Servers
//
// Author: Alex Freidah
//
// Lets servers that share a store use each other's nodes. Each server dials
// every other server in its join list and asks it for its nodes once a
// second. When that connection drops, the other server's nodes are dropped
// with it. Room on another server's node is reserved by asking that server.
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
)

// -------------------------------------------------------------------------
// CONSTANTS
// -------------------------------------------------------------------------

// How often the join list is looked up again, how often each server is asked
// for its nodes, and how long one call to another server may take.
const (
	resolveEvery    = 10 * time.Second
	pullEvery       = time.Second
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

// Nodes lists the nodes connected to this server, with the room each has
// left.
func (e *peerEndpoint) Nodes(context.Context, *agentrpc.Empty) (*agentrpc.PeerNodes, error) {
	e.conns.mu.Lock()
	defer e.conns.mu.Unlock()

	out := &agentrpc.PeerNodes{Server: e.self}

	for _, conn := range e.conns.conns {
		cpu, memory := e.conns.free(conn)

		out.Nodes = append(out.Nodes, &agentrpc.PeerNode{
			Node: conn.Node, Address: conn.Address, Connected: timestamppb.New(conn.Established),
			Free: &agentrpc.Resources{Cpu: cpu, Memory: memory},
		})
	}

	return out, nil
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

	delete(e.conns.reserved, r.GetExecutionId())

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

// follow connects to the server at t and asks it for its nodes every
// pullEvery, until the connection drops or ctx is done. Then it forgets that
// server's nodes, so the next round of Join dials it again. If the server
// turns out to be this one, its address stays claimed so it's never dialled
// again.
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

	client := agentrpc.NewPeerClient(session.Peer())

	for first := true; ; first = false {
		listed, err := pull(ctx, client)

		switch {
		case err != nil:
			if ctx.Err() == nil {
				c.tel.WarnContext(ctx, "lost a peer", "peer_addr", t.addr, "error", err)
			}

			c.forget(t.addr)

			return
		case listed.GetServer() == self:
			return
		case first:
			c.tel.InfoContext(ctx, "joined a peer", "peer_addr", t.addr, "peer_name", listed.GetServer())
		}

		c.update(ctx, t.addr, session, client, listed)

		if backoff.Sleep(ctx, pullEvery) != nil {
			c.forget(t.addr)

			return
		}
	}
}

// pull asks another server for its nodes, giving up after peerCallTimeout.
func pull(ctx context.Context, client agentrpc.PeerClient) (*agentrpc.PeerNodes, error) {
	ctx, cancel := context.WithTimeout(ctx, peerCallTimeout)
	defer cancel()

	return client.Nodes(ctx, &agentrpc.Empty{})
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
