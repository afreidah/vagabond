// -------------------------------------------------------------------------------
// Agent Session
//
// Author: Alex Freidah
//
// A multiplexed connection to an agent or to another server. Each side serves
// gRPC on the streams the other side opens, and makes its own calls on
// streams it opens. That way an agent that can only dial out can still be
// called by the server. When the connection closes, both sides know the other
// is gone. Calls carry the caller's trace both ways. A relayed session reaches
// a node that is connected to another server, by sending every stream through
// that server.
// -------------------------------------------------------------------------------

package agentrpc

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/hashicorp/yamux"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/afreidah/vagabond/internal/panics"
	"github.com/afreidah/vagabond/internal/telemetry"
	"github.com/afreidah/vagabond/internal/tlsconfig"
)

// dialTimeout limits how long connecting and the TLS handshake can take, so a
// server that is down doesn't hold up trying the next one.
const dialTimeout = 10 * time.Second

// -------------------------------------------------------------------------
// TYPES
// -------------------------------------------------------------------------

// Session is one connection. open creates a new stream to the other side,
// peer is the gRPC client for calling it, and identity is the name on the
// other side's certificate. A relayed session borrows mux from the session it
// goes through, so closing it must leave mux open.
type Session struct {
	mux      *yamux.Session
	open     func(ctx context.Context) (net.Conn, error)
	peer     *grpc.ClientConn
	identity string
	relayed  bool
}

// -------------------------------------------------------------------------
// OPENING
// -------------------------------------------------------------------------

// Dial connects to the server at addr, using TLS when tlsConfig is set. The
// server's certificate must match tlsConfig.ServerName, or the host part of
// addr when ServerName is empty.
func Dial(ctx context.Context, addr string, tlsConfig *tls.Config, tel *telemetry.Telemetry) (*Session, error) {
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()

	var dialer net.Dialer

	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("dialing %s: %w", addr, err)
	}

	if tlsConfig != nil {
		if tlsConfig.ServerName == "" {
			tlsConfig = tlsConfig.Clone()
			tlsConfig.ServerName, _, _ = net.SplitHostPort(addr)
		}

		tlsConn := tls.Client(conn, tlsConfig)

		// Handshaking now fails the dial, not the first call, on a bad certificate.
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = conn.Close()

			return nil, fmt.Errorf("TLS with %s: %w", addr, err)
		}

		conn = tlsConn
	}

	mux, err := yamux.Client(conn, muxConfig())
	if err != nil {
		_ = conn.Close()

		return nil, fmt.Errorf("opening a session to %s: %w", addr, err)
	}

	return newSession(mux, "", tel)
}

// Accept wraps a connection the server accepted from an agent, its calls
// traced through tel. On a TLS listener it completes the handshake within ctx
// and takes the peer's identity from its verified certificate.
func Accept(ctx context.Context, conn net.Conn, tel *telemetry.Telemetry) (*Session, error) {
	var identity string

	if tlsConn, ok := conn.(*tls.Conn); ok {
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = conn.Close()

			return nil, fmt.Errorf("TLS with %s: %w", conn.RemoteAddr(), err)
		}

		// The listener requires a verified client certificate, so there is one.
		identity = tlsconfig.PeerName(new(tlsConn.ConnectionState()))
	}

	mux, err := yamux.Server(conn, muxConfig())
	if err != nil {
		_ = conn.Close()

		return nil, fmt.Errorf("opening a session from %s: %w", conn.RemoteAddr(), err)
	}

	return newSession(mux, identity, tel)
}

// newSession wraps mux in a session that opens its streams directly on mux.
// Any TLS is already set up underneath it.
func newSession(mux *yamux.Session, identity string, tel *telemetry.Telemetry) (*Session, error) {
	s := &Session{
		mux: mux, identity: identity,
		open: func(context.Context) (net.Conn, error) { return mux.Open() },
	}

	if err := s.dialPeer(tel); err != nil {
		_ = mux.Close()

		return nil, err
	}

	return s, nil
}

// Relayed returns a session to a node that is connected to another server.
// via is this server's session to that server. Each stream the relayed
// session opens is a tunnel that the other server passes on to the node, so
// gRPC calls and tunnels work as if the node were connected here. It stops
// working when via closes, and closing it leaves via open.
func Relayed(via *Session, node string, tel *telemetry.Telemetry) (*Session, error) {
	s := &Session{
		mux: via.mux, relayed: true,
		open: func(ctx context.Context) (net.Conn, error) { return via.Tunnel(ctx, node) },
	}

	if err := s.dialPeer(tel); err != nil {
		return nil, err
	}

	return s, nil
}

// dialPeer creates the gRPC client for calling the other side. Each
// connection the client makes is a new stream from open.
func (s *Session) dialPeer(tel *telemetry.Telemetry) error {
	peer, err := grpc.NewClient("passthrough:///peer",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return s.open(ctx) }),
		tel.GRPCClient(),
	)
	if err != nil {
		return fmt.Errorf("creating the peer client: %w", err)
	}

	s.peer = peer

	return nil
}

// muxConfig is yamux's defaults without its logging, which would otherwise
// write to stderr behind the logger's back.
func muxConfig() *yamux.Config {
	cfg := yamux.DefaultConfig()
	cfg.LogOutput = io.Discard

	return cfg
}

// -------------------------------------------------------------------------
// USING
// -------------------------------------------------------------------------

// NewServer builds the gRPC server a side runs on its session, continuing each
// caller's trace through tel and answering a handler's panic with
// codes.Internal.
func NewServer(tel *telemetry.Telemetry) *grpc.Server {
	return grpc.NewServer(
		tel.GRPCServer(),
		grpc.ChainUnaryInterceptor(panics.UnaryServerInterceptor(tel)),
		grpc.ChainStreamInterceptor(panics.StreamServerInterceptor(tel)),
	)
}

// Serve runs srv on the gRPC streams the peer opens, and connects each tunnel
// it opens through tunnel, until the session closes. A side that takes no
// tunnels passes nil, and each is refused.
func (s *Session) Serve(srv *grpc.Server, tunnel TunnelHandler) error {
	return srv.Serve(newStreams(s.mux, tunnel))
}

// Peer is a connection for calling the other side's services.
func (s *Session) Peer() grpc.ClientConnInterface {
	return s.peer
}

// Open opens a raw stream to the other side. The other side handles it like
// any other stream, as gRPC or a tunnel depending on its first bytes.
func (s *Session) Open(ctx context.Context) (net.Conn, error) {
	return s.open(ctx)
}

// Done is closed when the connection is gone.
func (s *Session) Done() <-chan struct{} {
	return s.mux.CloseChan()
}

// Identity is the common name of the certificate the peer presented, or empty
// on a connection without TLS.
func (s *Session) Identity() string {
	return s.identity
}

// RemoteAddr is where the other side connected from.
func (s *Session) RemoteAddr() net.Addr {
	return s.mux.RemoteAddr()
}

// Close closes the gRPC client, and the connection too unless the session is
// relayed.
func (s *Session) Close() error {
	_ = s.peer.Close()

	if s.relayed {
		return nil
	}

	return s.mux.Close()
}
