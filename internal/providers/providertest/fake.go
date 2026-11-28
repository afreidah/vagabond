// -------------------------------------------------------------------------------
// Fake Platform API
//
// Author: Alex Freidah
//
// A cloud platform's HTTP API on a test server: routes answered in turn by
// canned handlers, anything unrouted answered 404, and a record of every
// request, its body decoded as a form or a JSON object when it is one.
// -------------------------------------------------------------------------------

package providertest

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

// -------------------------------------------------------------------------
// FAKE
// -------------------------------------------------------------------------

// Request is one request the fake saw. Raw is the body as sent; Form and Body
// are it decoded, when it is a form or a JSON object.
type Request struct {
	Method string
	Path   string
	Query  url.Values
	Header http.Header
	Raw    []byte
	Form   url.Values
	Body   map[string]any
}

// Fake serves routes keyed "METHOD /path", a trailing star matching every
// path under it. Each route answers with its handlers in turn, the last
// repeating. No handler runs under the lock, so one may hold its response
// open while others are answered.
type Fake struct {
	*httptest.Server

	t        *testing.T
	mu       sync.Mutex
	routes   map[string][]http.HandlerFunc
	requests []Request
}

// New starts a fake with no routes, stopped when the test ends, so every
// request is answered 404 until one is set.
func New(t *testing.T) *Fake {
	t.Helper()

	f := &Fake{t: t, routes: map[string][]http.HandlerFunc{}}
	f.Server = httptest.NewServer(f)
	t.Cleanup(f.Close)

	return f
}

// On sets the handlers one route answers with in turn, the last repeating,
// replacing any it had.
func (f *Fake) On(route string, handlers ...http.HandlerFunc) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.routes[route] = handlers
}

// Respond sets the JSON bodies one route answers 200 with in turn, the last
// repeating, for a route that only ever succeeds.
func (f *Fake) Respond(route string, bodies ...any) {
	handlers := make([]http.HandlerFunc, len(bodies))
	for i, body := range bodies {
		handlers[i] = Reply(http.StatusOK, body)
	}

	f.On(route, handlers...)
}

// Reply answers with body as JSON and status, the way every platform here
// answers a call.
func Reply(status int, body any) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}
}

// Request returns the nth request the fake saw, failing the test when fewer
// were made.
func (f *Fake) Request(n int) Request {
	f.t.Helper()

	f.mu.Lock()
	defer f.mu.Unlock()

	if n >= len(f.requests) {
		f.t.Fatalf("wanted request %d, only %d were made", n, len(f.requests))
	}

	return f.requests[n]
}

// Requests returns the requests that fell under route, in order, matched the
// way a route matches them, so "*" is every request.
func (f *Fake) Requests(route string) []Request {
	f.mu.Lock()
	defer f.mu.Unlock()

	var out []Request

	for _, r := range f.requests {
		if matches(route, r.Method+" "+r.Path) {
			out = append(out, r)
		}
	}

	return out
}

// -------------------------------------------------------------------------
// ROUTING
// -------------------------------------------------------------------------

// ServeHTTP records the request and answers with its route's next handler,
// the body left readable and a form parsed for the handler.
func (f *Fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(raw))

	got := Request{Method: r.Method, Path: r.URL.Path, Query: r.URL.Query(), Header: r.Header.Clone(), Raw: raw}

	// A form is parsed onto the request, where a handler reads it too
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		_ = r.ParseForm()
		got.Form = r.PostForm
	} else {
		_ = json.Unmarshal(raw, &got.Body)
	}

	key := r.Method + " " + r.URL.Path

	// Recorded before the handler runs, so a response held open is already seen
	f.mu.Lock()
	f.requests = append(f.requests, got)
	handler := f.next(key)
	f.mu.Unlock()

	if handler == nil {
		Reply(http.StatusNotFound, map[string]any{"message": "no route for " + key})(w, r)

		return
	}

	handler(w, r)
}

// next takes the handler for key from its own route, else a starred one it
// falls under, keeping a route's last handler for every later request. The
// caller holds the lock.
func (f *Fake) next(key string) http.HandlerFunc {
	route := key

	// A starred route is looked for only when none is set for key itself
	if _, ok := f.routes[key]; !ok {
		for candidate := range f.routes {
			if matches(candidate, key) {
				route = candidate

				break
			}
		}
	}

	handlers := f.routes[route]
	if len(handlers) == 0 {
		return nil
	}

	if len(handlers) > 1 {
		f.routes[route] = handlers[1:]
	}

	return handlers[0]
}

// matches reports whether a request keyed "METHOD /path" falls under route:
// equal to it, or under it when route ends in a star.
func matches(route, key string) bool {
	if prefix, ok := strings.CutSuffix(route, "*"); ok {
		return strings.HasPrefix(key, prefix)
	}

	return route == key
}
