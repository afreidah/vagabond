// -------------------------------------------------------------------------------
// Listening and Serving
//
// Author: Alex Freidah
//
// Limiting each client's open connections on a listener, and running an HTTP
// server on one until its context ends, then giving requests under way a
// grace period to finish.
// -------------------------------------------------------------------------------

package serving

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/hashicorp/go-connlimit"
)

// headerTimeout bounds how long a client takes to send a request's headers,
// and with TLS its handshake too.
const headerTimeout = 10 * time.Second

// -------------------------------------------------------------------------
// LISTENING
// -------------------------------------------------------------------------

// Limit returns listener closing each connection from a client IP that already
// holds perClient open, calling refused for each one it closes.
func Limit(listener net.Listener, perClient int, refused func()) net.Listener {
	limiter := connlimit.NewLimiter(connlimit.Config{MaxConnsPerClientIP: perClient})

	return &limited{Listener: listener, limiter: limiter, refused: refused}
}

// limited is a listener that closes connections over its client's limit.
type limited struct {
	net.Listener
	limiter *connlimit.Limiter
	refused func()
}

// Accept returns the next connection within its client's limit. The
// connection frees its place when it is closed.
func (l *limited) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}

		free, err := l.limiter.Accept(conn)
		if err == nil {
			return connlimit.Wrap(conn, free), nil
		}

		l.refused()

		_ = conn.Close()
	}
}

// -------------------------------------------------------------------------
// HTTP
// -------------------------------------------------------------------------

// Server returns an HTTP server for handler, over TLS when tlsConfig is not
// nil, giving a client headerTimeout to send a request's headers. Its own
// errors, mostly failed TLS handshakes, go to logger at debug.
func Server(handler http.Handler, tlsConfig *tls.Config, logger *slog.Logger) *http.Server {
	return &http.Server{
		Handler:           handler,
		TLSConfig:         tlsConfig,
		ReadHeaderTimeout: headerTimeout,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelDebug),
	}
}

// HTTP serves srv on listener until ctx ends, over TLS when srv has a
// TLSConfig. It then stops taking requests and gives those under way grace to
// finish. It returns an error if serving stops on its own or draining fails.
func HTTP(ctx context.Context, listener net.Listener, srv *http.Server, grace time.Duration) error {
	errs := make(chan error, 1)

	go func() {
		if srv.TLSConfig != nil {
			errs <- srv.ServeTLS(listener, "", "")
		} else {
			errs <- srv.Serve(listener)
		}
	}()

	select {
	case err := <-errs:
		return fmt.Errorf("serving: %w", err)
	case <-ctx.Done():
	}

	drain, cancel := context.WithTimeout(context.WithoutCancel(ctx), grace)
	defer cancel()

	if err := srv.Shutdown(drain); err != nil {
		return fmt.Errorf("shutting down: %w", err)
	}

	if err := <-errs; !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serving: %w", err)
	}

	return nil
}
