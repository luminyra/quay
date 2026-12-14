package gateway

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/luminyra/quay/internal/config"
	"github.com/luminyra/quay/internal/grpcbridge"
	"github.com/luminyra/trans"
	"github.com/luminyra/trans/rest"
	"github.com/luminyra/trans/rpc"
	"github.com/luminyra/trans/sse"
	"github.com/luminyra/trans/ws"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
)

// Transcoding calls reach a cluster through lane itself: the gRPC connection
// of a route hands its calls to an internal route of the proxy, which balances,
// checks, retries and secures them like any other request.

type originKey struct{}

// internalConn is the connection of a transcode route's calls.
func (g *Gateway) internalConn(route string, maxRecv int) *grpcbridge.Conn {
	name := internalRoutePrefix + route
	return grpcbridge.New(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.proxy.ServeRoute(w, internalRequest(r), name)
	}), maxRecv, g.logger)
}

// internalRequest makes a transcoding call look to lane like the request it
// serves, so that X-Forwarded-For, -Host and -Proto and consistent hashing on
// the client address are what they would be for a passed-through request. Calls
// of the gateway's own, such as reflection, have no such request.
func internalRequest(r *http.Request) *http.Request {
	ctx := context.WithValue(r.Context(), internalKey{}, true)
	r = r.WithContext(ctx)
	origin, ok := ctx.Value(originKey{}).(*http.Request)
	if !ok {
		return r
	}
	r.Host, r.TLS, r.RemoteAddr = origin.Host, origin.TLS, origin.RemoteAddr
	if ip := origin.Header.Get(HeaderClientIP); ip != "" {
		r.RemoteAddr = net.JoinHostPort(ip, "0")
	}
	return r
}

// transcoder serves one transcode route. It outlives reloads that leave its
// settings unchanged.
type transcoder struct {
	route    string
	key      string
	cfg      config.Transcode
	services map[string]bool
	conn     *grpcbridge.Conn
	rest     *rest.Gateway
	logger   *slog.Logger

	started bool
	cancel  context.CancelFunc
	done    chan struct{}
	kick    chan struct{}
	first   chan struct{} // closed after the first attempt to load

	loaded atomic.Bool

	mu      sync.Mutex
	files   *protoregistry.Files
	lastErr error
}

// TranscodeStatus describes a transcode route.
type TranscodeStatus struct {
	Route    string   `json:"route"`
	Services []string `json:"services"`
	Loaded   bool     `json:"loaded"`
	Error    string   `json:"error,omitempty"`
}

func (t *transcoder) status() TranscodeStatus {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := TranscodeStatus{Route: t.route, Services: t.cfg.Services, Loaded: t.loaded.Load()}
	if t.lastErr != nil {
		s.Error = t.lastErr.Error()
	}
	return s
}

const (
	defaultRefresh = time.Minute
	// maxResponseBytes bounds a message that a transcoded call returns.
	maxResponseBytes = 16 << 20
)

