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
	"github.com/luminyra/ioc"
	"github.com/luminyra/obs/telemetry"
	"github.com/luminyra/quay/internal/config"
	"github.com/luminyra/quay/internal/gateway"
	"github.com/luminyra/quay/internal/release"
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

// Sources are where quay's configuration comes from.
type Sources struct {
	Program  conf.Program
	Triggers []conf.Trigger
	control  *controlClient
}

// Load returns how quay loads its configuration for the command-line
// arguments args: from a control plane when the file's control section or
// QUAY_CONTROL_URL names one, or from a Consul key when QUAY_CONSUL_KEY is
// set; then from the file that -config names, then the environment. Offline,
// a control plane is not asked, and its revision comes from the cache, if
// any, as quay check needs.
func Load(args []string, lookup func(string) (string, bool), version string, offline bool) (Sources, error) {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	program := conf.Program{Name: "quay", Decode: config.Decode, Keys: "toml", Env: true, Lookup: lookup}
	ctl, err := bootstrap(args, lookup)
	if err != nil {
		return Sources{}, err
	}
	if ctl.Enabled() {
		if key, _ := lookup("QUAY_CONSUL_KEY"); key != "" {
			return Sources{}, errors.New("control.url and QUAY_CONSUL_KEY both supply the routes; choose one")
		}
		client, err := newControlClient(ctl, version, lookup)
		if err != nil {
			return Sources{}, err
		}
		client.offline, client.file = offline, configPath(args, lookup)
		program.Decode = withoutManaged(config.Decode)
		program.Sources = []conf.Source{client.source}
		triggers := []conf.Trigger{client.follow}
		if client.file != "" {
			triggers = append(triggers, client.fileChanged)
		}
		return Sources{Program: program, Triggers: triggers, control: client}, nil
	}
	program, triggers := consul.WithKVFromEnv(program)
	return Sources{Program: program, Triggers: triggers}, nil
}

// app holds what the admin address and reloads share.
type app struct {
	live   *conf.Live[config.Config]
	gw     *gateway.Gateway
	logger *slog.Logger

	path       string // of the configuration file, if any
	control    *controlClient
	writeToken string
	writing    sync.Mutex // serializes PUT /config

	mu        sync.Mutex // serializes reloads
	applied   *config.Config
	changes   changes
	ports     *listeners
	level     *slog.LevelVar
	preview   func([]byte) (config.Config, error)
	lastError string
	applies   uint64 // counts apply calls
	applyErr  error  // of the last apply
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
	sources, err := Load(args, o.Lookup, o.Version, false)
	if err != nil {
		return srv.UsageError(err)
	}
	program := sources.Program
	program.Output = out
	live, err := program.Watch[config.Config](args, sources.Triggers...)
	if ctl := sources.control; err != nil && ctl != nil && !errors.Is(err, flag.ErrHelp) && ctl.fallBack(err) {
		first := err
		if live, err = program.Watch[config.Config](args, sources.Triggers...); err != nil {
			// Said, not wrapped, as conf would report it as another problem.
			err = fmt.Errorf("%w; and the last good revision does not load either: %v", first, err)
		}
	}
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return srv.UsageError(err)
	}
	level := new(slog.LevelVar)
	logConfig := live.Get().Log
	level.Set(logConfig.Level)
	logConfig.Level = -128
	logger := slog.New(levelHandler{sl.New(out, logConfig, telemetry.LogMiddleware()).Handler(), level})
	slog.SetDefault(logger)
	if sources.control != nil {
		sources.control.setLogger(logger)
	}

	c := ioc.New()
	register(c, wiring{
		level: level, preview: func(body []byte) (config.Config, error) {
			p := program
			if sources.control != nil {
				p.Sources = []conf.Source{sources.control.preview}
			}
			decode := conf.Expand(p.Decode, p.Lookup)
			p.Sources = append(p.Sources[:len(p.Sources):len(p.Sources)], func(v any) error { return decode(body, v) })
			return p.Load[config.Config](append(args[:len(args):len(args)], "-config="))
		},
		options: o, live: live, base: logger, path: configPath(args, o.Lookup), hup: hup, control: sources.control,
	})
	defer func() {
		// What fails to close is reported, as before quay ran on a
		// container, without failing the run.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := c.Close(ctx); err != nil {
			logger.Warn("not every resource closed cleanly", slog.Any("error", err))
		}
	}()
	s, err := c.Resolve[*Service]()
	if err != nil {
		return err
	}
	return s.Run(ctx)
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
		ConnContext:       gateway.ConnContext,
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
	a.applies++
	cfg, diff := plan(a.applied, a.live.Get())
	a.applyErr = a.activate(cfg)
	if err := a.applyErr; err != nil {
		a.lastError = err.Error()
		a.logger.Error("configuration rejected; the previous one stays", slog.Any("error", err))
		if a.control != nil {
			a.control.refused(controlPosition(cfg), err)
		}
		return err
	}
	if a.level != nil {
		a.level.Set(cfg.Log.Level)
	}
	if len(diff.Restart) > 0 {
		a.logger.Warn("configuration change needs a restart", slog.Any("fields", diff.Restart))
	}
	a.changes = diff
	a.applied, a.lastError = cfg, ""
	if a.control != nil {
		a.control.applied(controlPosition(cfg))
	}
	a.logger.Info("configuration applied", slog.Int("routes", len(cfg.Routes)), slog.Int("clusters", len(cfg.Clusters)))
	return nil
}

// controlPosition is the published revision that cfg has.
func controlPosition(cfg *config.Config) release.Position {
	return release.Position{Epoch: cfg.ControlEpoch, Revision: cfg.ControlRevision}
}

// reload reads the configuration and the files it names again. It tries a
// published revision that was refused once more, which the files may have been
// the reason for; one that still fails does not keep the rest from applying
// to the last good one.
func (a *app) reload() error {
	if a.control == nil {
		return a.reloadOnce()
	}
	a.control.follower.Retry()
	err := a.reloadOnce()
	if err != nil && a.control.follower.CanFallBack() {
		return a.reloadOnce()
	}
	return err
}

// reloadOnce leaves a changed configuration to the OnChange function of live,
// and applies an unchanged one here, so that the files it names are read
// again.
func (a *app) reloadOnce() error {
	a.mu.Lock()
	before := a.applies
	a.mu.Unlock()
	if err := a.live.Reload(); err != nil {
		return err
	}
	a.mu.Lock()
	applied, err := a.applies != before, a.applyErr
	a.mu.Unlock()
	if applied {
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
	if a.control != nil {
		a.control.refused(release.Position{}, err)
	}
}

type adminStatus struct {
	gateway.Status
	changes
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
		status := adminStatus{changes: a.changes, Status: a.gw.Status(), ReloadError: a.lastError}
		a.mu.Unlock()
		if a.control != nil && status.ReloadError == "" {
			// The last good revision runs, and applied without an error.
			status.ReloadError = a.control.rejection()
		}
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
		w.Header().Set("Content-Type", "application/toml")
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
		private("POST /config/preview", a.replaceConfig)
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
