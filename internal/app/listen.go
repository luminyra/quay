package app

import (
	"context"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/luminyra/quay/internal/admission"
	"github.com/luminyra/quay/internal/config"
	"github.com/luminyra/srv"
)

// limited returns binder, or one whose listeners hold no more connections
// than l allows. trusted are the proxies, one of which has the connections of
// many clients: they count for max_connections alone.
func limited(binder srv.Binder, l config.Listener, trusted []netip.Prefix, logger *slog.Logger) srv.Binder {
	limits := admission.Limits{Total: l.MaxConnections, PerClient: l.MaxConnectionsPerIP}
	if limits == (admission.Limits{}) {
		return binder
	}
	return &limitedBinder{binder, limits, trusted, logger.With(slog.String("listener", l.Name))}
}

type limitedBinder struct {
	next    srv.Binder
	limits  admission.Limits
	trusted []netip.Prefix
	logger  *slog.Logger
}

func (b *limitedBinder) Listen(ctx context.Context, network, address string) (net.Listener, error) {
	l, err := b.next.Listen(ctx, network, address)
	if err != nil {
		return nil, err
	}
	return &limitedListener{Listener: l, binder: b}, nil
}

type limitedListener struct {
	net.Listener
	binder *limitedBinder
	open   admission.Counter

	// Of the goroutine that accepts.
	refused int
	told    time.Time
}

func (l *limitedListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		client, network := l.source(c.RemoteAddr())
		leave, why := l.open.Enter(l.binder.limits, client, network)
		if why == admission.Admitted {
			if tcp, ok := c.(*net.TCPConn); ok {
				return &tcpConn{TCPConn: tcp, leave: sync.OnceFunc(leave)}, nil
			}
			return &conn{Conn: c, leave: sync.OnceFunc(leave)}, nil
		}
		_ = c.Close()
		// At most every 10s, so that a flood does not flood the log as well.
		if l.refused++; time.Since(l.told) >= 10*time.Second {
			l.binder.logger.Warn("quay: max_connections or max_connections_per_ip reached; connections refused", slog.Int("refused", l.refused))
			l.refused, l.told = 0, time.Now()
		}
	}
}

func (l *limitedListener) source(a net.Addr) (client, network string) {
	tcp, ok := a.(*net.TCPAddr)
	if !ok {
		return "", ""
	}
	ip := tcp.AddrPort().Addr().Unmap()
	if slices.ContainsFunc(l.binder.trusted, func(p netip.Prefix) bool { return p.Contains(ip) }) {
		return "", ""
	}
	return admission.Keys(ip.String())
}

// tcpConn gives its place back when it closes. It keeps what else a
// *net.TCPConn can do, of which net/http makes use.
type tcpConn struct {
	*net.TCPConn
	leave func()
}

func (c *tcpConn) Close() error {
	defer c.leave()
	return c.TCPConn.Close()
}

type conn struct {
	net.Conn
	leave func()
}

func (c *conn) Close() error {
	defer c.leave()
	return c.Conn.Close()
}
