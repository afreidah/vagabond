// -------------------------------------------------------------------------------
// Upkeep Tests
//
// Author: Alex Freidah
//
// Reloading the TLS certificates as an upkeep task, against certificates
// minted per test: renewed pairs are swapped in, and a pair that fails is
// counted without holding back the others. Collecting at once through the
// API, under the server's retention, and failing when the cache bucket does.
// -------------------------------------------------------------------------------

package server

import (
	"crypto/tls"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/afreidah/vagabond/internal/api"
	"github.com/afreidah/vagabond/internal/cache"
	"github.com/afreidah/vagabond/internal/config"
	"github.com/afreidah/vagabond/internal/execution"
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

// POST /v1/system/gc collects at once under the server's retention and answers
// with what it deleted: under an hour for output and a day for records and
// events, the output of an execution that ended two hours ago, and a dispatch
// done two days ago with its execution. Output that ended now, and the events
// written now, stay.
func TestSystemGC(t *testing.T) {
	now := time.Now()
	h := loggedHarness(t, nil, WithRetention(execution.Retention{Logs: time.Hour, Executions: 24 * time.Hour, Events: 24 * time.Hour}))

	old, oldLease := ended(t, h.executions, now.Add(-2*time.Hour), 0)
	recent, recentLease := ended(t, h.executions, now, 0)

	for id, lease := range map[execution.ID]execution.Lease{old: oldLease, recent: recentLease} {
		if err := h.executions.AppendLog(t.Context(), id, 0, []byte("output"), 0, lease); err != nil {
			t.Fatalf("AppendLog() = %v", err)
		}
	}

	done, doneLease := ended(t, h.executions, now.Add(-3*24*time.Hour), 0)

	r, err := h.executions.Get(t.Context(), done)
	if err != nil {
		t.Fatalf("Get() = %v", err)
	}

	if err := h.executions.CloseDispatch(t.Context(), r.Dispatch, doneLease, now.Add(-2*24*time.Hour)); err != nil {
		t.Fatalf("CloseDispatch() = %v", err)
	}

	var got api.Collected

	if status := h.call(t, http.MethodPost, "/v1/system/gc", nil, &got); status != http.StatusOK ||
		got != (api.Collected{Logs: 1, Dispatches: 1, Executions: 1}) {
		t.Fatalf("POST /v1/system/gc = %d %+v, want one output, and one dispatch with its execution", status, got)
	}

	for id, want := range map[execution.ID]string{old: "", recent: "output"} {
		if status, _, body := h.getLogs(t, id.String(), ""); status != http.StatusOK || body != want {
			t.Errorf("logs of %s = %d %q, want %q", id, status, body, want)
		}
	}

	if status := h.call(t, http.MethodGet, "/v1/execution/"+done.String(), nil, nil); status != http.StatusNotFound {
		t.Errorf("GET of the collected execution = %d, want 404", status)
	}
}

// A cache bucket that refuses the listing fails the collection, after the
// server asked it.
func TestSystemGC_CacheBucketRefuses(t *testing.T) {
	var asked atomic.Bool

	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Store(true)
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(refusing.Close)

	cfg := &config.CacheBlock{Endpoint: refusing.URL, Bucket: "caches", AccessKeyID: "vagabond"}

	bucket, err := cache.New(cfg, "secret", telemetry.Discard())
	if err != nil {
		t.Fatalf("cache.New() = %v", err)
	}

	h := loggedHarness(t, nil, WithCaches(bucket))

	if status := h.call(t, http.MethodPost, "/v1/system/gc", nil, nil); status != http.StatusInternalServerError || !asked.Load() {
		t.Errorf("POST /v1/system/gc = %d, asked the bucket %t; want 500 after asking", status, asked.Load())
	}
}
