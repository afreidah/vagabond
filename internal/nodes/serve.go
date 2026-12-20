// -------------------------------------------------------------------------------
// Serving Agents
//
// Author: Alex Freidah
//
// Where agents connect. Each connection is a multiplexed session the agent
// registers its node on; the node is connected for as long as the session
// holds, and an agent reconnecting under the same name replaces its old
// session. A node's executions are called back down its session. On a TLS
// listener a node may register only under its certificate's common name.
// -------------------------------------------------------------------------------

package nodes

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/afreidah/vagabond/internal/agentrpc"
	"github.com/afreidah/vagabond/internal/backoff"
)

// -------------------------------------------------------------------------
// CONSTANTS
// -------------------------------------------------------------------------

// handshakeTimeout limits how long a new connection's TLS handshake can take.
const handshakeTimeout = 10 * time.Second

// How long a failed accept waits before the next, doubling up to the maximum
// while accepts keep failing.
const (
	acceptRetry    = 5 * time.Millisecond
	acceptRetryMax = time.Second
)

// -------------------------------------------------------------------------
// SERVING
// -------------------------------------------------------------------------

// Answer decides what a node is told on each report: which of its held
// workloads to release, and which to cancel. It names none of a workload when
// it cannot tell.
type Answer func(ctx context.Context, report *agentrpc.NodeRegisterRequest) *agentrpc.NodeRegisterResponse

// Serve accepts agent connections on listener until ctx is done, then closes
// every session. Each registration is answered with what answer says; nil
// tells a node nothing.
func (c *Conns) Serve(ctx context.Context, listener net.Listener, answer Answer) error {
	return c.serve(ctx, listener, "agent", func(session *agentrpc.Session) {
		// The agent calls this endpoint down the session it opened; a handler's panic answers Internal.
		srv := agentrpc.NewServer(c.tel)
		agentrpc.RegisterNodeServer(srv, &endpoint{conns: c, session: session, answer: answer})

		// The server opens tunnels to its agents and takes none from them
		run(session, srv, nil)

		for _, name := range c.Remove(session) {
			c.tel.WarnContext(ctx, "node disconnected", "node", name)
		}
	})
}

// serve accepts connections on listener until ctx is done, and runs handle on
// each one's session in its own goroutine. When ctx is done it closes the
// listener and every session. A failed accept, such as one out of file
// descriptors, is retried. It returns an error only if the listener closes
// while ctx is still live, since nothing could connect again. what says who
// connects, agent or peer, in logs and errors.
func (c *Conns) serve(
	ctx context.Context, listener net.Listener, what string, handle func(*agentrpc.Session),
) error {
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stop()

	c.tel.InfoContext(ctx, "serving "+what+"s", "listen_addr", listener.Addr().String())

	failures := 0

	for {
		conn, err := listener.Accept()

		switch {
		case err == nil:
			failures = 0

			go c.accept(ctx, conn, what, handle)

			continue
		case ctx.Err() != nil:
			return nil
		case errors.Is(err, net.ErrClosed):
			return fmt.Errorf("%s listener closed: %w", what, err)
		}

		c.tel.WarnContext(ctx, "accepting "+what+" connections failed, retrying", "error", err)

		if backoff.Sleep(ctx, backoff.Exponential(acceptRetry, acceptRetryMax, failures)) != nil {
			return nil
		}

		failures++
	}
}

// accept finishes setting up conn as a session and runs handle on it. The
// session is closed when ctx is done.
func (c *Conns) accept(ctx context.Context, conn net.Conn, what string, handle func(*agentrpc.Session)) {
	// A peer that never finishes the TLS handshake is dropped, not held open.
	handshake, cancel := context.WithTimeout(ctx, handshakeTimeout)
	session, err := agentrpc.Accept(handshake, conn, c.tel)

	cancel()

	if err != nil {
		c.tel.WarnContext(ctx, what+" connection failed", "remote_addr", conn.RemoteAddr().String(), "error", err)

		return
	}

	stop := context.AfterFunc(ctx, func() { _ = session.Close() })
	defer stop()

	handle(session)
}

// run serves srv on session, and passes each tunnel the other side opens to
// tunnel, until the session closes.
func run(session *agentrpc.Session, srv *grpc.Server, tunnel agentrpc.TunnelHandler) {
	go func() { _ = session.Serve(srv, tunnel) }()

	<-session.Done()
	srv.Stop()
}

// -------------------------------------------------------------------------
// NODE ENDPOINT
// -------------------------------------------------------------------------

// endpoint serves one session's Node calls.
type endpoint struct {
	agentrpc.UnimplementedNodeServer

	conns   *Conns
	session *agentrpc.Session
	answer  Answer
}

// Register records the node on this session, replacing what it registered
// before, and answers with the workloads it should release or cancel. Over
// TLS the name must be the certificate's, so an agent cannot register as, and
// so replace, a node it holds no certificate for.
func (e *endpoint) Register(
	ctx context.Context, req *agentrpc.NodeRegisterRequest,
) (*agentrpc.NodeRegisterResponse, error) {
	if identity := e.session.Identity(); identity != "" && req.GetName() != identity {
		return nil, status.Errorf(codes.PermissionDenied,
			"node %q cannot register as %q: its certificate names %q", identity, req.GetName(), identity)
	}

	// Only a node arriving is worth a log line; its periodic reports are not.
	if e.conns.Report(req, e.session) {
		e.conns.tel.InfoContext(ctx, "node registered",
			"node", req.GetName(), "pool", req.GetPool(), "remote_addr", e.session.RemoteAddr().String(),
			"cpu", req.GetCapacity().GetCpu(), "memory", req.GetCapacity().GetMemory(),
			"held", len(req.GetHeld()))
	}

	if e.answer == nil {
		return &agentrpc.NodeRegisterResponse{}, nil
	}

	return e.answer(ctx, req), nil
}
