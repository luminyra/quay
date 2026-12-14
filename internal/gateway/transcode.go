package gateway

import (
	"context"
	"crypto/tls"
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

	"github.com/luminyra/lane"
	"github.com/luminyra/quay/internal/config"
	"github.com/luminyra/trans"
	"github.com/luminyra/trans/rest"
	"github.com/luminyra/trans/rpc"
	"github.com/luminyra/trans/sse"
	"github.com/luminyra/trans/ws"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
)

// Transcoding calls reach a cluster through lane itself: a gRPC client
// connection runs over an in-memory pipe to a server whose handler is the
// proxy, where a route that only these connections can use balances, checks,
// retries and secures them like any other request.

// internalServer serves the proxy to the gateway's own gRPC clients.
type internalServer struct {
	server *http.Server
	pipe   *pipeListener
	done   chan struct{}
}

func newInternalServer(proxy *lane.Proxy, logger *slog.Logger) *internalServer {
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	s := &internalServer{
		pipe: &pipeListener{conns: make(chan net.Conn), closed: make(chan struct{})},
		done: make(chan struct{}),
		server: &http.Server{
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				proxy.ServeHTTP(w, internalRequest(r))
			}),
			Protocols: protocols,
			// Every transcoding request of a route shares one connection.
			HTTP2:    &http.HTTP2Config{MaxConcurrentStreams: 1 << 16, MaxReceiveBufferPerConnection: 4<<20 - 1, MaxReceiveBufferPerStream: 1 << 20},
			ErrorLog: slog.NewLogLogger(logger.Handler(), slog.LevelDebug),
		},
	}
	go func() {
		defer close(s.done)
		_ = s.server.Serve(s.pipe)
	}()
	return s
}

// internalRequest makes a transcoding call look to lane like the request it
// serves, so that X-Forwarded-For, -Host and -Proto and consistent hashing on
// the client address are what they would be for a passed-through request. The
// call's authority names its internal route.
func internalRequest(r *http.Request) *http.Request {
	r = r.WithContext(context.WithValue(r.Context(), internalKey{}, true))
	h := r.Header
	h.Set(headerRoute, r.Host)
	if host := h.Get(headerForwardedHost); host != "" {
		r.Host = host
	}
	if h.Get(headerForwardedProto) == "https" {
		r.TLS = &tls.ConnectionState{} // lane reads only its presence
	}
	if ip := h.Get(HeaderClientIP); ip != "" {
		r.RemoteAddr = net.JoinHostPort(ip, "0")
	}
	h.Del(headerForwardedHost)
	h.Del(headerForwardedProto)
	return r
}

func (s *internalServer) Close() error {
	err := s.server.Close()
	_ = s.pipe.Close()
	<-s.done
	return err
}

type pipeListener struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *pipeListener) Addr() net.Addr { return pipeAddr{} }

func (l *pipeListener) dial(ctx context.Context, _ string) (net.Conn, error) {
	client, server := net.Pipe()
	select {
	case l.conns <- pipeConn{server}:
		return client, nil
	case <-l.closed:
		return nil, net.ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// pipeAddr is "@", which lane does not add to X-Forwarded-For.
type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "@" }

type pipeConn struct{ net.Conn }

func (pipeConn) RemoteAddr() net.Addr { return pipeAddr{} }

// sharedConn is the client connection of a route, kept across reloads and
// closed when the route is gone and its calls have ended.
type sharedConn struct {
	conn    *grpc.ClientConn
	refs    atomic.Int64
	retired atomic.Bool
}

func (c *sharedConn) acquire() { c.refs.Add(1) }

func (c *sharedConn) release() {
	if c.refs.Add(-1) == 0 && c.retired.Load() {
		_ = c.conn.Close()
	}
}

func (c *sharedConn) retire() {
	c.retired.Store(true)
	if c.refs.Load() == 0 {
		_ = c.conn.Close()
	}
}

// transcoder serves one transcode route. It outlives reloads that leave its
// settings unchanged.
type transcoder struct {
	route    string
	key      string
	cfg      config.Transcode
	services map[string]bool
	conn     *sharedConn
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

const defaultRefresh = time.Minute

func (g *Gateway) buildTranscoder(r config.Route, plan *routePlan, old, s *state) (*transcoder, error) {
	cfg := *r.Transcode
	name := r.Name
	conn := old.conns[name]
	if conn == nil {
		cc, err := grpc.NewClient("passthrough:///"+internalHost(name),
			grpc.WithContextDialer(g.inner.pipe.dial),
			grpc.WithTransportCredentials(insecure.NewCredentials()),
			grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(16<<20)))
		if err != nil {
			return nil, err
		}
		conn = &sharedConn{conn: cc}
	}
	s.conns[name] = conn

	// A browser does not send a bearer token or API key on its own, so such
	// routes need no cross-site request forgery protection; public and
	// client certificate routes do, except for the origins CORS admits.
	headerAuth := len(plan.providers) > 0 && !slices.ContainsFunc(plan.providers, func(p *provider) bool { return p.header == "" })
	var origins []string
	if c := r.Plugins.CORS; c != nil {
		origins = c.AllowedOrigins
		headerAuth = headerAuth || slices.Contains(origins, "*")
	}
	key := fingerprint(cfg, r.Timeout, headerAuth, origins)

	var files *protoregistry.Files
	if cfg.DescriptorSet != "" {
		var err error
		if files, err = readDescriptorSet(cfg.DescriptorSet); err != nil {
			return nil, err
		}
	}
	prev := old.transcoders[name]
	if prev != nil && prev.key == key && prev.conn == conn {
		if files != nil {
			// Reject a broken file now rather than after the switch.
			if _, err := rest.DynamicServices(files, conn.conn, cfg.Services...); err != nil {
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
		Conn:            conn.conn,
		SSE:             &sse.Server{},
		WebSocket:       &ws.Server{Logger: g.logger},
		GRPCWeb:         cfg.GRPCWeb,
		UnaryTimeout:    r.Timeout,
		MaxRequestBytes: cfg.MaxRequestBytes,
		ForwardHeaders: slices.Concat(identityHeaders,
			[]string{headerForwardedHost, headerForwardedProto, "X-Request-Id"}, cfg.ForwardHeaders),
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
	services, err := rest.DynamicServices(files, t.conn.conn, t.cfg.Services...)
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
		t.conn.acquire()
		defer t.conn.release()
		files, err = rest.ReflectFiles(ctx, t.conn.conn, t.cfg.Services...)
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
				reject(w, r, http.StatusNotFound, trans.Unimplemented, "the route does not serve this gRPC method")
				return
			}
			native.ServeHTTP(w, r)
			return
		}
		if !t.loaded.Load() {
			reject(w, r, http.StatusServiceUnavailable, trans.Unavailable, "the service's descriptors are not loaded yet")
			return
		}
		r.Header.Set(headerForwardedHost, r.Host)
		proto := "http"
		if r.TLS != nil {
			proto = "https"
		}
		r.Header.Set(headerForwardedProto, proto)
		t.conn.acquire()
		defer t.conn.release()
		t.rest.ServeHTTP(w, r)
	})
}
