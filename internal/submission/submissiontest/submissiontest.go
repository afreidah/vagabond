// -------------------------------------------------------------------------------
// Test Job Plugin
//
// Author: Alex Freidah
//
// A job plugin served over real gRPC on a loopback port, answering as its
// fields say and keeping what it was sent, so the server's calls are tested
// against the protocol rather than a stubbed client.
// -------------------------------------------------------------------------------

package submissiontest

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"

	jobpluginv1 "github.com/afreidah/vagabond/jobplugin/v1"
)

// Plugin is a job plugin that describes Hooks and Operations, answers its
// mutate hook with Patch and its validate hook with Violations, and both with
// Warnings. Each hook call waits Delay, then fails with Err when it is set.
// Set the fields before Serve.
type Plugin struct {
	jobpluginv1.UnimplementedJobPluginServer

	Hooks      []jobpluginv1.Hook
	Operations []jobpluginv1.Operation
	Patch      string
	Violations []*jobpluginv1.Violation
	Warnings   []string
	Delay      time.Duration
	Err        error

	mu        sync.Mutex
	describes int
	requests  map[jobpluginv1.Hook][]*jobpluginv1.HookRequest
}

// Serve serves p on a free loopback port with opts until the test ends or
// stop is called, and returns its address.
func Serve(t testing.TB, p *Plugin, opts ...grpc.ServerOption) (addr string, stop func()) {
	t.Helper()

	return ServeAt(t, "127.0.0.1:0", p, opts...)
}

// ServeAt serves p on addr with opts until the test ends or stop is called,
// and returns the address it listens on: a plugin restarted where another
// was.
func ServeAt(t testing.TB, addr string, p *Plugin, opts ...grpc.ServerOption) (string, func()) {
	t.Helper()

	var lc net.ListenConfig

	listener, err := lc.Listen(t.Context(), "tcp", addr)
	if err != nil {
		t.Fatalf("listening for the plugin on %s: %v", addr, err)
	}

	srv := grpc.NewServer(opts...)
	jobpluginv1.RegisterJobPluginServer(srv, p)

	go func() { _ = srv.Serve(listener) }()

	t.Cleanup(srv.Stop)

	return listener.Addr().String(), srv.Stop
}

// -------------------------------------------------------------------------
// HOOKS
// -------------------------------------------------------------------------

// Describe answers with the plugin's hooks and operations, and counts the
// call.
func (p *Plugin) Describe(context.Context, *jobpluginv1.DescribeRequest) (*jobpluginv1.DescribeResponse, error) {
	p.mu.Lock()
	p.describes++
	p.mu.Unlock()

	return &jobpluginv1.DescribeResponse{Name: "test", Version: "1", Hooks: p.Hooks, Operations: p.Operations}, nil
}

// Mutate answers with Patch and Warnings, once the call is kept.
func (p *Plugin) Mutate(ctx context.Context, req *jobpluginv1.HookRequest) (*jobpluginv1.MutateResponse, error) {
	if err := p.took(ctx, jobpluginv1.Hook_HOOK_MUTATE, req); err != nil {
		return nil, err
	}

	return &jobpluginv1.MutateResponse{Patch: []byte(p.Patch), Warnings: p.Warnings}, nil
}

// Validate answers with Violations and Warnings, once the call is kept.
func (p *Plugin) Validate(ctx context.Context, req *jobpluginv1.HookRequest) (*jobpluginv1.ValidateResponse, error) {
	if err := p.took(ctx, jobpluginv1.Hook_HOOK_VALIDATE, req); err != nil {
		return nil, err
	}

	return &jobpluginv1.ValidateResponse{Violations: p.Violations, Warnings: p.Warnings}, nil
}

// took keeps req as a call to hook, waits out Delay or the call's end, and
// returns Err.
func (p *Plugin) took(ctx context.Context, hook jobpluginv1.Hook, req *jobpluginv1.HookRequest) error {
	p.mu.Lock()

	if p.requests == nil {
		p.requests = make(map[jobpluginv1.Hook][]*jobpluginv1.HookRequest)
	}

	p.requests[hook] = append(p.requests[hook], req)
	p.mu.Unlock()

	select {
	case <-time.After(p.Delay):
	case <-ctx.Done():
	}

	return p.Err
}

// -------------------------------------------------------------------------
// QUERIES
// -------------------------------------------------------------------------

// Requests is what each call to hook was sent, in order.
func (p *Plugin) Requests(hook jobpluginv1.Hook) []*jobpluginv1.HookRequest {
	p.mu.Lock()
	defer p.mu.Unlock()

	return append([]*jobpluginv1.HookRequest(nil), p.requests[hook]...)
}

// Describes is how many times the plugin was asked to describe itself.
func (p *Plugin) Describes() int {
	p.mu.Lock()
	defer p.mu.Unlock()

	return p.describes
}
