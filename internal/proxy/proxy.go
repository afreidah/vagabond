// -------------------------------------------------------------------------------
// Service Proxy
//
// Author: Alex Freidah
//
// Takes each request for a service at one of its hostnames and sends it to a
// provider hosting a ready deployment of it, the best ranked first, charging
// the provider's pools as it goes. A service whose access is token needs a
// token with read on its namespace in X-Vagabond-Token, which the instance
// never sees. A request whose attempt failed before any response is passed to
// the next provider when it has no body to replay; once a response has begun,
// it passes through as it comes.
// -------------------------------------------------------------------------------

package proxy

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/afreidah/vagabond/internal/api"
	"github.com/afreidah/vagabond/internal/deployment"
	"github.com/afreidah/vagabond/internal/execution"
	"github.com/afreidah/vagabond/internal/identity"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/jobs"
	"github.com/afreidah/vagabond/internal/plugin"
	"github.com/afreidah/vagabond/internal/quota"
	"github.com/afreidah/vagabond/internal/scheduler"
	"github.com/afreidah/vagabond/internal/telemetry"
)

// -------------------------------------------------------------------------
// TYPES
// -------------------------------------------------------------------------

// Jobs lists the service jobs registered and not stopped.
type Jobs interface {
	ServiceJobs(ctx context.Context) ([]*jobs.Job, error)
}

// Deployments lists every deployment of a service.
type Deployments interface {
	Deployments(ctx context.Context) ([]*deployment.Record, error)
}

// Providers is the registry as the proxy reads it: what admission reads of
// each provider, and the plugin itself.
type Providers interface {
	Inputs(namespace string, standing func(namespace, provider string) quota.Standing) []scheduler.Input
	Provider(name string) (plugin.Provider, bool)
}

// Config is what a proxy routes by and charges to.
//
// Domain names every service as <job>.<namespace>.<domain>; without one, a
// service answers only at the hostnames it declares. Spec loads a registered
// version of a service. Render renders the task an instance runs for the
// workload c names. Authorize answers whether a token's secret has read on a
// namespace: http.StatusOK, or the status to refuse with.
type Config struct {
	Domain      string
	Tiers       job.TierMode
	Jobs        Jobs
	Deployments Deployments
	Spec        func(ctx context.Context, namespace, name string, version int64) (*job.Job, error)
	Render      func(ctx context.Context, w identity.Workload, task *job.Task) (*job.Task, error)
	Providers   Providers
	Ledger      Ledger
	Authorize   func(secret, namespace string) int
}

// Proxy answers requests for services. hosts is the routes Refresh last built,
// by hostname. specs and targets outlive a refresh, so a version is parsed
// once and a deployment keeps its transport and meter; only Refresh, called
// from one goroutine at a time, touches them.
type Proxy struct {
	cfg *Config
	tel *telemetry.Telemetry

	specs   map[version]*job.Job
	targets map[execution.ID]*target

	mu    sync.RWMutex
	hosts map[string]*service
}

// version names one registered version of a service.
type version struct {
	namespace, name string
	version         int64
}

// service is one service as the proxy routes it: the version registered now,
// which says who may call it, and the providers that can answer for it, the
// best first.
type service struct {
	namespace, name string
	spec            *job.Job
	targets         []*target
}

// target is one ready deployment: the provider hosting it, the proxy sending
// it requests, and the meter charging them.
type target struct {
	provider string
	proxy    *httputil.ReverseProxy
	meter    *meter
}

// failureKey is the context key an attempt's transport failure is reported
// under.
type failureKey struct{}

// -------------------------------------------------------------------------
// CONSTRUCTION
// -------------------------------------------------------------------------

// New builds a proxy routing nothing until its first Refresh, logging and
// counting through tel.
func New(cfg *Config, tel *telemetry.Telemetry) *Proxy {
	return &Proxy{
		cfg: cfg, tel: tel.Named("proxy"),
		specs: make(map[version]*job.Job), targets: make(map[execution.ID]*target),
		hosts: make(map[string]*service),
	}
}

// -------------------------------------------------------------------------
// REQUESTS
// -------------------------------------------------------------------------

// ServeHTTP answers 404 for a host no service answers at, 401 or 403 to a
// caller a token service refuses, and 503 when no provider can take the
// request; otherwise the response is the service's own.
func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	host := hostOf(r)

	p.mu.RLock()
	svc := p.hosts[host]
	p.mu.RUnlock()

	if svc == nil {
		http.Error(w, fmt.Sprintf("No service answers at %s.", host), http.StatusNotFound)
		p.count("", "", "", http.StatusNotFound)

		return
	}

	r, end := p.tel.StartRequest(r)
	rec := &recorder{ResponseWriter: w, status: http.StatusOK}
	provider := p.answer(rec, r, svc)

	end("proxy "+svc.name+"."+svc.namespace, rec.status)
	p.count(svc.namespace, svc.name, provider, rec.status)
	p.tel.Metrics.Proxy.Duration.WithLabelValues(svc.namespace, svc.name).Observe(time.Since(started).Seconds())
}

