// Package telemetry builds the logger, tracer and metrics the server and agent
// commands write through, once from their flags, and hands them to every
// component as one value. A component names itself with Named, logs through
// the value's own logger methods, starts spans with Start and Run, and counts
// in its Metrics.
//
// A field set on a context with With reaches every line logged with that
// context, including lines written several packages below the code that set
// it: the server sets a dispatch's ID where the dispatch starts, and the
// dispatcher's own lines about that dispatch carry it. A line logged under a
// span carries the span's trace and span IDs as well.
//
// Each Telemetry has a registry of its own, so a test builds one with Of and
// reads back what the code under it counted, and two servers in one process
// never share a metric.
package telemetry
