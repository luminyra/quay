package app

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"reflect"
	"sync"
	"time"

	"github.com/luminyra/quay/internal/config"
	"github.com/luminyra/quay/internal/gateway"
	"github.com/luminyra/srv"
)

// Lifecycle changes are serialized with configuration publication by app.mu.
type listeners struct {
	a           *app
	binder      srv.Binder
	handler     http.Handler
	active      map[string]*port
	done        chan error
	draining    sync.WaitGroup
	drainCtx    context.Context
	cancelDrain context.CancelFunc
	stopped     bool
}
type endpoint interface {
	srv.Endpoint
	Addr() net.Addr
	Close() error
}
type port struct {
	endpoint
	site *liveSite
	cert *liveTLS
	gate chan struct{}
	sni  *sniBinder
}

// Bind before applying the routes. Accept only after the whole candidate succeeds.
type gatedBinder struct {
	srv.Binder
	ready <-chan struct{}
}
type gatedListener struct {
	net.Listener
	closed chan struct{}
	once   sync.Once
	ready  <-chan struct{}
}

func (b gatedBinder) Listen(ctx context.Context, network, address string) (net.Listener, error) {
	l, err := b.Binder.Listen(ctx, network, address)
	if err != nil {
		return nil, err
	}
	return &gatedListener{Listener: l, ready: b.ready, closed: make(chan struct{})}, nil
}
func (l *gatedListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return l.Listener.Close()
}
func (l *gatedListener) Accept() (net.Conn, error) {
	select {
	case <-l.ready:
		return l.Listener.Accept()
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (m *listeners) open(ctx context.Context, cfg *config.Config, l config.Listener) (*port, error) {
	p := &port{gate: make(chan struct{})}
	binder := gatedBinder{m.binder, p.gate}
	attach := func(target **tls.Config, run []func(context.Context) error) {
		if *target != nil {
			p.cert = newLiveTLS(*target, run)
			*target = p.cert.outer()
		}
	}
	if l.TCP != nil {
		s, run, err := m.a.newTCPServer(l, binder, cfg.AccessLog.Disabled)
		if err != nil {
			return nil, srv.UsageError(err)
		}
		attach(&s.tls, run)
		p.endpoint = s
	} else {
		p.site = &liveSite{next: m.handler}
		p.site.update(cfg.ResolveSites(l))
		s, run, err := newServer(l, p.site, m.a.logger)
		if err != nil {
			return nil, srv.UsageError(err)
		}
		attach(&s.TLSConfig, run)
		base := m.a.gw.Context(context.Background())
		s.BaseContext = func(net.Listener) context.Context { return base }
		front := limited(binder, l, m.a.gw.Trusted, m.a.logger)
		if len(l.TLSPassthrough) > 0 {
			routes := make(map[string]*tcpServer, len(l.TLSPassthrough))
			for host, cluster := range l.TLSPassthrough {
				target, _, err := m.a.newTCPServer(config.Listener{Name: l.Name + "/" + host, TCP: &config.TCP{Cluster: cluster}}, nil, cfg.AccessLog.Disabled)
				if err != nil {
					return nil, err
				}
				routes[host] = target
			}
			p.sni = &sniBinder{Binder: front, routes: routes, timeout: s.ReadHeaderTimeout}
			front = p.sni
		}
		p.endpoint = srv.HTTP(l.Address, s).Bind(front)
	}
	if err := p.Start(ctx); err != nil {
		return nil, err
	}
	return p, nil
}
func (m *listeners) Start(ctx context.Context) error {
	m.a.mu.Lock()
	defer m.a.mu.Unlock()
	m.drainCtx, m.cancelDrain = context.WithCancel(context.Background())
	if err := m.switchTo(ctx, m.a.applied, false); err != nil {
		m.cancelDrain()
		return err
	}
	return nil
}
func (a *app) activate(cfg *config.Config) error {
	if a.ports == nil {
		return a.gw.Apply(cfg)
	}
	return a.ports.switchTo(context.Background(), cfg, true)
}
func (m *listeners) switchTo(ctx context.Context, cfg *config.Config, reload bool) (err error) {
	if m.stopped {
		return errors.New("listeners stopping")
	}
	pending := map[string]*port{}
	defer func() {
		if err != nil {
			for _, p := range pending {
				_ = p.Close()
				_ = p.Wait()
			}
		}
	}()
	previous := map[string]*config.TLS{}
	for _, l := range m.a.applied.Listeners {
		previous[l.Name] = l.TLS
	}
	next := map[string]*port{}
	updates := map[*liveTLS]tlsUpdate{}
	for _, l := range cfg.Listeners {
		p := m.active[l.Name]
		if p == nil {
			p, err = m.open(ctx, cfg, l)
			if err != nil {
				return fmt.Errorf("listener %s: %w", l.Name, err)
			}
			pending[l.Name] = p
		} else if p.cert != nil && !reflect.DeepEqual(previous[l.Name], l.TLS) {
			c, watch, e := gateway.ServerTLS(*l.TLS, m.a.logger)
			if e != nil {
				return fmt.Errorf("listener %s: %w", l.Name, e)
			}
			if l.TCP != nil {
				c = forwardTLS(c)
			}
			updates[p.cert] = tlsUpdate{c, watch}
		}
		next[l.Name] = p
	}
	if reload {
		old := m.a.applied
		if !reflect.DeepEqual(old.Discovery, cfg.Discovery) || !reflect.DeepEqual(old.TrustedProxies, cfg.TrustedProxies) {
			sources, e := Discoverers(cfg.Discovery, m.a.logger)
			if e != nil {
				return e
			}
			err = m.a.gw.ApplyNetwork(cfg, sources)
		} else {
			err = m.a.gw.Apply(cfg)
		}
		if err != nil {
			return err
		}
	}
	for c, u := range updates {
		c.replace(u)
	}
	for _, l := range cfg.Listeners {
		if site := next[l.Name].site; site != nil {
			site.update(cfg.ResolveSites(l))
		}
	}
	for name, p := range pending {
		if p.cert != nil {
			p.cert.start()
		}
		close(p.gate)
		m.a.logger.Info("listening", "listener", name, "address", p.Addr().String())
		go func() {
			if err := p.Wait(); err != nil {
				select {
				case m.done <- fmt.Errorf("listener %s: %w", name, err):
				default:
				}
			}
		}()
	}
	for name, p := range m.active {
		if next[name] != nil {
			continue
		}
		if p.cert != nil {
			p.cert.stop()
		}
		m.draining.Go(func() {
			timeout := cfg.Lifecycle.ShutdownTimeout
			if timeout == 0 {
				timeout = 30 * time.Second
			}
			ctx, cancel := context.WithTimeout(m.drainCtx, timeout)
			defer cancel()
			if err := p.Shutdown(ctx); err != nil {
				_ = p.Close()
			}
		})
		_ = p.Wait() // release the address before reporting success
	}
	m.active = next
	return nil
}
func (m *listeners) Wait() error { return <-m.done }
func (m *listeners) Shutdown(ctx context.Context) error {
	m.a.mu.Lock()
	m.stopped = true
	stop := context.AfterFunc(ctx, m.cancelDrain)
	defer stop()
	defer m.cancelDrain()
	ports := m.active
	m.a.mu.Unlock()
	results := make(chan error, len(ports))
	for _, p := range ports {
		go func() {
			if p.cert != nil {
				p.cert.stop()
			}
			results <- p.Shutdown(ctx)
		}()
	}
	var errs []error
	for range ports {
		errs = append(errs, <-results)
	}
	m.draining.Wait()
	select {
	case m.done <- nil:
	default:
	}
	return errors.Join(errs...)
}
func (m *listeners) Close() error {
	m.a.mu.Lock()
	defer m.a.mu.Unlock()
	m.stopped = true
	m.cancelDrain()
	var errs []error
	for _, p := range m.active {
		errs = append(errs, p.Close())
	}
	return errors.Join(errs...)
}
