// -------------------------------------------------------------------------------
// TLS Configuration
//
// Author: Alex Freidah
//
// A listener presents its certificate and, given a CA, verifies its clients'
// certificates against it. A client verifies the server against a CA, or the
// system's roots without one, and presents its own certificate when it has
// one. Once connected, either side can read the other's name from the
// certificate it verified. A certificate and key are read again on Reload, so
// a renewal needs no restart; the CA is read once.
// -------------------------------------------------------------------------------

package tlsconfig

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"os"
	"sync/atomic"

	"github.com/hashicorp/go-rootcerts"
)

// -------------------------------------------------------------------------
// CONFIGURATIONS
// -------------------------------------------------------------------------

// Server is a listener's TLS: the certificate and key it presents, through the
// returned Pair, and, when caFile is set, the CA client certificates are
// verified against under auth. Without a CA no client certificate is asked for.
func Server(certFile, keyFile, caFile string, auth tls.ClientAuthType) (*tls.Config, *Pair, error) {
	pair, err := loadPair(certFile, keyFile)
	if err != nil {
		return nil, nil, err
	}

	// Go asks GetCertificate only while Certificates is empty
	cfg := &tls.Config{GetCertificate: pair.serverCertificate, MinVersion: tls.VersionTLS13}

	if caFile != "" {
		if cfg.ClientCAs, err = loadCA(caFile); err != nil {
			return nil, nil, err
		}

		cfg.ClientAuth = auth
	}

	return cfg, pair, nil
}

// Client is a dialer's TLS: the CA the server's certificate must chain to, or
// the system's roots when caFile is empty; the certificate and key it presents
// through the returned Pair, when both are set, or a nil Pair; and the name
// the server's certificate must carry. An HTTPS client may leave serverName to
// the URL's host.
func Client(caFile, certFile, keyFile, serverName string) (*tls.Config, *Pair, error) {
	cfg := &tls.Config{ServerName: serverName, MinVersion: tls.VersionTLS13}

	if caFile != "" {
		pool, err := loadCA(caFile)
		if err != nil {
			return nil, nil, err
		}

		cfg.RootCAs = pool
	}

	if certFile == "" && keyFile == "" {
		return cfg, nil, nil
	}

	pair, err := loadPair(certFile, keyFile)
	if err != nil {
		return nil, nil, err
	}

	cfg.GetClientCertificate = pair.clientCertificate

	return cfg, pair, nil
}

// PeerName is the common name on the certificate the other side presented
// and the handshake verified. It is empty without TLS or without a verified
// certificate.
func PeerName(cs *tls.ConnectionState) string {
	if cs == nil || len(cs.VerifiedChains) == 0 {
		return ""
	}

	return cs.VerifiedChains[0][0].Subject.CommonName
}

// -------------------------------------------------------------------------
// CERTIFICATE PAIRS
// -------------------------------------------------------------------------

// Pair is a certificate and its key, read from their files and read again by
// Reload. A handshake presents the pair last read whole, so one that fails to
// load leaves the one before in use.
type Pair struct {
	certFile, keyFile string
	cert              atomic.Pointer[tls.Certificate]
}

// loadPair reads a certificate and its key into a Pair.
func loadPair(certFile, keyFile string) (*Pair, error) {
	p := &Pair{certFile: certFile, keyFile: keyFile}
	if err := p.Reload(); err != nil {
		return nil, err
	}

	return p, nil
}

// Reload reads the certificate and key again and presents them from the next
// handshake on. A pair naming another common name is refused, since a peer may
// know this side by it: changing the name takes a restart.
func (p *Pair) Reload() error {
	cert, err := tls.LoadX509KeyPair(p.certFile, p.keyFile)
	if err != nil {
		return fmt.Errorf("loading the certificate %s: %w", p.certFile, err)
	}

	if name := p.Name(); name != "" && cert.Leaf.Subject.CommonName != name {
		return fmt.Errorf("the certificate %s names %q, not %q: changing the name takes a restart",
			p.certFile, cert.Leaf.Subject.CommonName, name)
	}

	p.cert.Store(&cert)

	return nil
}

// Name is the common name of the certificate the pair presents, or empty
// before one is read.
func (p *Pair) Name() string {
	cert := p.cert.Load()
	if cert == nil {
		return ""
	}

	return cert.Leaf.Subject.CommonName
}

// serverCertificate is the pair a listener presents, as tls.Config's
// GetCertificate.
func (p *Pair) serverCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	return p.cert.Load(), nil
}

// clientCertificate is the pair a dialer presents, as tls.Config's
// GetClientCertificate.
func (p *Pair) clientCertificate(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
	return p.cert.Load(), nil
}

// -------------------------------------------------------------------------
// CA
// -------------------------------------------------------------------------

// loadCA reads the CA certificates in path, a PEM file or a directory of them.
func loadCA(path string) (*x509.CertPool, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("loading the CA from %s: %w", path, err)
	}

	load := rootcerts.LoadCAFile
	if info.IsDir() {
		load = rootcerts.LoadCAPath
	}

	pool, err := load(path)
	if err != nil {
		return nil, fmt.Errorf("loading the CA from %s: %w", path, err)
	}

	return pool, nil
}
