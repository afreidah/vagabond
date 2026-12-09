// -------------------------------------------------------------------------------
// TLS Configuration Tests
//
// Author: Alex Freidah
//
// What each side's configuration holds, against certificates minted per test,
// and which pair a handshake presents across a reload. The handshakes of each
// listener are exercised by the server's listener tests.
// -------------------------------------------------------------------------------

package tlsconfig

import (
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/afreidah/vagabond/internal/tlsconfig/tlstest"
)

// -------------------------------------------------------------------------
// SERVER
// -------------------------------------------------------------------------

// Without a CA a listener presents its certificate, through its pair, and
// asks for none.
func TestServer_WithoutCA(t *testing.T) {
	certFile, keyFile := tlstest.NewCA(t).Server(t)

	cfg, pair, err := Server(certFile, keyFile, "", tls.RequireAndVerifyClientCert)
	if err != nil {
		t.Fatalf("Server() = %v", err)
	}

	if pair.Name() != "server" || len(cfg.Certificates) != 0 || cfg.GetCertificate == nil {
		t.Errorf("pair names %q, config = %+v; want the pair presented through GetCertificate", pair.Name(), cfg)
	}

	if cfg.ClientCAs != nil || cfg.ClientAuth != tls.NoClientCert {
		t.Errorf("config = %+v, want no client verification", cfg)
	}

	if cfg.MinVersion != tls.VersionTLS13 {
		t.Errorf("MinVersion = %x, want TLS 1.3", cfg.MinVersion)
	}
}

// With a CA, as a file or a directory, client certificates are verified
// against it as asked.
func TestServer_WithCA(t *testing.T) {
	ca := tlstest.NewCA(t)
	certFile, keyFile := ca.Server(t)

	for name, path := range map[string]string{"file": ca.File, "directory": ca.Dir} {
		t.Run(name, func(t *testing.T) {
			cfg, _, err := Server(certFile, keyFile, path, tls.VerifyClientCertIfGiven)
			if err != nil {
				t.Fatalf("Server() = %v", err)
			}

			if cfg.ClientCAs == nil || cfg.ClientAuth != tls.VerifyClientCertIfGiven {
				t.Errorf("ClientCAs = %v, ClientAuth = %v; want the CA, verified if given", cfg.ClientCAs, cfg.ClientAuth)
			}
		})
	}
}

// A pair or a CA that cannot be read fails, naming the file.
func TestServer_Unreadable(t *testing.T) {
	ca := tlstest.NewCA(t)
	certFile, keyFile := ca.Server(t)
	missing := filepath.Join(t.TempDir(), "missing.pem")

	tests := map[string]struct {
		cert, key, ca, want string
	}{
		"missing certificate":   {cert: missing, key: keyFile, want: "loading the certificate " + missing},
		"mismatched key":        {cert: certFile, key: ca.File, want: "loading the certificate " + certFile},
		"missing CA":            {cert: certFile, key: keyFile, ca: missing, want: "loading the CA from " + missing},
		"CA that is not a cert": {cert: certFile, key: keyFile, ca: keyFile, want: "loading the CA from " + keyFile},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, _, err := Server(tt.cert, tt.key, tt.ca, tls.RequireAndVerifyClientCert)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Server() = %v, want it to mention %q", err, tt.want)
			}
		})
	}
}

// -------------------------------------------------------------------------
// CLIENT
// -------------------------------------------------------------------------

// Without a CA or a certificate a client trusts the system's roots and
// presents nothing.
func TestClient_Bare(t *testing.T) {
	cfg, pair, err := Client("", "", "", "vagabond.example")
	if err != nil {
		t.Fatalf("Client() = %v", err)
	}

	if cfg.RootCAs != nil || pair != nil || cfg.GetClientCertificate != nil || cfg.ServerName != "vagabond.example" {
		t.Errorf("config = %+v, pair = %v; want system roots, no certificate, the given name", cfg, pair)
	}

	if cfg.MinVersion != tls.VersionTLS13 {
		t.Errorf("MinVersion = %x, want TLS 1.3", cfg.MinVersion)
	}
}

// With a CA and a certificate a client verifies the server against the CA and
// presents its certificate.
func TestClient_Mutual(t *testing.T) {
	ca := tlstest.NewCA(t)
	certFile, keyFile := ca.Client(t, "ci")

	cfg, pair, err := Client(ca.File, certFile, keyFile, "")
	if err != nil {
		t.Fatalf("Client() = %v", err)
	}

	if cfg.RootCAs == nil || pair.Name() != "ci" || cfg.GetClientCertificate == nil {
		t.Errorf("config = %+v, pair names %q; want the CA and the certificate for ci", cfg, pair.Name())
	}
}

// A certificate without its key, or a CA that cannot be read, fails.
func TestClient_Unreadable(t *testing.T) {
	ca := tlstest.NewCA(t)
	certFile, _ := ca.Client(t, "ci")

	if _, _, err := Client("", certFile, "", ""); err == nil {
		t.Error("Client(certificate, no key) = nil error")
	}

	if _, _, err := Client(filepath.Join(t.TempDir(), "missing.pem"), "", "", ""); err == nil {
		t.Error("Client(missing CA) = nil error")
	}
}

