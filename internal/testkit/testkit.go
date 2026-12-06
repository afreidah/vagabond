// -------------------------------------------------------------------------------
// Test Kit
//
// Author: Alex Freidah
//
// Helpers the tests of every package share: waiting for a condition that comes
// to hold, minting an execution ID, a buffer a test reads while something else
// still writes it, an HCL body parsed from a snippet, a job file on disk, and
// a loopback port.
// -------------------------------------------------------------------------------

package testkit

import (
	"bytes"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"

	"github.com/afreidah/vagabond/internal/execution"
)

// poll is how often Eventually checks its condition.
const poll = 20 * time.Millisecond

// Eventually checks cond every poll until it holds, failing the test with what
// it waited for once timeout has passed.
func Eventually(t testing.TB, timeout time.Duration, what string, cond func() bool) {
	t.Helper()

	// Checked once more past the deadline, so a slow last check still counts.
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for %s", timeout, what)
		}

		time.Sleep(poll)
	}
}

// NewID mints an execution ID, failing the test if it cannot.
func NewID(t testing.TB) execution.ID {
	t.Helper()

	id, err := execution.NewID()
	if err != nil {
		t.Fatalf("execution.NewID() = %v", err)
	}

	return id
}

// Body parses src into a real hcl.Body, one that keeps its source ranges, so
// a test sees what a decoder reports against a file. A syntax error fails it.
func Body(t testing.TB, src string) hcl.Body {
	t.Helper()

	f, diags := hclsyntax.ParseConfig([]byte(src), "test.hcl", hcl.InitialPos)
	if diags.HasErrors() {
		t.Fatalf("parsing: %s", diags.Error())
	}

	return f.Body
}

// JobFile writes src as test.vagabond.hcl in a directory of the test's own
// and returns its path, for a command that reads a job file.
func JobFile(t testing.TB, src string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "test.vagabond.hcl")
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatalf("writing the job file: %v", err)
	}

	return path
}

// Loopback opens a listener on a free loopback port and closes it when the
// test ends. Failing to open one fails the test.
func Loopback(t testing.TB) net.Listener {
	t.Helper()

	var lc net.ListenConfig

	l, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	t.Cleanup(func() { _ = l.Close() })

	return l
}

// FreeAddress is a loopback address nothing listens on, for a server to take
// or a client to find unanswered.
func FreeAddress(t testing.TB) string {
	t.Helper()

	l := Loopback(t)
	addr := l.Addr().String()
	_ = l.Close()

	return addr
}

// Buffer is a buffer that goroutines write while a test reads it, which a
// bytes.Buffer cannot take: a command's streams, or a logger's output.
type Buffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

// Write appends p under the lock.
func (b *Buffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.Write(p)
}

// String returns everything written so far.
func (b *Buffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.String()
}
