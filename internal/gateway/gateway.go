// Package gateway turns a quay configuration into an http.Handler: a lane
// proxy whose routes carry authentication, limits, CORS and transcoding.
package gateway

import (
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/luminyra/disc"
	"github.com/luminyra/lane"
	"github.com/luminyra/obs/telemetry"
	"github.com/luminyra/quay/internal/config"
	"github.com/luminyra/resil"
	"github.com/luminyra/trans"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

const (
	internalRoutePrefix = "~"
	// headerRoute selects the internal route of a transcoding call, and the
	// forwarded headers carry what the client's request was to that call. All
	// are removed before the backend; clients cannot send them.
	headerRoute          = "X-Quay-Route"
	headerForwardedHost  = "X-Quay-Forwarded-Host"
	headerForwardedProto = "X-Quay-Forwarded-Proto"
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
	Logger  *slog.Logger
	// Wait bounds how long Apply waits for endpoints and descriptors; zero
	// means 2s, negative does not wait.
	Wait time.Duration
}

// Gateway is an http.Handler, safe for concurrent use.
type Gateway struct {
	opts    Options
	logger  *slog.Logger
	proxy   *lane.Proxy
	trusted trans.Middleware
	tracer  trace.Tracer
	metrics *metrics
	inner   *internalServer

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu       sync.Mutex // serializes Apply and Close
	closed   bool
	current  atomic.Pointer[state]
	building *state // read by wrap during lane's Apply

	// tlsConfigs is lane's Options.TLS. It is changed only under mu, outside
	// lane's Apply; lane reads it only during Apply.
	tlsConfigs map[string]*tls.Config
}

// New returns a Gateway that answers 503 until the first Apply.
func New(opts Options) *Gateway {
	g := &Gateway{opts: opts, logger: cmp.Or(opts.Logger, slog.Default()), tlsConfigs: map[string]*tls.Config{}}
	g.ctx, g.cancel = context.WithCancel(context.Background())
	g.trusted = trans.TrustProxies(opts.TrustedProxies...)
	if opts.Telemetry != nil {
		g.metrics = newMetrics(opts.Telemetry.ProxyMetrics())
		if opts.Trace {
			g.tracer = opts.Telemetry.TracerProvider().Tracer("github.com/luminyra/quay")
		}
	}
	g.proxy = lane.New(lane.Options{
		Discoverers:    opts.Discoverers,
		TLS:            g.tlsConfigs,
		Wrap:           g.wrap,
		Observer:       &observer{g},
		TrustedProxies: opts.TrustedProxies,
		Logger:         g.logger,
		DiscoveryWait:  opts.Wait,
		ErrorMessage:   g.laneMessage,
	})
	g.inner = newInternalServer(g.proxy, g.logger)
	return g
}

// Apply builds cfg, which must be valid, and switches to it. Requests in
// flight finish on the configuration they started with, and state that did
// not change, such as rate limiters, key caches and connection pools, is
// kept. On error the current configuration stays.
func (g *Gateway) Apply(cfg *config.Config) error {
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

	for name, u := range next.upstream {
		g.tlsConfigs[name] = u.config
	}
	g.building = next
	err = g.proxy.Apply(next.lane)
	g.building = nil
	if err != nil {
		for name := range next.upstream {
			if old == nil || old.upstream[name] == nil {
				delete(g.tlsConfigs, name)
			}
		}
		g.discard(next, old)
		return err
	}
	if old != nil {
		for name := range old.upstream {
			if next.upstream[name] == nil {
				delete(g.tlsConfigs, name)
			}
		}
	}
	g.commit(next, old)
	return nil
}

// ServeHTTP removes identity headers that the client sent and proxies the
// request.
func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	stripIdentity(r)
	if trans.ContextTranslator(r.Context()) == nil {
		// A server without Context as its base context.
		r = r.WithContext(g.Context(r.Context()))
	}
	if s := g.opts.Shedder; s != nil && !s.Allow() {
		grpcErrors(w, r, func(w http.ResponseWriter) {
			reject(w, r, http.StatusServiceUnavailable, trans.Unavailable, msgOverloaded)
		})
		return
	}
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
			g.proxy.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), grpcKey{}, findGRPCWriter(w))))
		})
		return
	}
	g.proxy.ServeHTTP(w, r)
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
	if s := g.current.Load(); s != nil {
		for _, c := range s.conns {
			c.retire()
		}
	}
	err := g.inner.Close()
	return errors.Join(err, g.proxy.Close())
}

// Status describes what the gateway serves.
type Status struct {
	Generation int                  `json:"generation"`
	AppliedAt  time.Time            `json:"applied_at"`
	Clusters   []lane.ClusterStatus `json:"clusters"`
	Transcode  []TranscodeStatus    `json:"transcode,omitempty"`
}

// Status returns the current state.
func (g *Gateway) Status() Status {
	var out Status
	s := g.current.Load()
	if s == nil {
		return out
	}
	out.Generation, out.AppliedAt = s.generation, s.appliedAt
	out.Clusters = g.proxy.Status().Clusters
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

func fingerprint(v ...any) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%#v", v))
	return hex.EncodeToString(sum[:8])
}

// internalHost is the authority of a route's transcoding calls, which names the
// internal route that serves them.
func internalHost(route string) string { return "r" + fingerprint(route) + ".quay.internal" }

func internalRoute(r lane.Route) lane.Route {
	r.Match = lane.Match{Headers: []lane.HeaderMatch{{Name: headerRoute, Value: internalHost(r.Name)}}}
	r.RequestHeaders.Remove = append(slices.Clone(r.RequestHeaders.Remove), headerRoute)
	r.Name = internalRoutePrefix + r.Name
	r.Priority = math.MaxInt32
	r.Rewrite = lane.Rewrite{Host: r.Rewrite.Host, EndpointHost: r.Rewrite.Host == ""}
	r.Plugins = nil
	return r
}
