// -------------------------------------------------------------------------------
// Logging
//
// Author: Alex Freidah
//
// The logger telemetry carries. Text is the default and JSON is for log
// collectors. Fields set on a context are added to every line logged with it,
// after the line's own, and a line logged under a span carries its trace and
// span IDs, so a trace leads to its lines and a line to its trace.
// -------------------------------------------------------------------------------

package telemetry

import (
	"context"
	"io"
	"log/slog"
	"slices"

	"go.opentelemetry.io/otel/trace"
)

// -------------------------------------------------------------------------
// LOGGER
// -------------------------------------------------------------------------

// LevelAudit is the level audit lines are written at. It is above error, so
// every -log-level writes them, and they print as AUDIT.
const LevelAudit = slog.LevelError + 4

// NewLogger builds the logger o describes, writing to w. Every line carries
// the fields its context holds and the span it was logged under, and a
// duration prints as text, such as "1.5s", in JSON as well.
func NewLogger(w io.Writer, o Options) *slog.Logger {
	opts := &slog.HandlerOptions{Level: o.Level, ReplaceAttr: replaceAttr}

	var h slog.Handler = slog.NewTextHandler(w, opts)
	if o.JSON {
		h = slog.NewJSONHandler(w, opts)
	}

	return slog.New(contextHandler{h})
}

// replaceAttr writes a duration as its String form, which the JSON handler
// would otherwise write as a count of nanoseconds, and LevelAudit as AUDIT in
// place of slog's ERROR+4.
func replaceAttr(_ []string, a slog.Attr) slog.Attr {
	switch {
	case a.Value.Kind() == slog.KindDuration:
		a.Value = slog.StringValue(a.Value.Duration().String())
	case a.Key == slog.LevelKey && a.Value.Any() == LevelAudit:
		a.Value = slog.StringValue("AUDIT")
	}

	return a
}

// -------------------------------------------------------------------------
// CONTEXT FIELDS
// -------------------------------------------------------------------------

// fieldsKey is the context key that With keeps fields under.
type fieldsKey struct{}

// With returns ctx carrying args, key-value pairs as slog takes them, after
// any fields ctx carries already. A logger from NewLogger adds them to every
// line logged with the returned context or one derived from it.
func With(ctx context.Context, args ...any) context.Context {
	fields, _ := ctx.Value(fieldsKey{}).([]any)

	// Clipped, so two contexts derived from one never share the new fields
	return context.WithValue(ctx, fieldsKey{}, append(slices.Clip(fields), args...))
}

// contextHandler adds the fields a record's context carries, then the trace
// and span IDs of the span it carries, before handing the record on.
type contextHandler struct {
	slog.Handler
}

// Handle adds the context's fields and span to a clone of r, leaving the
// caller's record as it was, and hands the clone on.
func (h contextHandler) Handle(ctx context.Context, r slog.Record) error { //nolint:gocritic // slog.Handler takes the record by value
	fields, _ := ctx.Value(fieldsKey{}).([]any)
	span := trace.SpanContextFromContext(ctx)

	if len(fields) > 0 || span.IsValid() {
		r = r.Clone()
		r.Add(fields...)
	}

	if span.IsValid() {
		r.AddAttrs(slog.String("trace_id", span.TraceID().String()), slog.String("span_id", span.SpanID().String()))
	}

	return h.Handler.Handle(ctx, r)
}

// WithAttrs returns a handler adding attrs to every line, still followed by
// the context's fields.
func (h contextHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return contextHandler{h.Handler.WithAttrs(attrs)}
}

// WithGroup returns a handler writing every later attribute under name, the
// context's fields included.
func (h contextHandler) WithGroup(name string) slog.Handler {
	return contextHandler{h.Handler.WithGroup(name)}
}
