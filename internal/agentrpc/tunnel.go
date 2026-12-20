// -------------------------------------------------------------------------------
// Tunnels
//
// Author: Alex Freidah
//
// Raw byte streams that share a session with gRPC. The server uses them to
// reach a service's instances on an agent, and to reach a node connected to
// another server. A tunnel starts with a preface and the name of its target.
// The other side connects to the target, replies whether it could, then
// copies bytes both ways until either end closes. Any other stream starts
// with the HTTP/2 preface and goes to the gRPC server.
// -------------------------------------------------------------------------------

package agentrpc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"github.com/hashicorp/yamux"
)

// -------------------------------------------------------------------------
// CONSTANTS
// -------------------------------------------------------------------------

// tunnelPreface opens every tunnel, telling it from a gRPC stream, which
// opens with "PRI * HTTP/2.0".
var tunnelPreface = []byte("VGT1")

// prefaceTimeout bounds how long a stream may take to show what it is, so a
// peer that opens one and sends nothing holds no goroutine for long.
const prefaceTimeout = 10 * time.Second

// -------------------------------------------------------------------------
// TYPES
// -------------------------------------------------------------------------

// TunnelHandler connects to the target a tunnel names, an instance on an
// agent or a node on a server, and returns the connection or an error. The
// session copies bytes between the tunnel and the connection, and closes both
// when either side is done.
type TunnelHandler func(ctx context.Context, name string) (net.Conn, error)

// -------------------------------------------------------------------------
// OPENING
// -------------------------------------------------------------------------

// Tunnel opens a stream to the target called name, an instance or a node, and
// returns it once the other side has connected it. If the other side refuses,
// the error carries its reason. ctx only limits the opening.
func (s *Session) Tunnel(ctx context.Context, name string) (net.Conn, error) {
	stream, err := s.open(ctx)
	if err != nil {
		return nil, fmt.Errorf("opening a tunnel: %w", err)
	}

	// A deadline ends a read or write still waiting when ctx does; closing only half-closes a stream
	stop := context.AfterFunc(ctx, func() { _ = stream.SetDeadline(time.Now()) })
	defer stop()

	if err := writeFrame(stream, tunnelPreface, name); err != nil {
		_ = stream.Close()

		return nil, fmt.Errorf("opening a tunnel to %s: %w", name, cmpCtx(ctx, err))
	}

	refusal, err := readFrame(stream)
	if err == nil && refusal != "" {
		err = errors.New(refusal)
	}

	if err != nil || !stop() {
		_ = stream.Close()

		return nil, fmt.Errorf("tunnel to %s: %w", name, cmpCtx(ctx, err))
	}

	return stream, nil
}

// -------------------------------------------------------------------------
// ACCEPTING
// -------------------------------------------------------------------------

// streams is the session's incoming streams as a listener for the gRPC server,
// with each tunnel handed to tunnel instead. A nil tunnel refuses tunnels.
type streams struct {
	mux    *yamux.Session
	tunnel TunnelHandler
	grpc   chan net.Conn
	closed chan struct{}
	once   sync.Once
}

// newStreams starts sorting mux's incoming streams.
func newStreams(mux *yamux.Session, tunnel TunnelHandler) *streams {
	l := &streams{mux: mux, tunnel: tunnel, grpc: make(chan net.Conn), closed: make(chan struct{})}
	go l.accept()

	return l
}

// accept sorts each stream the peer opens, each on its own goroutine, until
// the session closes.
func (l *streams) accept() {
	for {
		stream, err := l.mux.Accept()
		if err != nil {
			return
		}

		go l.sort(stream)
	}
}

