// -------------------------------------------------------------------------------
// Failure Taxonomy Tests
//
// Author: Alex Freidah
//
// The reroute decision is the reason this taxonomy exists, so it is asserted
// on each class as well as on classified errors. The HTTP mapping gets
// status-by-status coverage because every plugin shares it, and so does the
// classification of a failed rest call.
// -------------------------------------------------------------------------------

package plugin

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/afreidah/vagabond/internal/rest"
	"github.com/afreidah/vagabond/internal/testkit"
)

// errUnderlying stands in for whatever a provider SDK returned.
var errUnderlying = errors.New("connection reset")

// -------------------------------------------------------------------------
// CLASSES
// -------------------------------------------------------------------------

// Only infrastructure may be rerouted; an internal failure reproduces wherever
// it is sent.
func TestClass_Reroutable(t *testing.T) {
	if !ClassInfrastructure.Reroutable() {
		t.Error("infrastructure failures are not reroutable")
	}

	if ClassInternal.Reroutable() {
		t.Error("internal failures are reroutable")
	}
}

// -------------------------------------------------------------------------
// ERROR BEHAVIOUR
// -------------------------------------------------------------------------

// A caller that only needs to know a provider operation failed should not have
// to know this type exists.
func TestError_IsProvider(t *testing.T) {
	err := Infrastructure(errUnderlying)

	if !errors.Is(err, ErrProvider) {
		t.Error("errors.Is(err, ErrProvider) = false")
	}
}

// Unwrapping must reach whatever the provider SDK returned, or a caller cannot
// inspect the real cause.
func TestError_UnwrapsToCause(t *testing.T) {
	err := Infrastructure(errUnderlying)

	if !errors.Is(err, errUnderlying) {
		t.Error("the underlying cause is not reachable through errors.Is")
	}
}

// errors.AsType recovers the *Error and its class from a plain error value.
func TestError_AsRecoversClassification(t *testing.T) {
	var err error = Internal(errUnderlying)

	provider, ok := errors.AsType[*Error](err)
	if !ok {
		t.Fatalf("errors.AsType did not yield *Error, got %T", err)
	}

	if provider.Class != ClassInternal {
		t.Errorf("Class = %q, want %q", provider.Class, ClassInternal)
	}
}

// The message names the class and then the cause, or the class alone when
// there is no cause.
func TestError_Message(t *testing.T) {
	if got, want := Infrastructure(errUnderlying).Error(), "infrastructure failure: connection reset"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}

	if got, want := Internal(nil).Error(), "internal failure"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
}

// -------------------------------------------------------------------------
// CONSTRUCTORS
// -------------------------------------------------------------------------

// An internal failure is never rerouted: the same request produces the same
// failure wherever it goes. An error nobody classified is not rerouted either.
func TestInternal_IsNeverReroutable(t *testing.T) {
	if Internal(errUnderlying).Reroutable() || Reroutable(Internal(errUnderlying)) {
		t.Error("an internal failure is marked reroutable")
	}

	if Reroutable(errUnderlying) {
		t.Error("an unclassified error is marked reroutable")
	}
}

// An infrastructure failure is reroutable, also once wrapped.
func TestInfrastructure_IsReroutable(t *testing.T) {
	if !Reroutable(fmt.Errorf("submit: %w", Infrastructure(errUnderlying))) {
		t.Error("an infrastructure failure is not reroutable")
	}
}

// -------------------------------------------------------------------------
// HTTP CLASSIFICATION
// -------------------------------------------------------------------------

// Each status maps to the class ClassifyHTTP documents.
func TestClassifyHTTP(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		wantClass Class
	}{
		{name: "bad request is our fault", status: http.StatusBadRequest, wantClass: ClassInternal},
		{name: "unauthorized is our fault", status: http.StatusUnauthorized, wantClass: ClassInternal},
		{name: "not found is our fault", status: http.StatusNotFound, wantClass: ClassInternal},
		{name: "unprocessable is our fault", status: http.StatusUnprocessableEntity, wantClass: ClassInternal},
		{name: "request timeout is the provider declining", status: http.StatusRequestTimeout, wantClass: ClassInfrastructure},
		{name: "rate limited is the provider declining", status: http.StatusTooManyRequests, wantClass: ClassInfrastructure},
		{name: "internal server error is theirs", status: http.StatusInternalServerError, wantClass: ClassInfrastructure},
		{name: "service unavailable is theirs", status: http.StatusServiceUnavailable, wantClass: ClassInfrastructure},
		{name: "gateway timeout is theirs", status: http.StatusGatewayTimeout, wantClass: ClassInfrastructure},
		{name: "an unrecognized status is not evidence of our bug", status: 0, wantClass: ClassInfrastructure},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := ClassifyHTTP(tt.status, errUnderlying); err.Class != tt.wantClass {
				t.Errorf("Class = %q, want %q", err.Class, tt.wantClass)
			}
		})
	}
}

