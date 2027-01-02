// -------------------------------------------------------------------------------
// Audit Log Tests
//
// Author: Alex Freidah
//
// Every request that changes something is audited whatever its outcome,
// naming who sent it and what it acted on, and so is every refused request;
// a read that is let through is not. A request refused for lacking a client
// certificate is audited too.
// -------------------------------------------------------------------------------

package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/afreidah/vagabond/internal/api"
	"github.com/afreidah/vagabond/internal/testkit"
)

// -------------------------------------------------------------------------
// FIXTURES
// -------------------------------------------------------------------------

// audited is every audit line written to out, each as its JSON fields.
func audited(t *testing.T, out string) []map[string]any {
	t.Helper()

	var lines []map[string]any

	for line := range strings.Lines(out) {
		var fields map[string]any
		if err := json.Unmarshal([]byte(line), &fields); err != nil {
			t.Fatalf("a log line is not JSON: %q", line)
		}

		if fields["msg"] == "audit" {
			lines = append(lines, fields)
		}
	}

	return lines
}

// mismatched names each field of want that line lacks or holds differently,
// and each of absent that line holds.
func mismatched(line, want map[string]any, absent ...string) []string {
	var wrong []string

	for key, value := range want {
		if line[key] != value {
			wrong = append(wrong, key)
		}
	}

	for _, key := range absent {
		if _, ok := line[key]; ok {
			wrong = append(wrong, key)
		}
	}

	return wrong
}

// -------------------------------------------------------------------------
// AUDIT LOG
// -------------------------------------------------------------------------

// Each write, successful or not, and each refusal is one audit line naming the
// caller and what the request acted on, from its path, its body or its answer;
// a read let through writes none.
func TestAudit_WritesAndRefusals(t *testing.T) {
	var out testkit.Buffer

	h := tokenHarness(t, jsonTelemetry(&out, nil))
	writer, reader, admin := h.as(writerSecret), h.as(readerSecret), h.as(adminSecret)

	var dispatched api.DispatchResponse

	steps := []struct {
		sender       *harness
		method, path string
		body, into   any
		status       int
	}{
		{writer, http.MethodPost, "/v1/jobs", api.RegisterRequest{Source: helloJob}, nil, http.StatusOK},
		{writer, http.MethodPost, "/v1/job/hello/dispatch", api.DispatchRequest{Meta: map[string]string{"version": "1"}}, &dispatched, http.StatusOK},
		{writer, http.MethodPost, "/v1/job/hello/dispatch", api.DispatchRequest{}, nil, http.StatusBadRequest},
		{reader, http.MethodGet, "/v1/jobs", nil, nil, http.StatusOK},
		{h, http.MethodGet, "/v1/providers", nil, nil, http.StatusUnauthorized},
		{reader, http.MethodDelete, "/v1/job/hello", nil, nil, http.StatusForbidden},
		{admin, http.MethodPost, "/v1/provider/fn/disable", nil, nil, http.StatusOK},
	}

	for _, s := range steps {
		if status := s.sender.call(t, s.method, s.path, s.body, s.into); status != s.status {
			t.Fatalf("%s %s = %d, want %d", s.method, s.path, status, s.status)
		}
	}

	want := []struct {
		fields map[string]any
		absent []string
	}{
		{map[string]any{"caller": "writer", "method": "POST", "path": "/v1/jobs", "status": 200.0, "namespace": "default", "job": "hello", "job_version": 1.0}, []string{"error"}},
		{map[string]any{"caller": "writer", "status": 200.0, "namespace": "default", "job": "hello", "job_version": 1.0, "dispatch_id": dispatched.DispatchID}, nil},
		{map[string]any{"caller": "writer", "status": 400.0, "job": "hello"}, []string{"dispatch_id"}},
		{map[string]any{"method": "GET", "path": "/v1/providers", "status": 401.0, "error": "this server requires an API token"}, []string{"caller"}},
		{map[string]any{"caller": "reader", "method": "DELETE", "status": 403.0, "job": "hello",
			"error": `token "reader" has no write access to namespace "default"`}, nil},
		{map[string]any{"caller": "admin", "status": 200.0, "provider": "fn"}, nil},
	}

	lines := audited(t, out.String())
	if len(lines) != len(want) {
		t.Fatalf("%d audit lines, want %d:\n%s", len(lines), len(want), out.String())
	}

	for i, w := range want {
		common := map[string]any{"level": "AUDIT", "component": "audit"}
		if wrong := mismatched(lines[i], common); len(wrong) > 0 {
			t.Errorf("audit line %d = %v, wrong %v", i+1, lines[i], wrong)
		}

		if wrong := mismatched(lines[i], w.fields, w.absent...); len(wrong) > 0 {
			t.Errorf("audit line %d = %v, wrong %v", i+1, lines[i], wrong)
		}

		if _, ok := lines[i]["remote_addr"]; !ok {
			t.Errorf("audit line %d = %v, want the client's address", i+1, lines[i])
		}
	}

	if _, ok := lines[0]["duration"]; !ok {
		t.Errorf("audit line 1 = %v, want how long it took", lines[0])
	}
}

// A request without a client certificate, where one is required, is refused
// before routing and still audited.
func TestAudit_MissingCertificate(t *testing.T) {
	var out testkit.Buffer

	reg, led := fixtures(t)
	s := New(reg, led, memoryStores(), jsonTelemetry(&out, nil))

	srv := httptest.NewServer(s.requireCertificate(s.Handler()))
	t.Cleanup(srv.Close)

	if status := fetch(t, srv.URL, "/v1/jobs", nil); status != http.StatusUnauthorized {
		t.Fatalf("GET /v1/jobs without a certificate = %d, want 401", status)
	}

	lines := audited(t, out.String())
	if len(lines) != 1 {
		t.Fatalf("%d audit lines, want 1:\n%s", len(lines), out.String())
	}

	want := map[string]any{"path": "/v1/jobs", "status": 401.0, "error": "this server requires a client certificate"}
	if wrong := mismatched(lines[0], want, "duration"); len(wrong) > 0 {
		t.Errorf("audit line = %v, wrong %v", lines[0], wrong)
	}
}

// What a route names in its path is written under the key its pattern gives
// it, and a route naming nothing gives no key.
func TestPathTarget(t *testing.T) {
	tests := []struct {
		pattern, path, key, value string
	}{
		{"POST /v1/job/{name}/dispatch", "/v1/job/build/dispatch", "job", "build"},
		{"DELETE /v1/dispatch/{id}", "/v1/dispatch/d1", "dispatch_id", "d1"},
		{"DELETE /v1/execution/{id}", "/v1/execution/e1", "execution_id", "e1"},
		{"POST /v1/node/{name}/drain", "/v1/node/box1/drain", "node", "box1"},
		{"POST /v1/system/gc", "/v1/system/gc", "", ""},
	}

	for _, tt := range tests {
		mux := http.NewServeMux()
		mux.HandleFunc(tt.pattern, func(_ http.ResponseWriter, r *http.Request) {
			if key, value := pathTarget(r); key != tt.key || value != tt.value {
				t.Errorf("pathTarget() for %s = %q, %q; want %q, %q", tt.path, key, value, tt.key, tt.value)
			}
		})

		method, _, _ := strings.Cut(tt.pattern, " ")
		mux.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), method, tt.path, nil))
	}
}
