// -------------------------------------------------------------------------------
// Logging Tests
//
// Author: Alex Freidah
//
// Both formats, the level, durations written as text, the component name,
// context fields reaching every line without leaking between contexts derived
// from one, and the trace and span IDs of a line logged under a span.
// -------------------------------------------------------------------------------

package telemetry

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// A JSON line carries the component, the line's own fields, the context's,
// and a duration as text.
func TestNewLogger_JSON(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer

	ctx := With(With(t.Context(), "dispatch_id", "d1"), "execution_id", "e1")
	Of(NewLogger(&buf, Options{JSON: true}), nil).Named("dispatch").
		InfoContext(ctx, "dispatch finished", "took", 1500*time.Millisecond)

	var line map[string]any
	if err := json.Unmarshal(buf.Bytes(), &line); err != nil {
		t.Fatalf("%v in %q", err, buf.String())
	}

	want := map[string]any{
		"level": "INFO", "msg": "dispatch finished", "component": "dispatch",
		"took": "1.5s", "dispatch_id": "d1", "execution_id": "e1",
	}

	for key, value := range want {
		if line[key] != value {
			t.Errorf("%s = %v, want %v in %q", key, line[key], value, buf.String())
		}
	}

	if _, ok := line["trace_id"]; ok {
		t.Errorf("a line under no span carries a trace: %q", buf.String())
	}
}

// Text is the default, and a line below the level is not written.
func TestNewLogger_TextAtLevel(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer

	logger := NewLogger(&buf, Options{Level: slog.LevelWarn})
	logger.InfoContext(t.Context(), "below the level")
	logger.WarnContext(With(t.Context(), "node", "n1"), "node disconnected")

	if got := buf.String(); strings.Contains(got, "below the level") ||
		!strings.Contains(got, `level=WARN msg="node disconnected" node=n1`) {
		t.Errorf("logged %q, want only the warning with its context field", got)
	}
}

// An audit line is written at every level, even error, as AUDIT in both
// formats.
func TestNewLogger_AuditAtEveryLevel(t *testing.T) {
	t.Parallel()

	for _, asJSON := range []bool{false, true} {
		var buf bytes.Buffer

		NewLogger(&buf, Options{Level: slog.LevelError, JSON: asJSON}).Log(t.Context(), LevelAudit, "audit")

		want := `level=AUDIT msg=audit`
		if asJSON {
			want = `"level":"AUDIT","msg":"audit"`
		}

		if got := buf.String(); !strings.Contains(got, want) {
			t.Errorf("logged %q, want %q", got, want)
		}
	}
}

// Fields added to the logger come before the context's, and a group the
// logger opens holds the context's fields too.
func TestNewLogger_AttrsAndGroups(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer

	ctx := With(t.Context(), "execution_id", "e1")
	NewLogger(&buf, Options{}).With("pool", "lab").WithGroup("task").InfoContext(ctx, "started", "name", "build")

	if got, want := buf.String(), "pool=lab task.name=build task.execution_id=e1"; !strings.Contains(got, want) {
		t.Errorf("logged %q, want it to contain %q", got, want)
	}
}

// A line logged under a span carries its trace and span IDs after the
// context's fields.
func TestNewLogger_SpanIDs(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer

	tel := Of(NewLogger(&buf, Options{}), sdktrace.NewTracerProvider())
	ctx, end := tel.Start(With(t.Context(), "job", "build"), Op{Name: "work"})

	tel.InfoContext(ctx, "working")
	end(nil)

	span := trace.SpanContextFromContext(ctx)
	want := "job=build trace_id=" + span.TraceID().String() + " span_id=" + span.SpanID().String()

	if got := buf.String(); !strings.Contains(got, want) {
		t.Errorf("logged %q, want it to contain %q", got, want)
	}
}

// Two contexts derived from one each carry the parent's fields and their own,
// never each other's, even when the parent's fields have room to grow.
func TestWith_SiblingsStayApart(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer

	logger := NewLogger(&buf, Options{})

	// Three appends leave the parent's fields with spare capacity
	parent := With(With(With(t.Context(), "namespace", "default"), "job", "build"), "dispatch_id", "d1")
	first := With(parent, "execution_id", "e1")
	second := With(parent, "execution_id", "e2")

	logger.InfoContext(first, "first")

	if got := buf.String(); !strings.Contains(got, "dispatch_id=d1 execution_id=e1") || strings.Contains(got, "e2") {
		t.Errorf("first logged %q", got)
	}

	buf.Reset()
	logger.InfoContext(second, "second")

	if got := buf.String(); !strings.Contains(got, "dispatch_id=d1 execution_id=e2") || strings.Contains(got, "e1") {
		t.Errorf("second logged %q", got)
	}
}