// sort reads the start of stream: a tunnel goes to the handler, anything else
// to the gRPC server with what was read put back.
func (l *streams) sort(stream net.Conn) {
	r := bufio.NewReader(stream)

	_ = stream.SetReadDeadline(time.Now().Add(prefaceTimeout))
	start, err := r.Peek(len(tunnelPreface))
	_ = stream.SetReadDeadline(time.Time{})

	switch {
	case err != nil:
		_ = stream.Close()
	case bytes.Equal(start, tunnelPreface):
		l.serveTunnel(&peeked{Conn: stream, r: r})
	default:
		select {
		case l.grpc <- &peeked{Conn: stream, r: r}:
		case <-l.closed:
			_ = stream.Close()
		case <-l.mux.CloseChan():
			_ = stream.Close()
		}
	}
}

// serveTunnel connects one tunnel through the handler and copies bytes between
// the two until either side is done, then closes both.
func (l *streams) serveTunnel(stream net.Conn) {
	defer func() { _ = stream.Close() }()

	_ = stream.SetReadDeadline(time.Now().Add(prefaceTimeout))
	name, err := readTunnelStart(stream)
	_ = stream.SetReadDeadline(time.Time{})

	if err != nil {
		return
	}

	var target net.Conn

	if l.tunnel == nil {
		err = errors.New("this side takes no tunnels")
	} else {
		target, err = l.tunnel(context.Background(), name)
	}

	if err != nil {
		_ = writeFrame(stream, nil, err.Error())

		return
	}

	defer func() { _ = target.Close() }()

	if writeFrame(stream, nil, "") != nil {
		return
	}

	pipe(stream, target)
}

// Accept returns the next gRPC stream, or an error once the session or the
// listener is closed.
func (l *streams) Accept() (net.Conn, error) {
	select {
	case conn := <-l.grpc:
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	case <-l.mux.CloseChan():
		return nil, yamux.ErrSessionShutdown
	}
}

// Close stops handing out streams; the session itself stays open.
func (l *streams) Close() error {
	l.once.Do(func() { close(l.closed) })

	return nil
}

// Addr is the session's address.
func (l *streams) Addr() net.Addr {
	return l.mux.Addr()
}

// -------------------------------------------------------------------------
// HELPERS
// -------------------------------------------------------------------------

// peeked is a stream whose first bytes were read to sort it, and are read
// again from r.
type peeked struct {
	net.Conn
	r *bufio.Reader
}

// Read reads what was peeked first, then the stream.
func (p *peeked) Read(b []byte) (int, error) {
	return p.r.Read(b)
}

// writeFrame writes prefix, then text with its length before it.
func writeFrame(w io.Writer, prefix []byte, text string) error {
	frame := make([]byte, 0, len(prefix)+2+len(text))
	frame = append(frame, prefix...)
	frame = binary.BigEndian.AppendUint16(frame, uint16(min(len(text), 0xffff)))
	frame = append(frame, text[:min(len(text), 0xffff)]...)

	_, err := w.Write(frame)

	return err
}

// readFrame reads text written by writeFrame with no prefix.
func readFrame(r io.Reader) (string, error) {
	var size [2]byte
	if _, err := io.ReadFull(r, size[:]); err != nil {
		return "", err
	}

	text := make([]byte, binary.BigEndian.Uint16(size[:]))
	if _, err := io.ReadFull(r, text); err != nil {
		return "", err
	}

	return string(text), nil
}

// readTunnelStart reads a tunnel's preface and its target's name.
func readTunnelStart(r io.Reader) (string, error) {
	if _, err := io.ReadFull(r, make([]byte, len(tunnelPreface))); err != nil {
		return "", err
	}

	return readFrame(r)
}

// pipe copies bytes both ways between a and b until either direction ends.
func pipe(a, b net.Conn) {
	done := make(chan struct{}, 2)

	go func() { _, _ = io.Copy(a, b); done <- struct{}{} }()
	go func() { _, _ = io.Copy(b, a); done <- struct{}{} }()

	<-done
}

// cmpCtx is ctx's error when ctx is done, which explains a stream closed by
// it, and err otherwise.
func cmpCtx(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}

	return err
}
