package control

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/luminyra/cask"
	"github.com/luminyra/cask/postgres"
	"github.com/luminyra/conf"
	"github.com/luminyra/disc/consul"
	"github.com/luminyra/obs/telemetry"
	"github.com/luminyra/quay/internal/config"
	"github.com/luminyra/quay/internal/control/migrations"
	"github.com/luminyra/quay/internal/gateway"
	"github.com/luminyra/sl"
	"github.com/luminyra/srv"
)

// Options are the parts of Run that a test or a main function chooses.
type Options struct {
	Version string
	// Log receives the log; nil means standard error.
	Log io.Writer
	// Lookup reads the environment; nil means os.LookupEnv.
	Lookup func(string) (string, bool)
	// Started, when set, is called with the bound address once the API
	// accepts.
	Started func(net.Addr)
}

// Program returns how the control plane loads its configuration: the file
// that -config or QUAY_CONTROL_CONFIG names, then QUAY_CONTROL_ variables.
func Program(lookup func(string) (string, bool)) conf.Program {
	return conf.Program{Name: "quay-control", Decode: config.Decode, Keys: "toml", Env: true, Lookup: lookup}
}

// Run serves the control plane until ctx ends. args are the arguments after
// "quay control".
func Run(ctx context.Context, args []string, o Options) error {
	out := cmp.Or[io.Writer](o.Log, os.Stderr)
	program := Program(o.Lookup)
	program.Output = out
	cfg, err := program.Load[Config](args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return srv.UsageError(err)
	}
	base := sl.New(out, cfg.Log, telemetry.LogMiddleware())
	// The API's address serves /metrics.
	cfg.Telemetry.Prometheus = true
	ins, err := telemetry.Setup(ctx, cfg.Telemetry, telemetry.WithService("quay-control", o.Version), telemetry.WithErrorLogger(base))
	if err != nil {
		return fmt.Errorf("telemetry: %w", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = ins.Shutdown(ctx)
	}()
	logger := slog.New(ins.LogHandler(base.Handler()))
	slog.SetDefault(logger)

	db, err := cask.Open(postgres.Driver, cfg.Database, cask.Config{Dialect: cask.Postgres})
	if err != nil {
		return srv.UsageError(fmt.Errorf("database: %w", err))
	}
	defer db.Close()
	store := NewStore(db)
	server, err := NewServer(cfg, store, logger, ins)
	if err != nil {
		return srv.UsageError(err)
	}
	_, announcer, err := consul.Join(cfg.Discovery, "quay-control", map[string]string{"protocol": "http"}, logger)
	if err != nil {
		return srv.UsageError(fmt.Errorf("discovery: %w", err))
	}

	life := cfg.Lifecycle
	life.Logger = logger
	if announcer != nil && life.WithdrawTimeout == 0 {
		life.WithdrawTimeout = cmp.Or(cfg.Discovery.Announce.Timeout, 5*time.Second)
	}
	lifecycle, err := srv.New(life)
	if err != nil {
		return srv.UsageError(err)
	}
	lifecycle.Check("postgres", db.Ping)

	mux := http.NewServeMux()
	mux.Handle("GET /livez", srv.LiveHandler())
	mux.Handle("GET /readyz", lifecycle.ReadyHandler())
	mux.Handle("GET /metrics", ins.PrometheusHandler())
	mux.Handle("/v1/", ins.HTTP(server.Handler()))
	hs := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelDebug),
	}
	lifecycle.Add(srv.Hook("migrations", func(ctx context.Context) error { return db.Migrate(ctx, migrations.FS) }, nil))
	if t := cfg.HTTP.TLS; t != nil {
		tlsConfig, watchers, err := gateway.ServerTLS(*t, logger)
		if err != nil {
			return srv.UsageError(fmt.Errorf("http.tls: %w", err))
		}
		hs.TLSConfig = tlsConfig
		for i, w := range watchers {
			lifecycle.Add(srv.Worker(fmt.Sprintf("certificates-%d", i), w))
		}
	}
	endpoint := srv.HTTP(cfg.HTTP.Address, hs)
	for name, w := range server.Workers() {
		lifecycle.Add(srv.Worker(name, w))
	}
	lifecycle.Add(srv.Serve("http", endpoint))
	if announcer != nil {
		lifecycle.Add(srv.Serve("announce", announcer))
	}
	lifecycle.Add(srv.Hook("started", func(context.Context) error {
		addr := endpoint.Addr()
		logger.Info("serving the control plane", slog.String("address", addr.String()))
		if o.Started != nil {
			o.Started(addr)
		}
		return nil
	}, nil))
	return lifecycle.Run(ctx)
}