// A 404 stays internal and is marked, so a plugin can tell a missing resource
// from a failed request. Only a 404 is marked.
func TestClassifyHTTP_NotFoundIsMarked(t *testing.T) {
	if err := ClassifyHTTP(http.StatusNotFound, errUnderlying); !errors.Is(err, ErrNotFound) {
		t.Errorf("ClassifyHTTP(404) = %v, want ErrNotFound", err)
	}

	if err := ClassifyHTTP(http.StatusForbidden, errUnderlying); errors.Is(err, ErrNotFound) {
		t.Errorf("ClassifyHTTP(403) = %v, marked ErrNotFound", err)
	}

	if err := ClassifyHTTP(http.StatusNotFound, errUnderlying); !errors.Is(err, errUnderlying) {
		t.Errorf("ClassifyHTTP(404) = %v, lost the underlying error", err)
	}
}

// A 401 or 403 is a rejected credential, marked so dispatch can refresh it;
// nothing else is.
func TestClassifyHTTP_UnauthorizedIsMarked(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		if err := ClassifyHTTP(status, errUnderlying); !errors.Is(err, ErrUnauthorized) {
			t.Errorf("ClassifyHTTP(%d) = %v, want ErrUnauthorized", status, err)
		}
	}

	if err := ClassifyHTTP(http.StatusBadRequest, errUnderlying); errors.Is(err, ErrUnauthorized) {
		t.Errorf("ClassifyHTTP(400) = %v, marked ErrUnauthorized", err)
	}
}

// A failed rest call is classified by kind: a refusal by the plugin's own
// rule, no answer as infrastructure, a request or answer Vagabond got wrong as
// internal, and an error already classified as it was.
func TestClassifyResponse(t *testing.T) {
	refusal := &rest.Refusal{Method: http.MethodGet, URL: &url.URL{Path: "/run"}, Status: http.StatusConflict}
	refused := func(r *rest.Refusal) error { return Internal(fmt.Errorf("refused with %d", r.Status)) }
	unauthorized := Internal(ErrUnauthorized)

	tests := []struct {
		name  string
		err   error
		class Class
	}{
		{"refusal", fmt.Errorf("call: %w", refusal), ClassInternal},
		{"no answer", fmt.Errorf("call: %w", unreachable(t)), ClassInfrastructure},
		{"undecodable answer", errors.New("decoding the answer: unexpected end"), ClassInternal},
		{"already classified", fmt.Errorf("call: %w", unauthorized), ClassInternal},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := errors.AsType[*Error](ClassifyResponse(tt.err, refused))
			if !ok || got.Class != tt.class {
				t.Errorf("ClassifyResponse(%v) = %v, want class %s", tt.err, got, tt.class)
			}
		})
	}

	if err := ClassifyResponse(fmt.Errorf("call: %w", refusal), refused); !strings.Contains(err.Error(), "refused with 409") {
		t.Errorf("a refusal was classified as %v, not by the plugin's rule", err)
	}

	if err := ClassifyResponse(unauthorized, refused); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("ClassifyResponse() = %v, want the classified error as it was", err)
	}

	if err := ClassifyResponse(nil, refused); err != nil {
		t.Errorf("ClassifyResponse(nil) = %v", err)
	}
}

// unreachable is the error a rest call returns when nothing answers.
func unreachable(t *testing.T) error {
	t.Helper()

	addr := testkit.FreeAddress(t)

	err := rest.Call(t.Context(), http.DefaultClient, &rest.Request{Method: http.MethodGet, URL: "http://" + addr}, nil)
	if !errors.Is(err, rest.ErrUnreachable) {
		t.Fatalf("a call to a closed port = %v, want ErrUnreachable", err)
	}

	return err
}

// The message carries the status and the cause stays reachable.
func TestClassifyHTTP_PreservesStatusAndCause(t *testing.T) {
	err := ClassifyHTTP(http.StatusServiceUnavailable, errUnderlying)

	if !strings.Contains(err.Error(), "503") {
		t.Errorf("message %q does not carry the status", err)
	}

	if !errors.Is(err, errUnderlying) {
		t.Error("the underlying cause was lost")
	}
}

// A resource the platform says is gone is no error; any other failure, and
// success, come back unchanged.
func TestIgnoreNotFound(t *testing.T) {
	gone := ClassifyHTTP(http.StatusNotFound, errors.New("no such job"))
	refused := ClassifyHTTP(http.StatusForbidden, errors.New("denied"))

	if err := IgnoreNotFound(gone); err != nil {
		t.Errorf("IgnoreNotFound(404) = %v, want nil", err)
	}

	if err := IgnoreNotFound(refused); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("IgnoreNotFound(403) = %v, want it unchanged", err)
	}

	if err := IgnoreNotFound(nil); err != nil {
		t.Errorf("IgnoreNotFound(nil) = %v, want nil", err)
	}
}
