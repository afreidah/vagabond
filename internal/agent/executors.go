// -------------------------------------------------------------------------------
// Executors
//
// Author: Alex Freidah
//
// The node's executors behind one: a workload goes to the executor it names,
// and a call about an execution to whichever executor holds it, asked in turn,
// so nothing has to remember where each execution went. Each report checks
// that every executor still answers, and one that does not is reported
// unavailable, with what it held when last read, until it answers again.
// -------------------------------------------------------------------------------

package agent

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/afreidah/vagabond/internal/agent/executor"
	"github.com/afreidah/vagabond/internal/agentrpc"
	"github.com/afreidah/vagabond/internal/execution"
)

// errNoExecutor reports a workload naming an executor the node does not run.
var errNoExecutor = errors.New("the node has no such executor")

// checkTimeout is how long an executor has to answer when it is checked or
// asked what it holds, so one that hangs does not hold up the node's reports.
const checkTimeout = 5 * time.Second

// Executor runs one kind of workload on the node: containers on containerd, or
// microVMs through vagabond-firecracker. Address is where a workload listens
// on the node, which a service's instance is reached at. Anything it does not
// hold is executor.ErrUnknown.
type Executor interface {
	Info(ctx context.Context) (*agentrpc.NodeExecutor, error)
	Submit(ctx context.Context, id string, w *agentrpc.Workload) error
	Status(ctx context.Context, id string) (*agentrpc.ExecutionStatus, error)
	Result(ctx context.Context, id string) (*agentrpc.ExecutionResult, error)
	Cancel(ctx context.Context, id string) error
	Release(ctx context.Context, id string) error
	Logs(ctx context.Context, id string, offset int64, w execution.LogWriter) error
	Held(ctx context.Context) ([]*agentrpc.Held, error)
	Address(ctx context.Context, id string) (string, error)
}

// nodeExecutor is one of the node's executors: what it registers as, what it
// held when last read, and why it failed its last check, empty when it
// passed. held and reason are guarded by the executors' lock.
type nodeExecutor struct {
	Executor

	info   *agentrpc.NodeExecutor
	held   []*agentrpc.Held
	reason string
}

// executors are the node's executors in the order given.
type executors struct {
	mu  sync.Mutex
	all []*nodeExecutor
}

// newExecutors asks each executor what it is, refusing one that does not
// answer or takes a name another already has.
func newExecutors(ctx context.Context, execs ...Executor) (*executors, error) {
	out := &executors{}

	// Each is asked once, at startup, and registered as it answers.
	for _, exec := range execs {
		info, err := exec.Info(ctx)
		if err != nil {
			return nil, err
		}

		// A workload names its executor, so two by one name could not be told apart.
		if _, err := out.named(info.GetName()); err == nil {
			return nil, fmt.Errorf("two executors are named %q", info.GetName())
		}

		out.all = append(out.all, &nodeExecutor{Executor: exec, info: info})
	}

	return out, nil
}

// named is the executor called name, or errNoExecutor when the node runs none
// by that name.
func (e *executors) named(name string) (*nodeExecutor, error) {
	for _, n := range e.all {
		if n.info.GetName() == name {
			return n, nil
		}
	}

	return nil, fmt.Errorf("%w: %q", errNoExecutor, name)
}

// holding makes call on each executor in turn until one holds the execution,
// and returns its answer: executor.ErrUnknown only when none of them does.
func (e *executors) holding(call func(Executor) error) error {
	err := executor.ErrUnknown

	// An execution is on one executor at most; any other answers it unknown.
	for _, n := range e.all {
		if err = call(n); !errors.Is(err, executor.ErrUnknown) {
			return err
		}
	}

	return err
}

// Release deletes an execution from every executor, each taking one it does
// not hold as released already, and one failing not stopping the others.
func (e *executors) Release(ctx context.Context, id string) error {
	errs := make([]error, 0, len(e.all))
	for _, n := range e.all {
		errs = append(errs, n.Release(ctx, id))
	}

	return errors.Join(errs...)
}

// Held is every workload the node's executors hold, in the order the executors
// were given. One that cannot say gives what it held when last read, so the
// room on the others is still known; the next report marks it unavailable.
func (e *executors) Held(ctx context.Context) []*agentrpc.Held {
	var held []*agentrpc.Held

	for _, n := range e.all {
		h, _ := e.read(ctx, n)
		held = append(held, h...)
	}

	return held
}

// -------------------------------------------------------------------------
// CHECKS
// -------------------------------------------------------------------------

// report checks every executor and returns them as the node registers them,
// those whose check came out differently from the last one, and every
// workload they hold. An executor that fails is unavailable, the error its
// reason, and gives what it held when last read, until a check it passes.
func (e *executors) report(ctx context.Context) (execs, changed []*agentrpc.NodeExecutor, held []*agentrpc.Held) {
	for _, n := range e.all {
		h, err := e.check(ctx, n)
		held = append(held, h...)

		reason := ""
		if err != nil {
			reason = err.Error()
		}

		// A copy, since info is read unlocked by every submission.
		reg := proto.CloneOf(n.info)
		reg.Unavailable = reason
		execs = append(execs, reg)

		e.mu.Lock()
		if reason != n.reason {
			changed = append(changed, reg)
		}

		n.reason = reason
		e.mu.Unlock()
	}

	return execs, changed, held
}

// check asks n what it is, which reaches what it runs workloads on, then what
// it holds, within checkTimeout. One that fails either gives what it held when
// last read, with the error.
func (e *executors) check(ctx context.Context, n *nodeExecutor) ([]*agentrpc.Held, error) {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()

	if _, err := n.Info(ctx); err != nil {
		return e.kept(n), err
	}

	return e.read(ctx, n)
}

// read is what n holds, kept for when it next fails to say, or what it held
// when last read if it does not answer within checkTimeout, with the error.
func (e *executors) read(ctx context.Context, n *nodeExecutor) ([]*agentrpc.Held, error) {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()

	held, err := n.Held(ctx)
	if err != nil {
		return e.kept(n), err
	}

	e.mu.Lock()
	n.held = held
	e.mu.Unlock()

	return held, nil
}

// kept is what n held when last read, nil before it ever answered.
func (e *executors) kept(n *nodeExecutor) []*agentrpc.Held {
	e.mu.Lock()
	defer e.mu.Unlock()

	return n.held
}

// unavailable is why each executor failed its last check, by name, empty when
// every one passed.
func (e *executors) unavailable() map[string]string {
	e.mu.Lock()
	defer e.mu.Unlock()

	out := map[string]string{}

	for _, n := range e.all {
		if n.reason != "" {
			out[n.info.GetName()] = n.reason
		}
	}

	return out
}
