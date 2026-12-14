// Package app runs quay: it loads the configuration, serves the listeners
// and the admin address, reloads and shuts down.
package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/luminyra/codec/json"
	"github.com/luminyra/conf"
	"github.com/luminyra/conf/consul"
	"github.com/luminyra/disc"
	discconsul "github.com/luminyra/disc/consul"
	"github.com/luminyra/disc/k8s"
	"github.com/luminyra/obs/otelresil"
	"github.com/luminyra/obs/telemetry"
	"github.com/luminyra/quay/internal/config"
	"github.com/luminyra/quay/internal/gateway"
	"github.com/luminyra/resil"
	"github.com/luminyra/sl"
	"github.com/luminyra/srv"
)

// Options are the parts of Run that a test or a main function chooses.
type Options struct {
	// Version is reported in telemetry.
	Version string
	// Log receives the log; nil means standard error.
	Log io.Writer
	// Lookup reads the environment; nil means os.LookupEnv.
	Lookup func(string) (string, bool)
	// Started, when set, is called once every listener accepts, with the
	// bound address of each by name; "admin" names the admin listener.
	Started func(map[string]net.Addr)
}

const defaultReadHeaderTimeout, defaultIdleTimeout = 10 * time.Second, 2 * time.Minute

// Program returns how quay loads its configuration: from a Consul key when
// QUAY_CONSUL_KEY is set, then the file that -config names, then the
// environment.
func Program(lookup func(string) (string, bool)) (conf.Program, []conf.Trigger) {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	program := conf.Program{Name: "quay", Decode: config.Decode, Keys: "yaml", Env: true, Lookup: lookup}
	key, ok := lookup("QUAY_CONSUL_KEY")
	if !ok || key == "" {
		return program, nil
	}
	kv := consul.KVConfig{Key: key}
	kv.Addr, _ = lookup("QUAY_CONSUL_ADDR")
	kv.Token, _ = lookup("QUAY_CONSUL_TOKEN")
	program.Sources = []conf.Source{consul.KV(kv, config.Decode)}
	return program, []conf.Trigger{consul.Changes(kv)}
}

type app struct {
	live   *conf.Live[config.Config]
	gw     *gateway.Gateway
	logger *slog.Logger

	path       string // of the configuration file, if any
	writeToken string
	writing    sync.Mutex // serializes PUT /config

	mu        sync.Mutex // serializes reloads
	applied   *config.Config
	lastError string
}

