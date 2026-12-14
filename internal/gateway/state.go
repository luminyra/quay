package gateway

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/luminyra/glot"
	"github.com/luminyra/lane"
	"github.com/luminyra/mint"
	"github.com/luminyra/quay/internal/config"
	"github.com/luminyra/resil"
)

// state is what one applied configuration uses. Its members are shared with
// its predecessor where their settings did not change.
type state struct {
	generation  int
	appliedAt   time.Time
	lane        lane.Config
	routes      map[string]*routePlan
	providers   map[string]*provider
	nonces      map[string]nonceCache
	limiters    map[string]any
	upstream    map[string]*upstreamTLS // by lane cluster name
	transcoders map[string]*transcoder  // by route name
	messages    *glot.Bundle
	conns       map[string]*sharedConn // by route name
}

type routePlan struct {
	route      config.Route
	providers  []*provider
	global     *resil.Limiter
	perIP      *resil.KeyedLimiter
	perSubject *resil.KeyedLimiter
	bulkhead   *resil.Bulkhead
	transcoder *transcoder
}

// upstreamTLS is the client TLS of a cluster, with the watchers that reload
// its files.
type upstreamTLS struct {
	config  *tls.Config
	run     []func(context.Context) error
	reload  []func() error
	started bool
	cancel  context.CancelFunc
}

const defaultMaxKeys = 100_000

func (g *Gateway) build(cfg *config.Config, old *state) (_ *state, err error) {
	if old == nil {
		old = &state{}
	}
	s := &state{
		generation:  old.generation + 1,
		appliedAt:   time.Now(),
		routes:      map[string]*routePlan{},
		providers:   map[string]*provider{},
		nonces:      map[string]nonceCache{},
		limiters:    map[string]any{},
		upstream:    map[string]*upstreamTLS{},
		transcoders: map[string]*transcoder{},
		conns:       map[string]*sharedConn{},
	}
	defer func() {
		if err != nil {
			g.discard(s, old)
		}
	}()

	if s.messages, err = g.loadMessages(cfg.I18n); err != nil {
		return nil, fmt.Errorf("i18n: %w", err)
	}
	for i, p := range cfg.Auth.Providers {
		built, err := g.buildProvider(p, old, s)
		if err != nil {
			return nil, fmt.Errorf("auth.providers[%d]: %w", i, err)
		}
		s.providers[p.Name] = built
	}

	s.lane = cfg.Lane()
	renamed := map[string]string{}
	for i, c := range cfg.Clusters {
		t := c.UpstreamTLS
		if t == nil {
			continue
		}
		name := c.Name + "@" + fingerprint(*t, c.ServerName)
		renamed[c.Name] = name
		s.lane.Clusters[i].Name = name
		if u := old.upstream[name]; u != nil {
			s.upstream[name] = u
			continue
		}
		u, err := g.buildUpstreamTLS(*t, c.ServerName)
		if err != nil {
			return nil, fmt.Errorf("clusters[%d].upstream_tls: %w", i, err)
		}
		s.upstream[name] = u
	}
	rename := func(name string) string {
		if n, ok := renamed[name]; ok {
			return n
		}
		return name
	}

	var internal []lane.Route
	for i := range s.lane.Routes {
		r := &s.lane.Routes[i]
		if r.Cluster != "" {
			r.Cluster = rename(r.Cluster)
		}
		r.Split = slices.Clone(r.Split)
		for j := range r.Split {
			r.Split[j].Cluster = rename(r.Split[j].Cluster)
		}
		plan, err := g.buildRoute(cfg.Routes[i], old, s)
		if err != nil {
			return nil, fmt.Errorf("routes[%d]: %w", i, err)
		}
		s.routes[r.Name] = plan
		if plan.transcoder != nil {
			internal = append(internal, internalRoute(*r))
		}
	}
	s.lane.Routes = append(s.lane.Routes, internal...)
	return s, nil
}

func (g *Gateway) buildRoute(r config.Route, old, s *state) (*routePlan, error) {
	plan := &routePlan{route: r}
	if a := r.Plugins.Auth; !a.Public {
		for _, name := range a.Providers {
			plan.providers = append(plan.providers, s.providers[name])
		}
	}
	// Limiters are keyed by route, kind and settings, so that a reload keeps
	// the buckets of rules it does not change.
	limiter := func(kind string, l *config.Limit) (*resil.KeyedLimiter, error) {
		if l == nil {
			return nil, nil
		}
		key := r.Name + "/" + kind + "/" + fingerprint(*l)
		if v, ok := old.limiters[key].(*resil.KeyedLimiter); ok {
			s.limiters[key] = v
			return v, nil
		}
		maxKeys := l.MaxKeys
		if maxKeys == 0 {
			maxKeys = defaultMaxKeys
		}
		v, err := resil.NewKeyedLimiter(l.Resil(), maxKeys)
		s.limiters[key] = v
		return v, err
	}
	var err error
	if rl := r.Plugins.RateLimit; rl != nil {
		if l := rl.Global; l != nil {
			key := r.Name + "/global/" + fingerprint(*l)
			v, ok := old.limiters[key].(*resil.Limiter)
			if !ok {
				if v, err = resil.NewLimiter(l.Resil()); err != nil {
					return nil, err
				}
			}
			plan.global, s.limiters[key] = v, v
		}
		if plan.perIP, err = limiter("ip", rl.PerIP); err != nil {
			return nil, err
		}
		if plan.perSubject, err = limiter("subject", rl.PerSubject); err != nil {
			return nil, err
		}
	}
	if n := r.Plugins.MaxConcurrency; n > 0 {
		key := r.Name + "/bulkhead/" + fingerprint(n)
		v, ok := old.limiters[key].(*resil.Bulkhead)
		if !ok {
			if v, err = resil.NewBulkhead(resil.BulkheadConfig{MaxConcurrent: n}); err != nil {
				return nil, err
			}
		}
		plan.bulkhead, s.limiters[key] = v, v
	}
	if r.Transcode != nil {
		if plan.transcoder, err = g.buildTranscoder(r, plan, old, s); err != nil {
			return nil, fmt.Errorf("transcode: %w", err)
		}
		s.transcoders[r.Name] = plan.transcoder
	}
	return plan, nil
}

