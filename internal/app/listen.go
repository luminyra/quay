package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/luminyra/quay/internal/admission"
	"github.com/luminyra/quay/internal/config"
	"github.com/luminyra/srv"
)

// limited returns a binder whose listeners hold no more connections than l
// allows. trusted are the proxies, one of which has the connections of many
// clients: they count for max_connections alone.
func limited(binder srv.Binder, l config.Listener, trusted []netip.Prefix, logger *slog.Logger) srv.Binder {
	limits := admission.Limits{Total: l.MaxConnections, PerClient: l.MaxConnectionsPerIP}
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
		ip, proxy := l.peer(c.RemoteAddr())
		var client, network string
		if !proxy {
			client, network = admission.Keys(ip.String())
		}
		leave, why := l.open.Enter(l.binder.limits, client, network)
		if why == admission.Admitted {
			tcp, ok := c.(*net.TCPConn)
			switch {
			case ok && proxy && ip.IsLoopback():
				return &proxyConn{TCPConn: tcp, leave: sync.OnceFunc(leave)}, nil
			case ok:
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

// peer returns the address of a peer, and whether it is a trusted proxy.
func (l *limitedListener) peer(a net.Addr) (netip.Addr, bool) {
	tcp, ok := a.(*net.TCPAddr)
	if !ok {
		return netip.Addr{}, true // not one that has an address
	}
	ip := tcp.AddrPort().Addr().Unmap()
	return ip, slices.ContainsFunc(l.binder.trusted, func(p netip.Prefix) bool { return p.Contains(ip) })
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

// proxyConn is a connection of a trusted proxy on this machine. An ordinary
// end leaves the port of one side taken for a while, 30 seconds on macOS, so
// that whoever has requests broken off by the thousand, or never sends their
// bodies, could take every port there is. A reset leaves nothing. It is used
// where the proxy has left already or had its time to read the answer, and on
// this machine alone, where what was written has arrived.
type proxyConn struct {
	tcpConn
	left   atomic.Bool               // the proxy has
	late   atomic.Bool               // something was written after that, and may be read yet
	until  atomic.Pointer[time.Time] // when quay stops to wait for the rest of a body
	unsent atomic.Bool               // it did not come
}

// Linger implements gateway.Lingerer.
func (c *proxyConn) Linger(until time.Time) {
	if until.IsZero() {
		c.until.Store(nil)
		return
	}
	c.until.Store(&until)
}

// BrokenOff implements gateway.Lingerer.
func (c *proxyConn) BrokenOff() { c.unsent.Store(true) }

func (c *proxyConn) Read(p []byte) (int, error) {
	n, err := c.tcpConn.Read(p)
	switch {
	case err == nil:
	case err == io.EOF:
		c.left.Store(true)
	case errors.Is(err, os.ErrDeadlineExceeded):
		// net/http also interrupts reads by a deadline, long before this one.
		// The clocks of the two may differ by a little.
		if until := c.until.Load(); until != nil && time.Until(*until) < 100*time.Millisecond {
			c.unsent.Store(true)
		}
	}
	return n, err
}

// writes notes that something is about to be written.
func (c *proxyConn) writes() {
	if c.left.Load() {
		c.late.Store(true)
	}
}

func (c *proxyConn) Write(p []byte) (int, error) {
	c.writes()
	return c.tcpConn.Write(p)
}

func (c *proxyConn) ReadFrom(r io.Reader) (int64, error) {
	c.writes()
	return c.tcpConn.ReadFrom(r)
}

// abandoned reports whether nobody at the other end needs an ordinary end.
func (c *proxyConn) abandoned() bool {
	return c.left.Load() && !c.late.Load() || c.unsent.Load()
}

// CloseWrite does nothing where Close resets the connection: the proxy would
// close its side, and leave the port taken here.
func (c *proxyConn) CloseWrite() error {
	if c.abandoned() {
		return nil
	}
	return c.tcpConn.CloseWrite()
}

func (c *proxyConn) Close() error {
	if c.abandoned() {
		_ = c.SetLinger(0)
	}
	return c.tcpConn.Close()
}