// Run serves until ctx ends. args are the command-line arguments.
func Run(ctx context.Context, args []string, o Options) (err error) {
	// Caught from the start, so that a signal during startup does not end the
	// process.
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	defer signal.Stop(hup)

	out := o.Log
	if out == nil {
		out = os.Stderr
	}
	program, triggers := Program(o.Lookup)
	program.Output = out
	live, err := program.Watch[config.Config](args, triggers...)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return srv.UsageError(err)
	}
	cfg := live.Get()
	logger := sl.New(out, cfg.Log, telemetry.LogMiddleware())
	slog.SetDefault(logger)

	tc := cfg.Telemetry
	tc.Prometheus = tc.Prometheus || !cfg.Admin.Disabled
	ins, err := telemetry.Setup(ctx, tc, telemetry.WithService("quay", o.Version), telemetry.WithErrorLogger(logger))
	if err != nil {
		return fmt.Errorf("telemetry: %w", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := ins.Shutdown(ctx); err != nil {
			logger.Warn("telemetry not flushed", slog.Any("error", err))
		}
	}()
	// With telemetry.otlp_logs, records also go to the collector. The
	// error logger above stays as it was, so failed exports are not exported.
	logger = slog.New(ins.LogHandler(logger.Handler()))
	slog.SetDefault(logger)

	discoverers, err := Discoverers(cfg.Discovery, logger)
	if err != nil {
		return srv.UsageError(err)
	}
	var trusted []netip.Prefix
	for _, s := range cfg.TrustedProxies {
		p, _ := config.ParsePrefix(s) // validated
		trusted = append(trusted, p)
	}
	opts := gateway.Options{
		Discoverers: discoverers, TrustedProxies: trusted,
		Telemetry: ins, Trace: tc.Endpoint != "", Logger: logger,
	}
	if s := cfg.LoadShedding; s != nil {
		shedder, err := otelresil.New(ins).NewShedder("load_shedding", resil.ShedderConfig{Threshold: s.CPUThreshold})
		if err != nil {
			return srv.UsageError(err)
		}
		defer shedder.Close()
		opts.Shedder = shedder
	}
	if s := cfg.SharedStore; s != nil {
		store, closeStore, err := counters(ctx, s, logger)
		if err != nil {
			return err
		}
		defer closeStore()
		opts.Counters = store
	}
	a := &app{live: live, gw: gateway.New(opts), logger: logger, writeToken: cfg.Admin.WriteToken, path: configPath(args, o.Lookup)}
	defer a.gw.Close()
	if err := a.apply(); err != nil {
		return srv.UsageError(err)
	}
	live.OnChange(func(_, _ *config.Config) { _ = a.apply() })
	live.OnError(a.failed)

	life := cfg.Lifecycle
	life.Logger = logger
	service := srv.New(life)

	var binder srv.Binder = srv.ListenConfig{}
	if u := cfg.Upgrade; u.Enabled {
		upgrader, err := srv.NewUpgrader(srv.UpgradeConfig{
			Signal: syscall.SIGUSR2, PIDFile: u.PIDFile, ReadyTimeout: u.ReadyTimeout, Logger: logger,
		})
		if err != nil {
			return err
		}
		binder = upgrader
		service.Add(srv.Serve("upgrader", upgrader))
	}

	servers := map[string]interface{ Addr() net.Addr }{}
	var workers []srv.Component
	if !cfg.Admin.Disabled {
		admin := &http.Server{
			Handler:           a.admin(service, ins.PrometheusHandler(), cfg.Admin.AllowRemote),
			ReadHeaderTimeout: defaultReadHeaderTimeout,
			IdleTimeout:       defaultIdleTimeout,
		}
		server := srv.HTTP(cfg.Admin.Address, admin).Bind(binder)
		servers["admin"] = server
		service.Add(srv.Serve("admin", server))
	}

	handler := http.Handler(a.gw)
	if !cfg.AccessLog.Disabled {
		handler = sl.HTTPMiddleware(logger, sl.HTTPConfig{
			RequestIDHeader: "X-Request-Id",
			ClientIP:        a.gw.ClientIP,
		})(handler)
	}
	var public []srv.Component
	for _, l := range cfg.Listeners {
		if l.TCP != nil {
			server, run, err := a.newTCPServer(l, binder, cfg.AccessLog.Disabled)
			if err != nil {
				return srv.UsageError(fmt.Errorf("listener %s: %w", l.Name, err))
			}
			for i, fn := range run {
				workers = append(workers, srv.Worker(fmt.Sprintf("certificates-%s-%d", l.Name, i), fn))
			}
			servers[l.Name] = server
			public = append(public, srv.Serve(l.Name, server))
			continue
		}
		server, run, err := newServer(l, handler, logger)
		if err != nil {
			return srv.UsageError(fmt.Errorf("listener %s: %w", l.Name, err))
		}
		// Read once per error rather than put on every request.
		base := a.gw.Context(context.Background())
		server.BaseContext = func(net.Listener) context.Context { return base }
		for i, fn := range run {
			workers = append(workers, srv.Worker(fmt.Sprintf("certificates-%s-%d", l.Name, i), fn))
		}
		served := srv.HTTP(l.Address, server).Bind(binder)
		servers[l.Name] = served
		public = append(public, srv.Serve(l.Name, served))
	}
	// The transcoded streams end while the listeners drain.
	public = append(public, srv.Drain("streams", a.gw))
	service.Add(srv.Together(public...))
	service.Add(workers...)
	service.Add(
		srv.Worker("config", live.Run),
		srv.Worker("sighup", func(ctx context.Context) error {
			for {
				select {
				case <-ctx.Done():
					return nil
				case <-hup:
					_ = a.reload()
				}
			}
		}),
	)
	if o.Started != nil {
		service.Add(srv.Hook("started", func(context.Context) error {
			addrs := map[string]net.Addr{}
			for name, s := range servers {
				addrs[name] = s.Addr()
			}
			o.Started(addrs)
			return nil
		}, nil))
	}
	for name, s := range servers {
		service.Add(srv.Hook("log-"+name, func(context.Context) error {
			logger.Info("listening", slog.String("listener", name), slog.String("address", s.Addr().String()))
			return nil
		}, nil))
	}
	return service.Run(ctx)
}

func (a *app) newTCPServer(l config.Listener, binder srv.Binder, quiet bool) (*tcpServer, []func(context.Context) error, error) {
	s := &tcpServer{name: l.Name, address: l.Address, cfg: *l.TCP, binder: binder, dial: a.gw.Dial, errorLog: a.logger}
	if !quiet {
		s.logger = a.logger
	}
	var run []func(context.Context) error
	if l.TLS != nil {
		cfg, watch, err := gateway.ServerTLS(*l.TLS, a.logger)
		if err != nil {
			return nil, nil, err
		}
		s.tls, run = forwardTLS(cfg), watch
	}
	return s, run, nil
}