func (g *Gateway) buildUpstreamTLS(t config.UpstreamTLS, serverName string) (*upstreamTLS, error) {
	u := &upstreamTLS{}
	opts := mint.ClientOptions{ServerName: serverName}
	if t.CAFile != "" {
		roots, err := mint.NewBundle(mint.BundleConfig{File: t.CAFile, Logger: g.logger})
		if err != nil {
			return nil, err
		}
		opts.RootCAs = roots
		u.run = append(u.run, roots.Run)
		u.reload = append(u.reload, roots.Reload)
	}
	if t.CertFile != "" {
		store, err := mint.New(mint.Config{CertFile: t.CertFile, KeyFile: t.KeyFile, Logger: g.logger})
		if err != nil {
			return nil, err
		}
		opts.Certificates = store
		u.run = append(u.run, store.Run)
		u.reload = append(u.reload, store.Reload)
	}
	var err error
	u.config, err = mint.ClientTLS(opts)
	return u, err
}

// discard releases what s holds and keep does not.
func (g *Gateway) discard(s, keep *state) {
	for name, t := range s.transcoders {
		if keep == nil || keep.transcoders[name] != t {
			t.stop()
		}
	}
	for name, c := range s.conns {
		if keep == nil || keep.conns[name] != c {
			c.retire()
		}
	}
}

// commit starts what is new in next and stops what only old used.
func (g *Gateway) commit(next, old *state) {
	g.current.Store(next)
	for _, u := range next.upstream {
		if u.started {
			for _, reload := range u.reload {
				if err := reload(); err != nil {
					g.logger.Warn("quay: upstream certificates not reloaded", slog.Any("error", err))
				}
			}
			continue
		}
		ctx, cancel := context.WithCancel(g.ctx)
		u.started, u.cancel = true, cancel
		for _, run := range u.run {
			g.wg.Go(func() { _ = run(ctx) })
		}
	}
	var fresh []*transcoder
	for _, t := range next.transcoders {
		if t.started {
			t.refreshNow()
			continue
		}
		g.startTranscoder(t)
		fresh = append(fresh, t)
	}
	if old != nil {
		for name, u := range old.upstream {
			if next.upstream[name] == nil {
				u.cancel()
			}
		}
		for name, t := range old.transcoders {
			if next.transcoders[name] != t {
				t.stop()
			}
		}
		for name, c := range old.conns {
			if next.conns[name] != c {
				c.retire()
			}
		}
	}
	g.awaitDescriptors(fresh)
}

func (g *Gateway) awaitDescriptors(fresh []*transcoder) {
	wait := g.opts.Wait
	if wait == 0 {
		wait = defaultWait
	}
	if wait < 0 {
		return
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for _, t := range fresh {
		select {
		case <-t.first:
		case <-timer.C:
			return
		}
	}
}

// Check reports whether the files that cfg refers to load, without serving
// or contacting anything.
func Check(cfg *config.Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	g := New(Options{Logger: slog.New(slog.DiscardHandler), Wait: -1})
	defer g.Close()
	s, err := g.build(cfg, nil)
	if err != nil {
		return err
	}
	g.discard(s, nil)
	var errs []error
	for i, l := range cfg.Listeners {
		if l.TLS == nil {
			continue
		}
		if _, _, err := ServerTLS(*l.TLS, g.logger); err != nil {
			errs = append(errs, fmt.Errorf("listeners[%d].tls: %w", i, err))
		}
	}
	return errors.Join(errs...)
}

// ServerTLS returns the TLS configuration of a listener and the watchers that
// reload its files.
func ServerTLS(t config.TLS, logger *slog.Logger) (*tls.Config, []func(context.Context) error, error) {
	certs := t.Config
	certs.Logger = logger
	store, err := mint.New(certs)
	if err != nil {
		return nil, nil, err
	}
	run := []func(context.Context) error{store.Run}
	opts := mint.ServerOptions{Certificates: store, OptionalClientCert: t.ClientAuth == "optional"}
	if t.MinVersion == "1.3" {
		opts.Base = &tls.Config{MinVersion: tls.VersionTLS13}
	}
	if t.ClientCAFile != "" {
		cas, err := mint.NewBundle(mint.BundleConfig{File: t.ClientCAFile, Logger: logger})
		if err != nil {
			return nil, nil, err
		}
		opts.ClientCAs = cas
		run = append(run, cas.Run)
	}
	cfg, err := mint.ServerTLS(opts)
	return cfg, run, err
}
