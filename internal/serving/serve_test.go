// -------------------------------------------------------------------------------
// Listening and Serving Tests
//
// Author: Alex Freidah
//
// A limited listener closing a client's connections past its limit until one
// closes, and an HTTP server draining its requests when its context ends, or
// failing to within its grace.
// -------------------------------------------------------------------------------

package serving

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/afreidah/vagabond/internal/testkit"
)

// -------------------------------------------------------------------------
// LISTENING
// -------------------------------------------------------------------------

// A client past its limit has its next connection closed as accepted, and
// counted, until one of its open connections closes.
func TestLimit_ClosesConnectionsPastTheLimit(t *testing.T) {
	var refused atomic.Int32

	listener := Limit(testkit.Loopback(t), 2, func() { refused.Add(1) })
	accepted := make(chan net.Conn, 4)

	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}

			accepted <- conn
		}
	}()

	first := dial(t, listener)
	dial(t, listener)
	held := []net.Conn{<-accepted, <-accepted}

	// The server closes the third, so the client reads its end
	over := dial(t, listener)
	_ = over.SetReadDeadline(time.Now().Add(5 * time.Second))

	if _, err := over.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Errorf("Read() past the limit = %v, want the connection closed", err)
	}

	testkit.Eventually(t, 5*time.Second, "the refusal to be counted", func() bool { return refused.Load() == 1 })

	// Closing one frees its place for the next
	_ = held[0].Close()
	_ = first.Close()

	dial(t, listener)

	select {
	case <-accepted:
	case <-time.After(5 * time.Second):
		t.Fatal("a connection within the limit was not accepted")
	}
}

// dial connects to listener, closing the connection when the test ends.
func dial(t *testing.T, listener net.Listener) net.Conn {
	t.Helper()

	var d net.Dialer

	conn, err := d.DialContext(t.Context(), "tcp", listener.Addr().String())
	if err != nil {
		t.Fatalf("Dial() = %v", err)
	}

	t.Cleanup(func() { _ = conn.Close() })

	return conn
}

// -------------------------------------------------------------------------
// HTTP
// -------------------------------------------------------------------------

// held is a server whose one request waits inside its handler until release
// closes, with the status that request was answered with. stop ends serving.
type held struct {
	addr     string
	stop     context.CancelFunc
	done     chan error
	inside   chan struct{}
	release  chan struct{}
	answered chan int
}

// hold serves on a loopback listener with grace to drain once stopped, and
// sends it one request, returning once the request is inside the handler.
func hold(t *testing.T, grace time.Duration) *held {
	t.Helper()

	listener := testkit.Loopback(t)
	ctx, stop := context.WithCancel(t.Context())
	h := &held{
		addr: listener.Addr().String(), stop: stop, done: make(chan error, 1),
		inside: make(chan struct{}), release: make(chan struct{}), answered: make(chan int, 1),
	}

	srv := Server(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(h.inside)
		<-h.release
		w.WriteHeader(http.StatusNoContent)
	}), nil, slog.New(slog.DiscardHandler))

	go func() { h.done <- HTTP(ctx, listener, srv, grace) }()

	go func() {
		status, _ := testkit.Through(t, "http://"+h.addr, "", nil, "")
		h.answered <- status
	}()

	<-h.inside

	return h
}

// A request under way when the context ends is let finish after the server
// stops taking new ones, and serving then stops cleanly.
func TestHTTP_DrainsARequestUnderWay(t *testing.T) {
	h := hold(t, 5*time.Second)
	h.stop()

	var d net.Dialer

	testkit.Eventually(t, 5*time.Second, "the listener to close", func() bool {
		conn, err := d.DialContext(t.Context(), "tcp", h.addr)
		if err == nil {
			_ = conn.Close()
		}

		return err != nil
	})

	close(h.release)

	if err := <-h.done; err != nil {
		t.Errorf("HTTP() = %v, want a clean stop", err)
	}

	if status := <-h.answered; status != http.StatusNoContent {
		t.Errorf("the request under way was answered %d, want 204", status)
	}
}

// A request that outlasts the grace period fails the shutdown, and is still
// answered once it finishes.
func TestHTTP_GivesUpPastItsGrace(t *testing.T) {
	h := hold(t, time.Millisecond)
	h.stop()

	if err := <-h.done; err == nil || !strings.HasPrefix(err.Error(), "shutting down:") {
		t.Errorf("HTTP() = %v, want the shutdown to give up", err)
	}

	close(h.release)
	<-h.answered
}

// A listener that fails ends serving with its error.
func TestHTTP_StopsWithItsListener(t *testing.T) {
	listener := testkit.Loopback(t)
	_ = listener.Close()

	err := HTTP(t.Context(), listener, Server(http.NotFoundHandler(), nil, slog.New(slog.DiscardHandler)), time.Second)
	if err == nil || !strings.HasPrefix(err.Error(), "serving:") {
		t.Errorf("HTTP() = %v, want the listener's failure", err)
	}
}