func newServer(l config.Listener, handler http.Handler, logger *slog.Logger) (*http.Server, []func(context.Context) error, error) {
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	server := &http.Server{
		Handler:           handler,
		Protocols:         protocols,
		ReadHeaderTimeout: l.ReadHeaderTimeout,
		IdleTimeout:       l.IdleTimeout,
		MaxHeaderBytes:    l.MaxHeaderBytes,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelDebug),
		// No ReadTimeout or WriteTimeout: they would cut streams short.
		// Routes set their own limits.
	}
	if server.ReadHeaderTimeout == 0 {
		server.ReadHeaderTimeout = defaultReadHeaderTimeout
	}
	if server.IdleTimeout == 0 {
		server.IdleTimeout = defaultIdleTimeout
	}
	if l.TLS == nil {
		protocols.SetUnencryptedHTTP2(true)
		return server, nil, nil
	}
	protocols.SetHTTP2(true)
	tlsConfig, run, err := gateway.ServerTLS(*l.TLS, logger)
	server.TLSConfig = tlsConfig
	return server, run, err
}

// Discoverers builds the endpoint sources of the configuration.
func Discoverers(sources map[string]config.Discoverer, logger *slog.Logger) (map[string]disc.Discoverer, error) {
	out := map[string]disc.Discoverer{}
	for name, d := range sources {
		var v disc.Discoverer
		var err error
		switch {
		case d.DNS != nil:
			c := d.DNS.DNSConfig
			host := d.DNS.Host
			if host == "" {
				host = "{service}"
			}
			c.Host = func(service string) string { return strings.ReplaceAll(host, "{service}", service) }
			c.Logger = logger
			v = disc.NewDNS(c)
		case d.Consul != nil:
			c := *d.Consul
			c.Logger = logger
			v, err = discconsul.New(c)
		case d.K8s != nil:
			c := *d.K8s
			c.Logger = logger
			v, err = k8s.New(c)
		}
		if err != nil {
			return nil, fmt.Errorf("discovery.%s: %w", name, err)
		}
		out[name] = v
	}
	return out, nil
}

// apply switches the gateway to the current configuration.
func (a *app) apply() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	cfg := a.live.Get()
	if err := a.gw.Apply(cfg); err != nil {
		a.lastError = err.Error()
		a.logger.Error("configuration rejected; the previous one stays", slog.Any("error", err))
		return err
	}
	a.applied, a.lastError = cfg, ""
	a.logger.Info("configuration applied", slog.Int("routes", len(cfg.Routes)), slog.Int("clusters", len(cfg.Clusters)))
	return nil
}

// reload reads the configuration and the files it names again.
func (a *app) reload() error {
	if err := a.live.Reload(); err != nil {
		return err
	}
	return a.apply()
}

func (a *app) failed(err error) {
	if errors.Is(err, conf.ErrRestart) {
		a.logger.Warn("configuration change needs a restart", slog.Any("error", err))
		return
	}
	a.mu.Lock()
	a.lastError = err.Error()
	a.mu.Unlock()
	a.logger.Error("configuration not reloaded; the previous one stays", slog.Any("error", err))
}

type adminStatus struct {
	gateway.Status
	ReloadError string `json:"reload_error,omitempty"`
}

func (a *app) admin(service *srv.App, metrics http.Handler, allowRemote bool) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /livez", srv.LiveHandler())
	mux.Handle("GET /readyz", service.ReadyHandler())
	mux.Handle("GET /metrics", metrics)
	private := func(pattern string, h http.HandlerFunc) {
		var handler http.Handler = h
		if !allowRemote {
			handler = loopbackOnly(handler)
		}
		mux.Handle(pattern, handler)
	}
	private("GET /status", func(w http.ResponseWriter, _ *http.Request) {
		a.mu.Lock()
		status := adminStatus{Status: a.gw.Status(), ReloadError: a.lastError}
		a.mu.Unlock()
		data, err := json.Marshal(status)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(append(data, '\n'))
	})
	private("GET /config", func(w http.ResponseWriter, _ *http.Request) {
		a.mu.Lock()
		cfg := a.applied
		a.mu.Unlock()
		data, err := cfg.Redacted()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/yaml")
		_, _ = w.Write(data)
	})
	private("POST /reload", func(w http.ResponseWriter, _ *http.Request) {
		if err := a.reload(); err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		_, _ = io.WriteString(w, "reloaded\n")
	})
	if a.writeToken != "" {
		private("PUT /config", a.replaceConfig)
	}
	// A web page must not reach the admin address through a browser on this
	// machine.
	return http.NewCrossOriginProtection().Handler(mux)
}

// loopbackOnly admits peers on the loopback interface that also name it, which
// defeats DNS rebinding.
func loopbackOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = strings.Trim(r.Host, "[]")
		}
		peer, err := netip.ParseAddrPort(r.RemoteAddr)
		ip, ipErr := netip.ParseAddr(host)
		if err != nil || !peer.Addr().Unmap().IsLoopback() || host != "localhost" && (ipErr != nil || !ip.IsLoopback()) {
			http.Error(w, "forbidden: available on the loopback interface only", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
