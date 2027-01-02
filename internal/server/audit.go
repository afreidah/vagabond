// -------------------------------------------------------------------------------
// Audit Log
//
// Author: Alex Freidah
//
// One line per request that changes something, whatever its outcome, and per
// refused request on any route: who sent it, from where, what it acted on and
// how it ended. Lines go to the server's log output at the audit level, which
// every -log-level writes. No request body is written, so no metadata value,
// payload or job source reaches the log.
// -------------------------------------------------------------------------------

package server

import (
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/afreidah/vagabond/internal/api"
	"github.com/afreidah/vagabond/internal/telemetry"
)

// audit writes the audit line for r, answered with status after took, when
// its route changes something or it was refused. A zero took leaves the
// duration out.
func (s *Server) audit(r *http.Request, c *call, status int, took time.Duration) {
	refused := status == http.StatusUnauthorized || status == http.StatusForbidden
	if c.need < Write && !refused {
		return
	}

	attrs := []slog.Attr{
		slog.String("remote_addr", r.RemoteAddr),
		slog.String("method", r.Method),
		slog.String("path", r.URL.Path),
		slog.Int("status", status),
	}

	if took > 0 {
		attrs = append(attrs, slog.Duration("duration", took))
	}

	// What the request acted on, from its path, its body and its answer
	key, value := pathTarget(r)
	attrs = present(attrs, "caller", caller(r), "namespace", c.namespace, "job", c.job, key, value)

	switch a := c.answer.(type) {
	case api.DispatchResponse:
		attrs = append(attrs, slog.Int64("job_version", a.JobVersion), slog.String("dispatch_id", a.DispatchID))
	case api.RegisterResponse:
		attrs = append(attrs, slog.Int64("job_version", a.Version))
	}

	attrs = present(attrs, "error", c.err)

	s.auditor.LogAttrs(r.Context(), telemetry.LevelAudit, "audit", attrs...)
}

// pathTarget is what r's route names in its path, as the log key it is
// written under and its value: the path segment before the wildcard, with _id
// added for an {id}, so /v1/node/{name} names a node and /v1/dispatch/{id} a
// dispatch_id. A route naming nothing in its path gives empty strings.
func pathTarget(r *http.Request) (string, string) {
	_, pattern, _ := strings.Cut(r.Pattern, " ")
	segments := strings.Split(pattern, "/")

	for i := 1; i < len(segments); i++ {
		switch segments[i] {
		case "{name}":
			return segments[i-1], r.PathValue("name")
		case "{id}":
			return segments[i-1] + "_id", r.PathValue("id")
		}
	}

	return "", ""
}

// present appends each key and value of pairs to attrs, leaving out those
// whose key or value is empty.
func present(attrs []slog.Attr, pairs ...string) []slog.Attr {
	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i] != "" && pairs[i+1] != "" {
			attrs = append(attrs, slog.String(pairs[i], pairs[i+1]))
		}
	}

	return attrs
}
