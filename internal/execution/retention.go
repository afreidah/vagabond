// -------------------------------------------------------------------------------
// Retention
//
// Author: Alex Freidah
//
// How long what a run leaves behind is kept once it is over, and what one
// collection of it deleted. Output, the bulk of it, is kept for less time than
// the records of a dispatch and its executions, which are history. Events are
// kept for a reader to resume from.
// -------------------------------------------------------------------------------

package execution

import "time"

// Retention is how long an execution's output is kept after it ends, how long
// a dispatch's record and its executions' are kept after it is done, and how
// long an event is kept after it is written. Output goes with its record,
// whichever comes first.
type Retention struct {
	Logs       time.Duration
	Executions time.Duration
	Events     time.Duration
}

// DefaultRetention is how long each is kept when the server sets none.
var DefaultRetention = Retention{
	Logs:       7 * 24 * time.Hour,
	Executions: 30 * 24 * time.Hour,
	Events:     7 * 24 * time.Hour,
}

// Collected counts what one collection deleted: the output of Logs
// executions, the records of Dispatches dispatches and of their Executions
// executions, with any output those still had, and Events events.
type Collected struct {
	Logs       int
	Dispatches int
	Executions int
	Events     int
}
