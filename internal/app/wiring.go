package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"syscall"
	"time"

	"github.com/luminyra/conf"
	"github.com/luminyra/disc"
	"github.com/luminyra/ioc"
	"github.com/luminyra/obs/otelresil"
	"github.com/luminyra/obs/telemetry"
	"github.com/luminyra/quay/internal/config"
	"github.com/luminyra/quay/internal/gateway"
	"github.com/luminyra/resil"
	"github.com/luminyra/sl"
	"github.com/luminyra/srv"
)

// wiring is what Run hands the container: the parts that exist before it.
type wiring struct {
	options Options
	live    *conf.Live[config.Config]
	// base is the logger before telemetry wraps it: the telemetry reports
	// failed exports to it, so that they are not exported in turn.
	base    *slog.Logger
	path    string // of the configuration file, if any
	hup     <-chan os.Signal
	control *controlClient
}

// startup is the configuration quay started with. The sections tagged
// reload:"restart" are read from it; the gateway reads the rest from live.
type startup struct{ *config.Config }

// ioc calls only one lifecycle method. Drain transcoders and always
// close the proxy so discovery watches and connections stop as well.
type ownedGateway struct{ gateway *gateway.Gateway }

func (g ownedGateway) Close(ctx context.Context) error {
	return errors.Join(g.gateway.Shutdown(ctx), g.gateway.Close())
}

type discoverers map[string]disc.Discoverer

// shedder rejects requests while the process is short of CPU.
type shedder struct{ *resil.Shedder }

func (s shedder) Close() error { s.Shedder.Close(); return nil }

// sharedStore holds the counters of shared rate limits.
type sharedStore struct {
	resil.CounterStore
	close func()
}

func (s *sharedStore) Close() error { s.close(); return nil }

// register provides quay's parts. The container builds them as the Service
// needs them and closes them in reverse: the gateway before the stores and
// the telemetry it reports to.
func register(c *ioc.Container, w wiring) {
	c.Supply(w)
	c.Supply(w.live)
	c.Supply(startup{w.live.Get()})
	c.Provide(func(c *ioc.Container) (*telemetry.Instruments, error) {
		cfg := c.Need[startup]()
		tc := cfg.Telemetry
		// The admin address serves /metrics.
		tc.Prometheus = tc.Prometheus || !cfg.Admin.Disabled
		ins, err := telemetry.Setup(context.Background(), tc,
			telemetry.WithService("quay", c.Need[wiring]().options.Version), telemetry.WithErrorLogger(c.Need[wiring]().base))
		if err != nil {
			return nil, fmt.Errorf("telemetry: %w", err)
		}
		return ins, nil
	})
	// With telemetry.otlp_logs, records also go to the collector.
	c.Provide(func(c *ioc.Container) (*slog.Logger, error) {
		logger := slog.New(c.Need[*telemetry.Instruments]().LogHandler(c.Need[wiring]().base.Handler()))
		slog.SetDefault(logger)
		return logger, nil
	})
	c.Provide(func(c *ioc.Container) (discoverers, error) {
		d, err := Discoverers(c.Need[startup]().Discovery, c.Need[*slog.Logger]())
		if err != nil {
			return nil, srv.UsageError(err)
		}
		return d, nil
	})
	c.Provide(func(c *ioc.Container) (shedder, error) {
		s, err := otelresil.New(c.Need[*telemetry.Instruments]()).NewShedder("load_shedding",
			resil.ShedderConfig{Threshold: c.Need[startup]().LoadShedding.CPUThreshold})
		if err != nil {
			return shedder{}, srv.UsageError(err)
		}
		return shedder{s}, nil
	})
	c.Provide(func(c *ioc.Container) (*sharedStore, error) {
		store, closeStore, err := counters(context.Background(), c.Need[startup]().SharedStore, c.Need[*slog.Logger]())
		if err != nil {
			return nil, err
		}
		return &sharedStore{store, closeStore}, nil
	})
	c.Provide(func(c *ioc.Container) (ownedGateway, error) {
		cfg := c.Need[startup]()
		opts := gateway.Options{
			Discoverers: c.Need[discoverers](),
			Telemetry:   c.Need[*telemetry.Instruments](),
			Trace:       cfg.Telemetry.Endpoint != "",
			Logger:      c.Need[*slog.Logger](),
		}
		for _, s := range cfg.TrustedProxies {
			p, _ := config.ParsePrefix(s) // validated
			opts.TrustedProxies = append(opts.TrustedProxies, p)
		}
		if cfg.LoadShedding != nil {
			opts.Shedder = c.Need[shedder]().Shedder
		}
		if cfg.SharedStore != nil {
			opts.Counters = c.Need[*sharedStore]().CounterStore
		}
		return ownedGateway{gateway.New(opts)}, nil
	})
	c.Provide(func(c *ioc.Container) (*app, error) {
		w, live := c.Need[wiring](), c.Need[*conf.Live[config.Config]]()
		a := &app{
			live: live, gw: c.Need[ownedGateway]().gateway, logger: c.Need[*slog.Logger](),
			writeToken: c.Need[startup]().Admin.WriteToken, path: w.path, control: w.control,
		}
		if err := a.apply(); err != nil {
			return nil, srv.UsageError(err)
		}
		live.OnChange(func(_, _ *config.Config) { _ = a.apply() })
		live.OnError(a.failed)
		return a, nil
	})
	c.Provide(newService)
}

