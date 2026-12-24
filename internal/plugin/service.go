// -------------------------------------------------------------------------------
// Service - the plugin boundary for providers that host a service
//
// Author: Alex Freidah
//
// A service is one image deployed as a scale-to-zero endpoint, which the proxy
// sends requests to. Everything a platform does differently stays behind this
// contract: how it deploys, how a request reaches the deployment, and how it
// bills. The proxy, the ledger and the scheduler see only what it returns.
// -------------------------------------------------------------------------------

package plugin

import (
	"context"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/afreidah/vagabond/internal/deployment"
	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/quota"
)

// -------------------------------------------------------------------------
// INTERFACE
// -------------------------------------------------------------------------

// Service is implemented by providers that can host a service job's task.
// Each call is given the service job: its one task, with the routing that
// places a pool's instances.
//
// Deploy can be repeated with the same id, which is the deployment's identity
// on the platform. Deployment reports how it stands, deploying, ready or
// failed, and deployment.ErrNotFound once the platform no longer holds it.
// Undeploy removes it, and one already gone is no error. Transport carries a
// request to the deployment and its response back; it is built from what
// Deploy returned, so any server can build it, and it must not call the
// platform until a request arrives. A transport that starts instances runs
// each on the task render returns for it.
type Service interface {
	Deploy(ctx context.Context, id execution.ID, service *job.Job) (Deployment, error)
	Deployment(ctx context.Context, id execution.ID) (Deployment, error)
	Undeploy(ctx context.Context, id execution.ID) error
	Transport(d Deployment, service *job.Job, render Render) http.RoundTripper
}

// Render is the copy of a service's task that the instance starting as id
// runs: its templates rendered, reading Vault as an identity signed for that
// instance. Its errors never quote a rendered value.
type Render func(ctx context.Context, id execution.ID, task *job.Task) (*job.Task, error)

// BodyDone wraps a response's body so done runs once when it is closed, which
// a transport holds a place for the length of a response with. An upgraded
// connection's body stays writable.
func BodyDone(body io.ReadCloser, done func()) io.ReadCloser {
	wrapped := &doneBody{ReadCloser: body, done: done}
	if conn, ok := body.(io.ReadWriteCloser); ok {
		return &doneConn{doneBody: wrapped, w: conn}
	}

	return wrapped
}

// doneBody is a body that runs done once when closed.
type doneBody struct {
	io.ReadCloser
	once sync.Once
	done func()
}

// Close closes the body and runs done, once.
func (b *doneBody) Close() error {
	b.once.Do(b.done)

	return b.ReadCloser.Close()
}

// doneConn is an upgraded connection's body that runs done once when closed,
// still writable.
type doneConn struct {
	*doneBody
	w io.Writer
}

// Write writes to the connection.
func (c *doneConn) Write(p []byte) (int, error) {
	return c.w.Write(p)
}

// -------------------------------------------------------------------------
// DEPLOYMENTS
// -------------------------------------------------------------------------

// Deployment is a service as its platform holds it. Endpoint is where the
// platform serves it, which its Transport reaches; empty where the provider
// reaches its instances some other way. Detail says why one failed.
type Deployment struct {
	ID       execution.ID
	State    deployment.State
	Endpoint string
	Detail   string
}

// -------------------------------------------------------------------------
// BILLING
// -------------------------------------------------------------------------

// Billing is how a platform bills a service's instance time, as data the
// proxy's estimate reads, so no platform needs metering code of its own.
//
// Linger is how long an instance stays billed after its last request: zero
// where the platform bills only while a request is in flight. Minimum is the
// least billed for each instance started. Increment is what billed time is
// rounded up to.
type Billing struct {
	Linger    time.Duration
	Minimum   time.Duration
	Increment time.Duration
}

// BlockTime is the instance time one block reserves for each instance.
const BlockTime = time.Minute

// ServiceBlock is one block of a service task's usage: a minute of every
// instance it may run and a full load of requests. The proxy reserves it
// before a provider takes requests, and admission and ranking charge it, so a
// provider is ranked by the room left for one more.
func ServiceBlock(task *job.Task) quota.Usage {
	size, svc := Declared(task), task.Service
	instances := svc.InstanceLimit()

	return quota.Usage{
		CPU: size.CPU, Memory: size.Memory, Duration: BlockTime * time.Duration(instances),
		Requests: int64(svc.PerInstance() * instances), Service: true,
	}
}