// answer checks the caller, then sends the request to each provider in turn
// until one answers, and returns the one that did, empty when none did.
func (p *Proxy) answer(w http.ResponseWriter, r *http.Request, svc *service) string {
	if svc.spec.Tasks[0].Service.Caller() == job.AccessToken {
		if status := p.cfg.Authorize(r.Header.Get(api.TokenHeader), svc.namespace); status != http.StatusOK {
			http.Error(w, fmt.Sprintf("Service %s takes requests carrying a token with read on namespace %s "+
				"in %s.", svc.name, svc.namespace, api.TokenHeader), status)

			return ""
		}
	}

	r.Header.Del(api.TokenHeader)

	for _, t := range svc.targets {
		if !t.meter.admit(r.Context()) {
			p.tel.Metrics.Proxy.Attempts.WithLabelValues(t.provider, "refused").Inc()

			continue
		}

		var failure error

		t.proxy.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), failureKey{}, &failure)))

		if failure == nil {
			p.tel.Metrics.Proxy.Attempts.WithLabelValues(t.provider, "answered").Inc()

			return t.provider
		}

		p.tel.Metrics.Proxy.Attempts.WithLabelValues(t.provider, "failed").Inc()
		p.tel.WarnContext(r.Context(), "a provider failed to answer for a service",
			"namespace", svc.namespace, "service", svc.name, "provider", t.provider, "error", failure)

		// A caller gone, or a body already sent, ends the request here
		if r.Context().Err() != nil || r.ContentLength != 0 || len(r.TransferEncoding) > 0 {
			http.Error(w, fmt.Sprintf("Service %s failed to answer.", svc.name), http.StatusBadGateway)

			return ""
		}
	}

	http.Error(w, fmt.Sprintf("No provider can answer for service %s now.", svc.name), http.StatusServiceUnavailable)

	return ""
}

// count counts one request answered.
func (p *Proxy) count(namespace, name, provider string, status int) {
	p.tel.Metrics.Proxy.Requests.WithLabelValues(namespace, name, provider, strconv.Itoa(status)).Inc()
}

// reverseProxy sends a target's requests through transport, charging them to
// m. The instance sees the host the caller asked for, and the X-Forwarded
// headers saying who asked. A transport failure is reported to the attempt,
// which answers nothing yet, so the next provider may.
func (p *Proxy) reverseProxy(id execution.ID, transport http.RoundTripper, m *meter, provider string) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme, pr.Out.URL.Host = "http", id.String()
			pr.SetXForwarded()
		},
		Transport: &metered{RoundTripper: transport, meter: m, cold: func() {
			p.tel.Metrics.Proxy.ColdStarts.WithLabelValues(provider).Inc()
		}},
		ErrorHandler: func(_ http.ResponseWriter, r *http.Request, err error) {
			if failure, ok := r.Context().Value(failureKey{}).(*error); ok {
				*failure = err
			}
		},
		ErrorLog: slog.NewLogLogger(p.tel.Handler(), slog.LevelDebug),
	}
}

// -------------------------------------------------------------------------
// HELPERS
// -------------------------------------------------------------------------

// metered is a transport counting each request on its meter, from sending it
// until the response body is closed.
type metered struct {
	http.RoundTripper
	meter *meter
	cold  func()
}

// RoundTrip counts the request begun, sends it, and counts it done when it
// fails or its response body closes.
func (m *metered) RoundTrip(req *http.Request) (*http.Response, error) {
	if m.meter.start() {
		m.cold()
	}

	resp, err := m.RoundTripper.RoundTrip(req)
	if err != nil {
		m.meter.end()

		return nil, err
	}

	resp.Body = plugin.BodyDone(resp.Body, m.meter.end)

	return resp, nil
}

// recorder keeps the status a response was answered with.
type recorder struct {
	http.ResponseWriter
	status int
}

// WriteHeader keeps the status before passing it on.
func (r *recorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

// Unwrap exposes the writer underneath, so the proxy can flush a streamed
// response and take over an upgraded connection through it.
func (r *recorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

// hostOf is the host a request asked for, without its port or a trailing dot,
// in lower case.
func hostOf(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}

	return strings.ToLower(strings.TrimSuffix(host, "."))
}
