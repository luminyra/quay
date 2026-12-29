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
	"github.com/luminyra/trans"
	"golang.org/x/crypto/acme"
	"golang.org/x/crypto/acme/autocert"
)

// state is what one applied configuration uses. Its members are shared with
// its predecessor where their settings did not change.
type state struct {
	network     *network
	renamed     map[string]string // lane's names of clusters with upstream TLS
	generation  int
	appliedAt   time.Time
	lane        lane.Config
	routes      map[string]*routePlan
	providers   map[string]*provider
	clients     map[string]*clientPolicy
	nonces      map[string]nonceCache
	shared      map[string]any          // what policies keep, such as buckets
	upstream    map[string]*upstreamTLS // by lane cluster name
	transcoders map[string]*transcoder  // by route name
	messages    *glot.Bundle
	identity    *identityWriter
	entry       trans.Middleware // of limits; nil without them
	steered     bool             // some route has canary rules or split_by.identity
}

type routePlan struct {
	policies   []trans.Middleware // outermost first
	transcoder *transcoder
	identity   *identityWriter
	public     bool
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

func (g *Gateway) build(cfg *config.Config, old *state) (_ *state, err error) {
	if old == nil {
		old = &state{}
	}
	s := &state{
		generation:  old.generation + 1,
		appliedAt:   time.Now(),
		routes:      map[string]*routePlan{},
		providers:   map[string]*provider{},
		clients:     map[string]*clientPolicy{},
		nonces:      map[string]nonceCache{},
		shared:      map[string]any{},
		upstream:    map[string]*upstreamTLS{},
		transcoders: map[string]*transcoder{},
	}
	defer func() {
		if err != nil {
			g.discard(s, old)
		}
	}()

	if s.messages, err = g.loadMessages(cfg.I18n); err != nil {
		return nil, fmt.Errorf("i18n: %w", err)
	}
	if s.identity, err = newIdentityWriter(cfg.Auth.Identity); err != nil {
		return nil, err // names its field
	}
	for i, p := range cfg.Auth.Providers {
		built, err := g.buildProvider(p, old, s)
		if err != nil {
			return nil, fmt.Errorf("auth.providers[%d]: %w", i, err)
		}
		s.providers[p.Name] = built
	}
	for _, c := range cfg.ClientPolicies {
		s.clients[c.Name] = newClientPolicy(c)
	}

	if s.entry, err = g.buildEntry(cfg.Limits, old, s); err != nil {
		return nil, fmt.Errorf("limits: %w", err)
	}

	s.lane = cfg.Lane()
	renamed := map[string]string{}
	s.renamed = renamed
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
		s.steered = s.steered || cfg.Routes[i].Steered()
		if plan.transcoder != nil {
			internal = append(internal, internalRoute(*r))
		}
	}
	s.lane.Routes = append(s.lane.Routes, internal...)
	return s, nil
}

func (g *Gateway) buildRoute(r config.Route, old, s *state) (*routePlan, error) {
	b := &routeBuild{route: r, old: old, s: s}
	if a := r.Plugins.Auth; !a.Public {
		for _, name := range a.Providers {
			b.providers = append(b.providers, s.providers[name])
		}
	}
	plan := &routePlan{identity: s.identity, public: r.Plugins.Auth.Public}
	for _, p := range policies {
		m, err := p.build(g, b)
		if err != nil {
			return nil, fmt.Errorf("plugins.%s: %w", p.name, err)
		}
		if m != nil {
			plan.policies = append(plan.policies, m)
		}
	}
	if r.Transcode != nil {
		var err error
		if plan.transcoder, err = g.buildTranscoder(b); err != nil {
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
}

// commit starts what is new in next and stops what only old used.
func (g *Gateway) commit(next, old *state) {
	g.publish.Lock()
	g.current.Store(next)
	g.publish.Unlock()
	if old != nil && old.network != next.network {
		g.wg.Go(func() {
			old.network.requests.Wait()
			_ = old.network.proxy.Close()
		})
	}
	used := map[string]bool{}
	for _, t := range next.transcoders {
		if t.cfg.DescriptorSet != "" {
			used[t.cfg.DescriptorSet] = true
		}
	}
	g.descriptors.retain(used)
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
	g := New(Options{Logger: slog.New(slog.DiscardHandler), Wait: -1, Counters: resil.NewMemoryCounterStore()})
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
	if t.ACME != nil {
		return acmeTLS(t), nil, nil
	}
	files := t.Config
	files.Logger = logger
	store, err := mint.New(files)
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

// acmeTLS serves certificates that a certificate authority issues when they
// are first asked for, and answers its challenges.
func acmeTLS(t config.TLS) *tls.Config {
	a := t.ACME
	manager := &autocert.Manager{
		Prompt:     autocert.AcceptTOS, // validated: accept_tos
		HostPolicy: autocert.HostWhitelist(a.Domains...),
		Cache:      autocert.DirCache(a.CacheDir),
		Email:      a.Email,
	}
	if a.DirectoryURL != "" {
		manager.Client = &acme.Client{DirectoryURL: a.DirectoryURL}
	}
	cfg := &tls.Config{
		MinVersion:     tls.VersionTLS12,
		GetCertificate: manager.GetCertificate,
		// The challenge is a handshake that asks for this protocol.
		NextProtos: []string{"h2", "http/1.1", acme.ALPNProto},
	}
	if t.MinVersion == "1.3" {
		cfg.MinVersion = tls.VersionTLS13
	}
	return cfg
}
