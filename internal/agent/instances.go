// -------------------------------------------------------------------------------
// Service Instances
//
// Author: Alex Freidah
//
// The workloads the agent started as instances of a service: the deployment
// each serves, the port it listens on, and how busy it is. Requests reach an
// instance through tunnels the server opens on the session; the agent connects
// each to the instance's address and counts it open until it closes. An
// instance no tunnel has used for its idle time is stopped. The record lives
// only in the agent: after a restart, the instances it held report no
// deployment, and the server releases them.
// -------------------------------------------------------------------------------

package agent

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/afreidah/vagabond/internal/agentrpc"
)

// dialTimeout bounds connecting a tunnel to an instance.
const dialTimeout = 5 * time.Second

// -------------------------------------------------------------------------
// TYPES
// -------------------------------------------------------------------------

// instances are the service instances on the node, by execution ID.
type instances struct {
	exec *executors
	now  func() time.Time

	mu sync.Mutex
	by map[string]*instance
}

// instance is one service instance: what it serves, the tunnels open to it,
// when the last one closed or it started, and whether the agent has stopped
// it for being idle.
type instance struct {
	service *agentrpc.WorkloadService
	open    int
	last    time.Time
	stopped bool
}

// newInstances returns an empty record over the node's executors.
func newInstances(exec *executors) *instances {
	return &instances{exec: exec, now: time.Now, by: make(map[string]*instance)}
}

// -------------------------------------------------------------------------
// RECORD
// -------------------------------------------------------------------------

// add records id as an instance serving service, idle from now. A workload
// that is no instance is not recorded.
func (in *instances) add(id string, service *agentrpc.WorkloadService) {
	if service == nil {
		return
	}

	in.mu.Lock()
	defer in.mu.Unlock()

	if _, ok := in.by[id]; !ok {
		in.by[id] = &instance{service: service, last: in.now()}
	}
}

// remove forgets id, once it is released.
func (in *instances) remove(id string) {
	in.mu.Lock()
	defer in.mu.Unlock()

	delete(in.by, id)
}

// mark sets the deployment on each held workload that is an instance.
func (in *instances) mark(held []*agentrpc.Held) {
	in.mu.Lock()
	defer in.mu.Unlock()

	for _, h := range held {
		if inst, ok := in.by[h.GetExecutionId()]; ok {
			h.DeploymentId = inst.service.GetDeploymentId()
		}
	}
}

// idle returns the instances no tunnel has used for their idle time, and not
// yet stopped, marking them stopped.
func (in *instances) idle() []string {
	in.mu.Lock()
	defer in.mu.Unlock()

	var out []string

	for id, inst := range in.by {
		if !inst.stopped && inst.open == 0 && in.now().Sub(inst.last) >= inst.service.GetIdle().AsDuration() {
			inst.stopped = true
			out = append(out, id)
		}
	}

	return out
}

// retry clears id's stopped mark after a stop that failed, so the next idle
// check returns it again.
func (in *instances) retry(id string) {
	in.mu.Lock()
	defer in.mu.Unlock()

	if inst, ok := in.by[id]; ok {
		inst.stopped = false
	}
}

// -------------------------------------------------------------------------
// TUNNELS
// -------------------------------------------------------------------------

// connect is the session's tunnel handler: it dials the instance named at its
// address and port, and counts the tunnel open until the connection closes.
func (in *instances) connect(ctx context.Context, id string) (net.Conn, error) {
	in.mu.Lock()
	inst, ok := in.by[id]
	in.mu.Unlock()

	if !ok {
		return nil, fmt.Errorf("no instance %s on this node", id)
	}

	var address string

	err := in.exec.holding(func(exec Executor) (err error) {
		address, err = exec.Address(ctx, id)

		return err
	})
	if err != nil {
		return nil, err
	}

	dialer := net.Dialer{Timeout: dialTimeout}

	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(address, strconv.Itoa(int(inst.service.GetPort()))))
	if err != nil {
		return nil, err
	}

	in.mu.Lock()
	inst.open++
	in.mu.Unlock()

	return &tracked{Conn: conn, done: func() { in.closed(inst) }}, nil
}

// closed counts one of inst's tunnels closed, the last one starting its idle
// time.
func (in *instances) closed(inst *instance) {
	in.mu.Lock()
	defer in.mu.Unlock()

	inst.open--
	inst.last = in.now()
}

// tracked is a connection to an instance that reports its closing once.
type tracked struct {
	net.Conn
	once sync.Once
	done func()
}

// Close closes the connection and reports it closed.
func (t *tracked) Close() error {
	t.once.Do(t.done)

	return t.Conn.Close()
}
