// -------------------------------------------------------------------------------
// Upkeep Tests
//
// Author: Alex Freidah
//
// Reloading the TLS certificates as an upkeep task, against certificates
// minted per test: renewed pairs are swapped in, and a pair that fails is
// counted without holding back the others.
// -------------------------------------------------------------------------------

package server

import (
	"crypto/tls"
	"log/slog"
	"os"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/afreidah/vagabond/internal/telemetry"
	"github.com/afreidah/vagabond/internal/tlsconfig"
	"github.com/afreidah/vagabond/internal/tlsconfig/tlstest"
)

// A reload swaps in each renewed pair and counts an ok run; a pair that fails
// counts a failed run and keeps the pair before, while the others still
// reload. A nil pair, a listener without TLS, is skipped.
func TestReloadCertificates(t *testing.T) {
	ca := tlstest.NewCA(t)
	serverCert, serverKey := ca.Server(t)
	clientCert, clientKey := ca.Client(t, "box1")

	serverCfg, serverPair, err := tlsconfig.Server(serverCert, serverKey, "", tls.NoClientCert)
	if err != nil {
		t.Fatalf("Server() = %v", err)
	}

	_, clientPair, err := tlsconfig.Client("", clientCert, clientKey, "")
	if err != nil {
		t.Fatalf("Client() = %v", err)
	}

	s := &Server{tel: telemetry.Of(slog.New(slog.DiscardHandler), nil)}
	runs := s.tel.Metrics.Upkeep.Runs

	// presented is the certificate the listener would present now
	presented := func() *tls.Certificate {
		cert, _ := serverCfg.GetCertificate(nil)

		return cert
	}

	before := presented()

	ca.Server(t)
	s.ReloadCertificates(t.Context(), serverPair, nil)

	if presented() == before || testutil.ToFloat64(runs.WithLabelValues("certificates", "ok")) != 1 {
		t.Error("a renewed pair was not swapped in, or the run not counted ok")
	}

	if err := os.WriteFile(clientCert, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}

	before = presented()

	ca.Server(t)
	s.ReloadCertificates(t.Context(), clientPair, serverPair)

	if presented() == before || testutil.ToFloat64(runs.WithLabelValues("certificates", "failed")) != 1 {
		t.Error("a failing pair held back the other, or the run was not counted failed")
	}

	if clientPair.Name() != "box1" {
		t.Errorf("the failing pair names %q, want the pair before, box1", clientPair.Name())
	}
}
