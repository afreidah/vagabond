// Package events holds the record of one change to a job, dispatch, execution
// or deployment, as the event stream sends it, and the rules for reading them
// back in order.
//
// A store writes each event in the same transaction as the change it records,
// numbered from one counter that transaction advances. Events are therefore
// numbered in commit order without gaps: a reader that has seen index N has
// seen every event before it, and resuming after N misses nothing still kept.
package events
