package app

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/luminyra/srv"
)

// Classify after admission and before HTTP wraps the connection in TLS.
// A slow ClientHello must never block unrelated Accept calls.
type sniBinder struct {
	srv.Binder
	routes   map[string]*tcpServer
	timeout  time.Duration
	listener *sniListener
}

type sniListener struct {
	net.Listener
	ctx    context.Context
	cancel context.CancelFunc
	ready  chan net.Conn
	done   chan struct{}
	err    error
	open   sync.WaitGroup
	abort  context.CancelFunc
}

func (b *sniBinder) Listen(ctx context.Context, network, address string) (net.Listener, error) {
	inner, err := b.Binder.Listen(ctx, network, address)
	if err != nil {
		return nil, err
	}
	lifetime, cancel := context.WithCancel(context.WithoutCancel(ctx))
	l := &sniListener{Listener: inner, ctx: lifetime, cancel: cancel, ready: make(chan net.Conn), done: make(chan struct{})}
	streams, abort := context.WithCancel(context.WithoutCancel(ctx))
	l.abort = abort
	b.listener = l
	for _, target := range b.routes {
		target.ctx = streams
	}
	go l.run(b)
	return l, nil
}

func (l *sniListener) Close() error {
	l.cancel()
	return l.Listener.Close()
}

func (l *sniListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ready:
		return c, nil
	case <-l.done:
		return nil, l.err
	}
}

func (l *sniListener) run(b *sniBinder) {
	defer close(l.done)
	defer l.cancel()
	var delay time.Duration
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			if isTemporary(err) && l.ctx.Err() == nil {
				delay = min(time.Second, max(5*time.Millisecond, delay*2))
				time.Sleep(delay)
				continue
			}
			l.err = err
			return
		}
		delay = 0
		l.open.Go(func() { l.route(c, b) })
	}
}

func (l *sniListener) route(c net.Conn, b *sniBinder) {
	stop := context.AfterFunc(l.ctx, func() { _ = c.Close() })
	defer stop()
	if err := c.SetReadDeadline(time.Now().Add(b.timeout)); err != nil {
		c.Close()
		return
	}
	host, replay, err := peekHello(c)
	if err != nil || c.SetReadDeadline(time.Time{}) != nil {
		c.Close()
		return
	}
	if target := b.routes[host]; target != nil {
		if stop() {
			target.serve(replay)
		}
		return
	}
	select {
	case l.ready <- replay:
	case <-l.ctx.Done():
		c.Close()
	}
}

// Use the standard TLS parser for fragmented records. Never send its alerts
// to the peer. Replay everything it consumed, including any read-ahead.
type helloProbe struct {
	net.Conn
	reader io.Reader
}

func (p helloProbe) Read(dst []byte) (int, error)  { return p.reader.Read(dst) }
func (p helloProbe) Write(src []byte) (int, error) { return len(src), nil }

func peekHello(c net.Conn) (string, net.Conn, error) {
	var buf bytes.Buffer
	probe := helloProbe{c, io.TeeReader(io.LimitReader(c, 128<<10), &buf)}
	var host string
	parsed := errors.New("ClientHello received")
	server := tls.Server(probe, &tls.Config{GetConfigForClient: func(h *tls.ClientHelloInfo) (*tls.Config, error) {
		host = strings.ToLower(h.ServerName)
		return nil, parsed
	}})
	if err := server.Handshake(); err == nil {
		return "", nil, errors.New("unexpected TLS probe success")
	} else if !errors.Is(err, parsed) {
		return "", nil, err
	}
	return host, &replayConn{Conn: c, prefix: &buf}, nil
}

type replayConn struct {
	net.Conn
	prefix *bytes.Buffer
}

func (c *replayConn) Read(p []byte) (int, error) {
	if c.prefix != nil {
		n, err := c.prefix.Read(p)
		if c.prefix.Len() == 0 {
			c.prefix = nil
		}
		return n, err
	}
	return c.Conn.Read(p)
}
func (c *replayConn) CloseWrite() error {
	if w, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return w.CloseWrite()
	}
	return net.ErrClosed
}
func (c *replayConn) Linger(t time.Time) {
	if v, ok := c.Conn.(interface{ Linger(time.Time) }); ok {
		v.Linger(t)
	}
}
func (c *replayConn) BrokenOff() {
	if v, ok := c.Conn.(interface{ BrokenOff() }); ok {
		v.BrokenOff()
	}
}

// Stop accepting and probing immediately. Established passthrough streams
// share the HTTP listener's shutdown budget.
func (p *port) Shutdown(ctx context.Context) error {
	if p.sni == nil {
		return p.endpoint.Shutdown(ctx)
	}
	l := p.sni.listener
	stop := context.AfterFunc(ctx, l.abort)
	defer stop()
	defer l.abort()
	err := p.endpoint.Shutdown(ctx)
	<-l.done
	l.open.Wait()
	return errors.Join(err, ctx.Err())
}

func (p *port) Close() error {
	if p.sni != nil {
		p.sni.listener.abort()
	}
	return p.endpoint.Close()
}
