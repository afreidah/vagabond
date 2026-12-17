// -------------------------------------------------------------------------------
// Events
//
// Author: Alex Freidah
//
// The event a store writes beside each change, built here from the record the
// change writes so both stores word it the same, and the filter and page a
// stream reads them through. An event names what changed and the state it
// reached; a reader wanting the rest reads the record by its key.
// -------------------------------------------------------------------------------

package events

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/afreidah/vagabond/internal/deployment"
	"github.com/afreidah/vagabond/internal/execution"
)

// -------------------------------------------------------------------------
// TYPES
// -------------------------------------------------------------------------

// Topic is the kind of thing an event is about.
type Topic string

// The topics, one per kind of record that changes.
const (
	TopicJob        Topic = "job"
	TopicDispatch   Topic = "dispatch"
	TopicExecution  Topic = "execution"
	TopicDeployment Topic = "deployment"
)

// topics is every topic, in the order a refusal lists them.
var topics = []Topic{TopicJob, TopicDispatch, TopicExecution, TopicDeployment}

// The states a job and a deployment reach that no record of theirs holds.
const (
	Registered = "registered"
	Stopped    = "stopped"
	Purged     = "purged"
	Removed    = "removed"
)

// Event is one change. Key is the dispatch, execution or deployment ID, or a
// job's name. Provider is where an execution ran or a deployment is, empty
// for a job or a dispatch. Detail is why a run or a deployment failed, empty
// otherwise. Index and Time are set by the store as it writes the event.
type Event struct {
	Index      int64
	Time       time.Time
	Topic      Topic
	Namespace  string
	Job        string
	JobVersion int64
	Key        string
	Provider   string
	State      string
	Detail     string
}

// Filter picks the events after After in Namespace, of Topics when any are
// named and of Job when it is set, at most Limit of them when Limit is set.
type Filter struct {
	Namespace string
	Topics    []Topic
	Job       string
	After     int64
	Limit     int
}

// Page is what one read found: the events its filter picked, oldest first,
// Head, the newest index written when the read was made, and First, the
// oldest index still kept, or Head+1 when none is.
type Page struct {
	Events []Event
	Head   int64
	First  int64
}

// -------------------------------------------------------------------------
// READING
// -------------------------------------------------------------------------

// Topics returns every topic, in the order a refusal lists them, as a copy.
func Topics() []Topic {
	return slices.Clone(topics)
}

// ParseTopic reads a topic by name, refusing anything else with the names
// that are topics.
func ParseTopic(in string) (Topic, error) {
	if t := Topic(in); slices.Contains(topics, t) {
		return t, nil
	}

	names := make([]string, 0, len(topics))
	for _, t := range topics {
		names = append(names, string(t))
	}

	return "", fmt.Errorf("unknown topic %q: valid topics are %s", in, strings.Join(names, ", "))
}

// Matches reports whether f picks e, leaving After and Limit to the read.
func (f *Filter) Matches(e *Event) bool {
	return e.Namespace == f.Namespace && (f.Job == "" || e.Job == f.Job) &&
		(len(f.Topics) == 0 || slices.Contains(f.Topics, e.Topic))
}

// Missed reports whether a reader resuming after index would miss events:
// those after it were collected, or index is past the head because the
// events were numbered from 1 again, as a memory store's are after a restart.
func (p *Page) Missed(index int64) bool {
	return index < p.First-1 || index > p.Head
}

// Next is the index the read after this one starts after: the last event's
// when f's limit cut the page short, and otherwise the head, which skips the
// events f did not pick.
func (p *Page) Next(f *Filter) int64 {
	if f.Limit > 0 && len(p.Events) >= f.Limit {
		return p.Events[len(p.Events)-1].Index
	}

	return p.Head
}

// -------------------------------------------------------------------------
// BUILDING
// -------------------------------------------------------------------------

// OfJob is the event of job name in namespace reaching state at version.
func OfJob(namespace, name string, version int64, state string) Event {
	return Event{Topic: TopicJob, Namespace: namespace, Job: name, JobVersion: version, Key: name, State: state}
}

// OfDispatch is the event of d reaching the state it holds, with its error
// as the detail.
func OfDispatch(d *execution.Dispatch) Event {
	return Event{
		Topic: TopicDispatch, Namespace: d.Namespace, Job: d.Job, JobVersion: d.JobVersion,
		Key: d.ID.String(), State: string(d.State), Detail: d.Error,
	}
}

// OfExecution is the event of r reaching the state it holds. Its detail is
// the platform's reason for ending it, else the class of the failure that
// ended it without an answer.
func OfExecution(r *execution.Record) Event {
	var reason string
	if r.Result != nil {
		reason = r.Result.Reason
	}

	return Event{
		Topic: TopicExecution, Namespace: r.Namespace, Job: r.Job, JobVersion: r.JobVersion,
		Key: r.ID.String(), Provider: r.Provider, State: string(r.State), Detail: cmp.Or(reason, r.Failure),
	}
}

// OfDeployment is the event of r reaching state, with detail saying why when
// it failed.
func OfDeployment(r *deployment.Record, state, detail string) Event {
	return Event{
		Topic: TopicDeployment, Namespace: r.Namespace, Job: r.Job, JobVersion: r.Version,
		Key: r.ID.String(), Provider: r.Provider, State: state, Detail: detail,
	}
}
