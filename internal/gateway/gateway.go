// Package gateway turns a quay configuration into an http.Handler: a lane
// proxy whose routes carry authentication, limits, CORS and transcoding.
package gateway

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/luminyra/disc"
	"github.com/luminyra/lane"
	"github.com/luminyra/obs/otelresil"
	"github.com/luminyra/obs/telemetry"
	"github.com/luminyra/quay/internal/admission"
	"github.com/luminyra/quay/internal/config"
	"github.com/luminyra/resil"
	"github.com/luminyra/trans"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

const (
	internalRoutePrefix = "~"
	// defaultWait is how long Apply waits for the first endpoints of a new
	// cluster and the first descriptors of a new transcode route.
	defaultWait = 2 * time.Second
)

// Options configures a Gateway. They cannot change while it runs.
type Options struct {
	// Discoverers are the sources of endpoints that clusters name.
	Discoverers map[string]disc.Discoverer
	// TrustedProxies are peers whose forwarding headers are believed.
	TrustedProxies []netip.Prefix
	// Telemetry records proxy metrics and, with Trace, a span per request.
	Telemetry *telemetry.Instruments
	Trace     bool
	// Shedder, when set, rejects requests while the process is overloaded.
	Shedder *resil.Shedder
	// Counters holds the counters of shared rate limits, and is required by a
	// configuration that has any.
	Counters resil.CounterStore
	Logger   *slog.Logger
	// BodyIdle bounds the wait for the next byte of the body of an HTTP/1
	// request; zero means no bound.
	BodyIdle time.Duration
	// Wait bounds how long Apply waits for endpoints and descriptors; zero
	// means 2s, negative does not wait.
	Wait time.Duration
}

// Gateway is an http.Handler, safe for concurrent use.
type Gateway struct {
	opts    Options
	logger  *slog.Logger
	initial *network
	publish sync.RWMutex
	tracer  trace.Tracer
	// authClient asks external authorization services.
	authClient *http.Client
	// descriptors caches the descriptor set files of transcode routes.
	descriptors *descriptorSets
	metrics     *metrics
	resil       *otelresil.Metrics // nil without Telemetry

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu       sync.Mutex // serializes Apply and Close
	closed   bool
	current  atomic.Pointer[state]
	building *state // read by wrap during lane's Apply

	inProgress admission.Counter // of requests, for limits
}

// New returns a Gateway that answers 503 until the first Apply.
func New(opts Options) *Gateway {
	g := &Gateway{opts: opts, logger: cmp.Or(opts.Logger, slog.Default())}
	g.ctx, g.cancel = context.WithCancel(context.Background())

	g.authClient = newAuthClient()
	g.descriptors = newDescriptorSets()
	if opts.Telemetry != nil {
		g.metrics = newMetrics(opts.Telemetry)
		g.observeLibraries()
		if opts.Trace {
			g.tracer = opts.Telemetry.TracerProvider().Tracer("github.com/luminyra/quay")
		}
	}
	g.initial = g.newNetwork(opts.Discoverers, opts.TrustedProxies)
	return g
}

type network struct {
	proxy    *lane.Proxy
	prefixes []netip.Prefix
	trusted  trans.Middleware
	requests sync.WaitGroup
}

type proxyContextKey struct{}

func (g *Gateway) newNetwork(sources map[string]disc.Discoverer, prefixes []netip.Prefix) *network {
	p := lane.New(lane.Options{
		Discoverers:    sources,
		Wrap:           g.wrap,
		Observer:       &observer{g},
		TrustedProxies: prefixes,
		Logger:         g.logger,
		DiscoveryWait:  g.opts.Wait,
		ErrorMessage:   g.laneMessage,
	})
	return &network{proxy: p, prefixes: prefixes, trusted: trans.TrustProxies(prefixes...)}
}

func (g *Gateway) network(s *state) *network {
	if s != nil {
		return s.network
	}
	return g.initial
}

// Pin the proxy before a concurrent publication can start draining it.
func (g *Gateway) acquire() (*state, *network) {
	g.publish.RLock()
	s := g.current.Load()
	n := g.network(s)
	n.requests.Add(1)
	g.publish.RUnlock()
	return s, n
}

func (g *Gateway) requestNetwork(r *http.Request) *network {
	if n, ok := r.Context().Value(proxyContextKey{}).(*network); ok {
		return n
	}
	return g.network(g.current.Load())
}

// Trusted reports whether a new connection comes from a trusted proxy.
func (g *Gateway) Trusted(ip netip.Addr) bool {
	return slices.ContainsFunc(g.network(g.current.Load()).prefixes, func(p netip.Prefix) bool { return p.Contains(ip) })
}

// Apply builds cfg, which must be valid, and switches to it. Requests in
// flight finish on the configuration they started with, and state that did
// not change, such as rate limiters, key caches and connection pools, is
// kept. On error the current configuration stays.
func (g *Gateway) Apply(cfg *config.Config) error {
	return g.ApplyNetwork(cfg, nil)
}

// ApplyNetwork also replaces discovery and proxy trust when sources is non-nil.
func (g *Gateway) ApplyNetwork(cfg *config.Config, sources map[string]disc.Discoverer) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return lane.ErrClosed
	}
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("quay: invalid config: %w", err)
	}
	old := g.current.Load()
	next, err := g.build(cfg, old)
	if err != nil {
		return fmt.Errorf("quay: invalid config: %w", err)
	}

	configs := make(map[string]*tls.Config, len(next.upstream))
	for name, u := range next.upstream {
		configs[name] = u.config
	}
	g.building = next
	next.network = g.network(old)
	if sources != nil {
		next.network = g.newNetwork(sources, cfg.Proxies())
	}
	err = next.network.proxy.ApplyWithTLS(next.lane, configs)
	g.building = nil
	if err != nil {
		if sources != nil {
			_ = next.network.proxy.Close()
		}
		g.discard(next, old)
		return err
	}
	g.commit(next, old)
	if next.identity.signer == nil {
		g.logger.Warn("quay: identity signing disabled")
	}
	return nil
}

