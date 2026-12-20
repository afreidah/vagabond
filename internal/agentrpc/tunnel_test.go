// -------------------------------------------------------------------------------
// Tunnel Tests
//
// Author: Alex Freidah
//
// Tests tunnels on a real session over TCP. Bytes are copied both ways beside
// gRPC calls on the same session, the agent's refusal reaches the server, a
// side that takes no tunnels refuses them, and the context limits only the
// opening. A session relayed through a middle server works the same way.
// -------------------------------------------------------------------------------

package agentrpc

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/afreidah/vagabond/internal/telemetry"
	"github.com/afreidah/vagabond/internal/testkit"
)

// unimplemented is an executions endpoint answering every call Unimplemented,
// which shows a call reached the agent's gRPC server.
type unimplemented struct {
	UnimplementedAgentExecutionsServer
}

// pair connects an agent to a server over TCP, the agent serving gRPC and
// tunnels through handler, and returns the server's side.
func pair(t *testing.T, handler TunnelHandler) *Session {
	t.Helper()

	listener := testkit.Loopback(t)

	accepted := make(chan *Session, 1)

	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}

		if s, err := Accept(t.Context(), conn, nil); err == nil {
			accepted <- s
		}
	}()

	agent, err := Dial(t.Context(), listener.Addr().String(), nil, nil)
	if err != nil {
		t.Fatalf("Dial() = %v", err)
	}

	srv := NewServer(telemetry.Discard())
	RegisterAgentExecutionsServer(srv, &unimplemented{})

	go func() { _ = agent.Serve(srv, handler) }()

	t.Cleanup(func() {
		srv.Stop()
		_ = agent.Close()
	})

	server := <-accepted
	t.Cleanup(func() { _ = server.Close() })

	return server
}

// echo is a handler connecting every tunnel to a connection that sends back
// what it reads, recording the instance asked for.
func echo(asked chan<- string) TunnelHandler {
	return func(_ context.Context, instance string) (net.Conn, error) {
		asked <- instance

		near, far := net.Pipe()

		go func() {
			_, _ = io.Copy(far, far)
			_ = far.Close()
		}()

		return near, nil
	}
}

// TestTunnel_CopiesBesideGRPC opens a tunnel and makes a call on the same
// session: the tunnel reaches the instance named and echoes, and the call
// reaches the gRPC server.
func TestTunnel_CopiesBesideGRPC(t *testing.T) {
	asked := make(chan string, 1)
	server := pair(t, echo(asked))

	conn, err := server.Tunnel(t.Context(), "instance-1")
	if err != nil {
		t.Fatalf("Tunnel() = %v", err)
	}

	defer func() { _ = conn.Close() }()

	if got := <-asked; got != "instance-1" {
		t.Errorf("handler asked for %q, want instance-1", got)
	}

	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatalf("Write() = %v", err)
	}

	got := make([]byte, 4)
	if _, err := io.ReadFull(conn, got); err != nil || string(got) != "ping" {
		t.Errorf("read %q, %v; want ping", got, err)
	}

	_, err = NewAgentExecutionsClient(server.Peer()).Status(t.Context(), &ExecutionRequest{ExecutionId: "x"})
	if status.Code(err) != codes.Unimplemented {
		t.Errorf("Status() = %v, want Unimplemented from the agent's server", err)
	}
}

// TestTunnel_Refused checks the server sees why a tunnel was refused: the
// handler's reason, or a side that takes none.
func TestTunnel_Refused(t *testing.T) {
	refuse := func(_ context.Context, instance string) (net.Conn, error) {
		return nil, errors.New("no instance " + instance + " on this node")
	}

	tests := []struct {
		name    string
		handler TunnelHandler
		want    string
	}{
		{"handler refuses", refuse, "no instance gone on this node"},
		{"no handler", nil, "takes no tunnels"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := pair(t, tt.handler).Tunnel(t.Context(), "gone")
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Tunnel() = %v, want %q", err, tt.want)
			}
		})
	}
}

// A relayed session reaches a node through a middle server. gRPC calls and
// tunnels arrive at the node as if made on its own session, a node the middle
// server doesn't hold is refused with its reason, and closing the relayed
// session leaves the session it went through open.
func TestRelayed(t *testing.T) {
	asked := make(chan string, 1)
	toNode := pair(t, echo(asked))

	via := pair(t, func(ctx context.Context, node string) (net.Conn, error) {
		if node != "box1" {
			return nil, errors.New("node " + node + " is not connected to this server")
		}

		return toNode.Open(ctx)
	})

	relayed, err := Relayed(via, "box1", nil)
	if err != nil {
		t.Fatalf("Relayed() = %v", err)
	}

	_, err = NewAgentExecutionsClient(relayed.Peer()).Status(t.Context(), &ExecutionRequest{ExecutionId: "x"})
	if status.Code(err) != codes.Unimplemented {
		t.Errorf("Status() = %v, want Unimplemented from the node's server", err)
	}

	conn, err := relayed.Tunnel(t.Context(), "instance-1")
	if err != nil {
		t.Fatalf("Tunnel() = %v", err)
	}

	if got := <-asked; got != "instance-1" {
		t.Errorf("node asked for %q, want instance-1", got)
	}

	got := make([]byte, 4)
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatalf("Write() = %v", err)
	}

	if _, err := io.ReadFull(conn, got); err != nil || string(got) != "ping" {
		t.Errorf("read %q, %v; want ping", got, err)
	}

	_ = conn.Close()

	other, err := Relayed(via, "box2", nil)
	if err != nil {
		t.Fatalf("Relayed() = %v", err)
	}

	if _, err := other.Tunnel(t.Context(), "instance-1"); err == nil || !strings.Contains(err.Error(), "node box2 is not connected") {
		t.Errorf("Tunnel() through a server without the node = %v, want its refusal", err)
	}

	_ = relayed.Close()
	_ = other.Close()

	select {
	case <-via.Done():
		t.Error("closing a relayed session closed the session it went through")
	default:
	}
}

// TestTunnel_ContextBoundsOpening checks a tunnel the agent takes too long to
// connect fails with the caller's deadline.
func TestTunnel_ContextBoundsOpening(t *testing.T) {
	stall := func(context.Context, string) (net.Conn, error) {
		<-t.Context().Done()

		return nil, errors.New("stalled")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()

	if _, err := pair(t, stall).Tunnel(ctx, "slow"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Tunnel() = %v, want the deadline", err)
	}
}