// Service is the assembled quay process: the listeners, the admin address,
// the certificate watchers, configuration reloads and binary upgrades, run by
// srv.
type Service struct {
	lifecycle *srv.App
}

// Run serves until ctx ends, then shuts down gracefully.
func (s *Service) Run(ctx context.Context) error { return s.lifecycle.Run(ctx) }

func newService(c *ioc.Container) (*Service, error) {
	cfg, w, logger := c.Need[startup](), c.Need[wiring](), c.Need[*slog.Logger]()
	a := c.Need[*app]()
	life := cfg.Lifecycle
	life.Logger = logger
	life.WithdrawTimeout = cfg.WithdrawTimeout()
	service, err := srv.New(life)
	if err != nil {
		return nil, srv.UsageError(err)
	}

	announcer, err := newRegistration(cfg.Config, w, logger)
	if err != nil {
		return nil, srv.UsageError(fmt.Errorf("registration: %w", err))
	}

	var binder srv.Binder = srv.ListenConfig{}
	if u := cfg.Upgrade; u.Enabled {
		upgrader, err := srv.NewUpgrader(srv.UpgradeConfig{
			Signal: syscall.SIGUSR2, PIDFile: u.PIDFile, ReadyTimeout: u.ReadyTimeout, Logger: logger,
		})
		if err != nil {
			return nil, err
		}
		binder = upgrader
		if announcer != nil {
			// Half the time that the old process allows for all of it.
			patience := cmp.Or(u.ReadyTimeout, time.Minute) / 2
			service.Add(srv.Serve("upgrader", handover{upgrader, announcer.attempted, patience}))
		} else {
			service.Add(srv.Serve("upgrader", upgrader))
		}
	}

	servers := map[string]interface{ Addr() net.Addr }{}
	var workers []srv.Component
	if !cfg.Admin.Disabled {
		admin := &http.Server{
			Handler:           a.admin(service, c.Need[*telemetry.Instruments]().PrometheusHandler(), cfg.Admin.AllowRemote),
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
			Level:           newRefusals(cfg.AccessLog.RefusedPerSecond, logger).level,
		})(handler)
	}
	var public []srv.Component
	for _, l := range cfg.Listeners {
		if l.TCP != nil {
			server, run, err := a.newTCPServer(l, binder, cfg.AccessLog.Disabled)
			if err != nil {
				return nil, srv.UsageError(fmt.Errorf("listener %s: %w", l.Name, err))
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
			return nil, srv.UsageError(fmt.Errorf("listener %s: %w", l.Name, err))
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
	if ctl := w.control; ctl != nil {
		workers = append(workers, srv.Worker("control-report", ctl.reporter))
		for i, fn := range ctl.runs {
			workers = append(workers, srv.Worker(fmt.Sprintf("control-certificates-%d", i), fn))
		}
	}
	service.Add(workers...)
	service.Add(
		srv.Worker("config", a.live.Run),
		srv.Worker("sighup", func(ctx context.Context) error {
			for {
				select {
				case <-ctx.Done():
					return nil
				case <-w.hup:
					_ = a.reload()
				}
			}
		}),
	)
	if announcer != nil {
		// After the listeners, so that it leaves Consul before they close.
		service.Add(srv.Serve("announce", announcer))
	}
	if started := w.options.Started; started != nil {
		service.Add(srv.Hook("started", func(context.Context) error {
			addrs := map[string]net.Addr{}
			for name, s := range servers {
				addrs[name] = s.Addr()
			}
			started(addrs)
			return nil
		}, nil))
	}
	for name, s := range servers {
		service.Add(srv.Hook("log-"+name, func(context.Context) error {
			logger.Info("listening", slog.String("listener", name), slog.String("address", s.Addr().String()))
			return nil
		}, nil))
	}
	return &Service{lifecycle: service}, nil
}