// -------------------------------------------------------------------------
// RELOADING
// -------------------------------------------------------------------------

// A renewal written over the same files is presented from the next handshake
// on once reloaded, by the listener and the dialer alike, and not before.
func TestPair_Reload(t *testing.T) {
	ca := tlstest.NewCA(t)
	serverCert, serverKey := ca.Server(t)
	clientCert, clientKey := ca.Client(t, "box1")

	serverCfg, serverPair, err := Server(serverCert, serverKey, ca.File, tls.RequireAndVerifyClientCert)
	if err != nil {
		t.Fatalf("Server() = %v", err)
	}

	clientCfg, clientPair, err := Client(ca.File, clientCert, clientKey, "localhost")
	if err != nil {
		t.Fatalf("Client() = %v", err)
	}

	oldServer, oldClient := handshake(t, serverCfg, clientCfg)

	ca.Server(t)
	ca.Client(t, "box1")

	if gotServer, gotClient := handshake(t, serverCfg, clientCfg); !gotServer.Equal(oldServer) || !gotClient.Equal(oldClient) {
		t.Error("before Reload, a handshake presented the renewed pair")
	}

	if err := errors.Join(serverPair.Reload(), clientPair.Reload()); err != nil {
		t.Fatalf("Reload() = %v", err)
	}

	if gotServer, gotClient := handshake(t, serverCfg, clientCfg); gotServer.Equal(oldServer) || gotClient.Equal(oldClient) {
		t.Error("after Reload, a handshake presented the pair before")
	}
}

// A pair that cannot be read, or that names another common name, is refused,
// and the pair before stays in use.
func TestPair_ReloadRefused(t *testing.T) {
	ca := tlstest.NewCA(t)
	certFile, keyFile := ca.Client(t, "box1")

	_, pair, err := Client("", certFile, keyFile, "")
	if err != nil {
		t.Fatalf("Client() = %v", err)
	}

	before := pair.cert.Load()
	otherCert, otherKey := ca.Client(t, "box2")

	rename := func(from, to string) {
		if err := os.Rename(from, to); err != nil {
			t.Fatal(err)
		}
	}

	rename(otherCert, certFile)
	rename(otherKey, keyFile)

	if err := pair.Reload(); err == nil || !strings.Contains(err.Error(), `names "box2", not "box1"`) {
		t.Errorf("another name: Reload() = %v, want it refused", err)
	}

	if err := os.WriteFile(certFile, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := pair.Reload(); err == nil || !strings.Contains(err.Error(), "loading the certificate "+certFile) {
		t.Errorf("unreadable: Reload() = %v, want it refused", err)
	}

	if pair.cert.Load() != before {
		t.Error("a refused reload replaced the pair before")
	}
}

// -------------------------------------------------------------------------
// PEERS
// -------------------------------------------------------------------------

// The peer's name is the common name on its verified certificate, and empty
// without TLS or without a verified certificate.
func TestPeerName(t *testing.T) {
	verified := &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{
		{{Subject: pkix.Name{CommonName: "alice"}}},
	}}

	for _, tc := range []struct {
		name string
		cs   *tls.ConnectionState
		want string
	}{
		{"no TLS", nil, ""},
		{"no certificate", &tls.ConnectionState{}, ""},
		{"verified certificate", verified, "alice"},
	} {
		if got := PeerName(tc.cs); got != tc.want {
			t.Errorf("%s: PeerName() = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// -------------------------------------------------------------------------
// HELPERS
// -------------------------------------------------------------------------

// handshake connects a dialer to a listener on loopback and returns the
// certificate each side presented: the server's as the client saw it, and the
// client's as the server saw it.
func handshake(t *testing.T, serverCfg, clientCfg *tls.Config) (server, client *x509.Certificate) {
	t.Helper()

	listener, err := tls.Listen("tcp", "127.0.0.1:0", serverCfg)
	if err != nil {
		t.Fatalf("Listen() = %v", err)
	}

	defer func() { _ = listener.Close() }()

	seen := make(chan *x509.Certificate, 1)

	go func() {
		defer close(seen)

		conn, err := listener.Accept()
		if err != nil {
			return
		}

		defer func() { _ = conn.Close() }()

		if tlsConn := conn.(*tls.Conn); tlsConn.HandshakeContext(t.Context()) == nil {
			seen <- tlsConn.ConnectionState().PeerCertificates[0]
		}
	}()

	conn, err := (&tls.Dialer{Config: clientCfg}).DialContext(t.Context(), "tcp", listener.Addr().String())
	if err != nil {
		t.Fatalf("DialContext() = %v", err)
	}

	defer func() { _ = conn.Close() }()

	client, ok := <-seen
	if !ok {
		t.Fatal("the listener's handshake failed")
	}

	return conn.(*tls.Conn).ConnectionState().PeerCertificates[0], client
}