func (g *Gateway) buildTranscoder(b *routeBuild) (*transcoder, error) {
	r := b.route
	cfg := *r.Transcode
	name := r.Name
	conn := g.internalConn(name, maxResponseBytes)

	// A browser does not send a bearer token or API key on its own, so such
	// routes need no cross-site request forgery protection; public and
	// client certificate routes do, except for the origins CORS admits.
	headerAuth := len(b.providers) > 0 && !slices.ContainsFunc(b.providers, func(p *provider) bool { return p.header == "" })
	var origins []string
	if c := r.Plugins.CORS; c != nil {
		origins = c.AllowedOrigins
		headerAuth = headerAuth || slices.Contains(origins, "*")
	}
	// Headers that the external service sets reach the backend as metadata.
	var granted []string
	if e := r.Plugins.ExternalAuth; e != nil {
		granted = e.UpstreamHeaders
	}
	key := fingerprint(cfg, r.Timeout, headerAuth, origins, granted)

	var files *protoregistry.Files
	if cfg.DescriptorSet != "" {
		var err error
		if files, err = readDescriptorSet(cfg.DescriptorSet); err != nil {
			return nil, err
		}
	}
	prev := b.old.transcoders[name]
	if prev != nil && prev.key == key {
		if files != nil {
			// Reject a broken file now rather than after the switch.
			if _, err := rest.DynamicServices(files, conn, cfg.Services...); err != nil {
				return nil, err
			}
		}
		return prev, nil
	}

	t := &transcoder{
		route: name, key: key, cfg: cfg, conn: conn, logger: g.logger.With(slog.String("route", name)),
		services: map[string]bool{}, done: make(chan struct{}), kick: make(chan struct{}, 1), first: make(chan struct{}),
	}
	for _, service := range cfg.Services {
		t.services[service] = true
	}
	options := rest.Options{
		RPC:             rpc.Options{Logger: g.logger},
		Conn:            conn,
		SSE:             &sse.Server{},
		WebSocket:       &ws.Server{Logger: g.logger},
		GRPCWeb:         cfg.GRPCWeb,
		UnaryTimeout:    r.Timeout,
		MaxRequestBytes: cfg.MaxRequestBytes,
		ForwardHeaders:  slices.Concat(identityHeaders, []string{"X-Request-Id"}, cfg.ForwardHeaders, granted),
		ResponseHeaders: cfg.ResponseHeaders,
	}
	if headerAuth {
		options.AllowCrossOrigin = true
	} else {
		protection := http.NewCrossOriginProtection()
		for _, o := range origins {
			// Wildcard origins cannot be listed; they stay rejected for
			// unsafe methods.
			_ = protection.AddTrustedOrigin(o)
		}
		options.CrossOrigin = protection
	}
	t.rest = rest.New(nil, options)
	// Surfaces invalid forward_headers and response_headers.
	if err := t.rest.ReplaceAll(); err != nil {
		return nil, err
	}
	switch {
	case files != nil:
		if err := t.install(files); err != nil {
			return nil, err
		}
	case prev != nil:
		// Serve what the predecessor knew until the next fetch.
		prev.mu.Lock()
		known := prev.files
		prev.mu.Unlock()
		if known != nil {
			_ = t.install(known)
		}
	}
	return t, nil
}

func readDescriptorSet(file string) (*protoregistry.Files, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var set descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(data, &set); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	files, err := protodesc.NewFiles(&set)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return files, nil
}

// install replaces the routes with those of files.
func (t *transcoder) install(files *protoregistry.Files) error {
	services, err := rest.DynamicServices(files, t.conn, t.cfg.Services...)
	if err == nil {
		err = t.rest.ReplaceAll(services...)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.lastErr = err
	if err == nil {
		t.files = files
		t.loaded.Store(true)
	}
	return err
}

func (t *transcoder) load(ctx context.Context) error {
	var files *protoregistry.Files
	var err error
	if t.cfg.DescriptorSet != "" {
		files, err = readDescriptorSet(t.cfg.DescriptorSet)
	} else {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		files, err = rest.ReflectFiles(ctx, t.conn, t.cfg.Services...)
	}
	if err != nil {
		t.mu.Lock()
		t.lastErr = err
		t.mu.Unlock()
		return err
	}
	return t.install(files)
}

// startTranscoder keeps the descriptors of t fresh until it is stopped.
func (g *Gateway) startTranscoder(t *transcoder) {
	ctx, cancel := context.WithCancel(g.ctx)
	t.started, t.cancel = true, cancel
	every := t.cfg.Refresh
	if every == 0 {
		every = defaultRefresh
	}
	g.wg.Go(func() {
		defer close(t.done)
		backoff := 100 * time.Millisecond
		for first := true; ; first = false {
			err := t.load(ctx)
			if first {
				close(t.first)
			}
			wait := every
			if err != nil && ctx.Err() == nil {
				t.logger.Warn("quay: descriptors not loaded", slog.Any("error", err))
				wait = min(backoff, every)
				backoff = min(2*backoff, 30*time.Second)
			} else {
				backoff = 100 * time.Millisecond
			}
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-t.kick:
				timer.Stop()
			case <-timer.C:
			}
		}
	})
}

func (t *transcoder) refreshNow() {
	select {
	case t.kick <- struct{}{}:
	default:
	}
}

// stop ends the refreshes. Requests in progress finish.
func (t *transcoder) stop() {
	if !t.started {
		return
	}
	t.cancel()
	<-t.done
}

// handler serves HTTP/JSON and gRPC-Web with t, and passes native gRPC calls
// of the listed services to native when the route allows them.
func (t *transcoder) handler(native http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isNativeGRPC(r.Header) {
			service, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
			if !t.cfg.GRPC || !t.services[service] {
				reject(w, r, http.StatusNotFound, trans.Unimplemented, msgMethodNotServed)
				return
			}
			native.ServeHTTP(w, r)
			return
		}
		if !t.loaded.Load() {
			reject(w, r, http.StatusServiceUnavailable, trans.Unavailable, msgNotReady)
			return
		}
		t.rest.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), originKey{}, r)))
	})
}
