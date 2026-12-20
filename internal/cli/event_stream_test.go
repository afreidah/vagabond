// -------------------------------------------------------------------------------
// vagabond event stream Tests
//
// Author: Alex Freidah
//
// The stream printed as lines and as JSON until the server stops, against a
// real server; a topic refused before anything is printed; and the line each
// kind of event prints.
// -------------------------------------------------------------------------------

package cli

import (
	"bufio"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/afreidah/vagabond/internal/api"
	"github.com/afreidah/vagabond/internal/testkit"
)

// event stream prints each event on a line of its own, or as a JSON object
// with -json, and exits cleanly once the server stops.
func TestEventStream_PrintsUntilTheServerStops(t *testing.T) {
	srv, _ := devFixture(t, functionConfig)
	address, stop := listen(t, srv, nil)
	s := &testServer{address: "http://" + address}

	s.at([]string{"job", "register"}, testkit.JobFile(t, functionJob))

	type stream struct {
		first  string
		exited chan int
	}

	streams := make(map[string]*stream)

	for _, flag := range []string{"-index=0", "-json"} {
		r, w := io.Pipe()
		st := &stream{exited: make(chan int, 1)}
		streams[flag] = st

		go func() {
			code := Run([]string{"event", "stream", "-address", s.address, "-index", "0", flag},
				strings.NewReader(""), w, io.Discard)
			_ = w.Close()
			st.exited <- code
		}()

		out := bufio.NewReader(r)

		line, err := out.ReadString('\n')
		if err != nil {
			t.Fatalf("event stream %s: %v", flag, err)
		}

		st.first = line

		go func() { _, _ = io.Copy(io.Discard, out) }()
	}

	stop()

	if line := streams["-index=0"].first; !strings.HasPrefix(line, "1  ") || !strings.HasSuffix(line, "  job  hello  hello  registered\n") {
		t.Errorf("event stream = %q, want event 1, hello registered", line)
	}

	var e api.Event
	if err := json.Unmarshal([]byte(streams["-json"].first), &e); err != nil || e.Index != 1 || e.State != "registered" {
		t.Errorf("event stream -json = %q, want event 1 as JSON", streams["-json"].first)
	}

	for flag, st := range streams {
		select {
		case code := <-st.exited:
			if code != ExitSuccess {
				t.Errorf("event stream %s exited %d once the server stopped, want 0", flag, code)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("event stream %s outlived the server", flag)
		}
	}
}

// A topic that is none is refused with the topics that are.
func TestEventStream_UnknownTopic(t *testing.T) {
	s := serve(t, functionConfig)

	if code, _, stderr := s.at([]string{"event", "stream"}, "-topic", "job,node"); code != ExitFailure ||
		!strings.Contains(stderr, `unknown topic "node"`) {
		t.Errorf("event stream -topic job,node: exit %d, want the topic refused\n%s", code, stderr)
	}
}

// An execution's line names its task and where it runs, a deployment's its
// provider, and a run's start its metadata ordered by key, each before any
// detail.
func TestEventLine(t *testing.T) {
	at := time.Date(2026, 12, 19, 18, 21, 38, 0, time.UTC)

	tests := []struct {
		name  string
		event api.Event
		want  string
	}{
		{"job", api.Event{Topic: "job", Job: "lint", Key: "lint", State: "registered"},
			"job  lint  lint  registered"},
		{"run start", api.Event{
			Topic: "dispatch", Job: "lint", Key: "d1", State: "running", Meta: map[string]string{"repo": "vagabond", "ref": "main"},
		}, "dispatch  lint  d1  running  ref=main repo=vagabond"},
		{"run end", api.Event{Topic: "dispatch", Job: "lint", Key: "d1", State: "unanswered", Detail: "no provider"},
			"dispatch  lint  d1  unanswered  no provider"},
		{"on a node", api.Event{
			Topic: "execution", Job: "lint", Key: "e1", Task: "check", Provider: "homelab", Node: "box-1", State: "running",
		}, "execution  lint  e1  check running on homelab/box-1"},
		{"failed", api.Event{
			Topic: "execution", Job: "lint", Key: "e1", Task: "check", Provider: "lambda", State: "failed", Detail: "infrastructure",
		}, "execution  lint  e1  check failed on lambda  infrastructure"},
		{"deployment", api.Event{Topic: "deployment", Job: "web", Key: "p1", Provider: "fly", State: "ready"},
			"deployment  web  p1  ready on fly"},
	}

	for _, tt := range tests {
		tt.event.Index, tt.event.Time = 7, at

		if got, want := eventLine(&tt.event), "7  2026-12-19 18:21:38Z  "+tt.want; got != want {
			t.Errorf("%s: eventLine() = %q, want %q", tt.name, got, want)
		}
	}
}
