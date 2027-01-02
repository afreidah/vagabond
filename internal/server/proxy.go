// -------------------------------------------------------------------------------
// Service Proxy
//
// Author: Alex Freidah
//
// The server's side of the proxy: its listener, its routes refreshed from the
// stores on a timer, and the tokens a token service's callers are checked
// against. Without API tokens configured, no caller holds one, so only public
// services answer.
// -------------------------------------------------------------------------------

package server

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/jobspec"
	"github.com/afreidah/vagabond/internal/proxy"
)

// routesInterval is how often the proxy's routes are built again, which is
// how soon a deployment ready or gone is routed.
const routesInterval = 2 * time.Second

// routesTask is the proxy's refresh as an upkeep task.
var routesTask = upkeepTask{"routes", "refreshing service routes"}

// ServeProxy serves services' requests on listener until ctx is done, naming
// each service under domain. Its routes are built before it serves and every
// routesInterval after; once it has stopped, every block it held is settled.
// A nil tlsConfig serves plain HTTP.
func (s *Server) ServeProxy(ctx context.Context, listener net.Listener, domain string, tlsConfig *tls.Config) error {
	p := proxy.New(&proxy.Config{
		Domain: domain, Tiers: s.tiers, Jobs: s.jobs, Deployments: s.deployments, Spec: s.serviceSpec,
		Render: s.renderer.Render, Providers: s.registry, Ledger: s.ledger, Authorize: s.authorizeService,
	}, s.rootTel)

	s.tick(ctx, routesTask, p.Refresh)

	refreshCtx, stopRefresh := context.WithCancel(ctx)

	var refresh sync.WaitGroup

	refresh.Go(func() { s.every(refreshCtx, routesTask, routesInterval, p.Refresh) })

	err := s.serve(ctx, listener, s.recoverRequests(p), tlsConfig, nil)

	// Blocks are settled only once nothing refreshes or charges them
	stopRefresh()
	refresh.Wait()
	s.tick(context.WithoutCancel(ctx), routesTask, p.Close)

	return err
}

// serviceSpec loads a registered version of a service job.
func (s *Server) serviceSpec(ctx context.Context, namespace, name string, version int64) (*job.Job, error) {
	v, err := s.jobs.Version(ctx, namespace, name, version)
	if err != nil {
		return nil, err
	}

	return loadVersion(v, jobspec.Input{})
}

// authorizeService answers whether secret is a token with read on namespace:
// http.StatusOK, 401 when the server holds no such token, or 403 when the
// token has no read there.
func (s *Server) authorizeService(secret, namespace string) int {
	t := s.match(secret)

	switch {
	case secret == "" || t == nil:
		return http.StatusUnauthorized
	case t.Management || t.Namespaces[namespace] >= Read:
		return http.StatusOK
	default:
		return http.StatusForbidden
	}
}