// ServeHTTP removes identity and hop-by-hop headers that the client sent and proxies the
// request.
func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	r, settle := boundBody(w, r, g.opts.BodyIdle)
	defer settle()
	endConnection(r)
	stripIdentity(r)
	if trans.ContextTranslator(r.Context()) == nil {
		// A server without Context as its base context.
		r = r.WithContext(g.Context(r.Context()))
	}
	s, n := g.acquire()
	defer n.requests.Done()
	r = r.WithContext(context.WithValue(r.Context(), proxyContextKey{}, n))
	if s != nil && s.steered {
		r = r.WithContext(context.WithValue(r.Context(), rolloutKey{}, &rollout{}))
	}
	if s := g.opts.Shedder; s != nil && !s.Allow() {
		grpcErrors(w, r, func(w http.ResponseWriter) {
			reject(w, r, http.StatusServiceUnavailable, trans.Unavailable, msgOverloaded)
		})
		return
	}
	if s == nil || s.entry == nil {
		g.serve(w, r)
		return
	}
	r = g.withClientIP(r)
	admitted := false
	grpcErrors(w, r, func(refused http.ResponseWriter) {
		s.entry(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			admitted = true
			g.serve(w, r) // what is admitted is answered as without limits
		})).ServeHTTP(refused, r)
	})
	if !admitted {
		g.metrics.limited(r.Context())
	}
}

func (g *Gateway) serve(w http.ResponseWriter, r *http.Request) {
	if g.tracer != nil {
		p := g.opts.Telemetry.Propagator()
		ctx := p.Extract(r.Context(), propagation.HeaderCarrier(r.Header))
		ctx, span := g.tracer.Start(ctx, "quay "+r.Method, trace.WithSpanKind(trace.SpanKindServer))
		defer span.End()
		p.Inject(ctx, propagation.HeaderCarrier(r.Header))
		r = r.WithContext(ctx)
	}
	if isGRPCWeb(r.Header) {
		// lane answers gRPC-Web with problem details, also before any route
		// runs, so turn those into a status here.
		grpcErrors(w, r, func(w http.ResponseWriter) {
			g.requestNetwork(r).proxy.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), grpcKey{}, findGRPCWriter(w))))
		})
		return
	}
	g.requestNetwork(r).proxy.ServeHTTP(w, r)
}

// Shutdown ends the streams that transcode routes serve and waits for their
// requests. Call it while the HTTP servers shut down.
func (g *Gateway) Shutdown(ctx context.Context) error {
	s := g.current.Load()
	if s == nil {
		return nil
	}
	var errs []error
	for _, t := range s.transcoders {
		errs = append(errs, t.rest.Shutdown(ctx))
	}
	return errors.Join(errs...)
}

// Close stops background work and closes upstream connections.
func (g *Gateway) Close() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return nil
	}
	g.closed = true
	g.cancel()
	g.wg.Wait()
	g.authClient.CloseIdleConnections()
	return g.network(g.current.Load()).proxy.Close()
}

// Dial connects to a cluster by its configured name, for a TCP listener. key
// keeps a client on one endpoint with ring_hash.
func (g *Gateway) Dial(ctx context.Context, cluster, key string) (net.Conn, error) {
	s, n := g.acquire()
	defer n.requests.Done()
	if s != nil {
		if renamed, ok := s.renamed[cluster]; ok {
			cluster = renamed
		}
	}
	return n.proxy.Dial(ctx, cluster, key)
}

// Status describes what the gateway serves.
type Status struct {
	IdentitySigning bool                 `json:"identity_signing"`
	Generation      int                  `json:"generation"`
	AppliedAt       time.Time            `json:"applied_at"`
	Clusters        []lane.ClusterStatus `json:"clusters"`
	Transcode       []TranscodeStatus    `json:"transcode,omitempty"`
}

// Status returns the current state.
func (g *Gateway) Status() Status {
	var out Status
	s := g.current.Load()
	if s == nil {
		return out
	}
	out.IdentitySigning = s.identity.signer != nil
	out.Generation, out.AppliedAt = s.generation, s.appliedAt
	out.Clusters = s.network.proxy.Status().Clusters
	for i := range out.Clusters {
		out.Clusters[i].Name = clusterName(out.Clusters[i].Name)
	}
	for _, t := range s.transcoders {
		out.Transcode = append(out.Transcode, t.status())
	}
	slices.SortFunc(out.Transcode, func(a, b TranscodeStatus) int { return strings.Compare(a.Route, b.Route) })
	return out
}

// clusterName removes the upstream TLS fingerprint from a lane cluster name.
func clusterName(s string) string {
	name, _, _ := strings.Cut(s, "@")
	return name
}

func internalRoute(r lane.Route) lane.Route {
	r.Match, r.Internal = lane.Match{}, true
	r.Name = internalRoutePrefix + r.Name
	r.Rewrite = lane.Rewrite{Host: r.Rewrite.Host, EndpointHost: r.Rewrite.Host == ""}
	r.Plugins = nil
	return r
}
