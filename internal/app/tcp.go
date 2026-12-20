package app

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log/slog"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/luminyra/quay/internal/config"
	"github.com/luminyra/srv"
	"golang.org/x/crypto/acme"
)

const (
	defaultTCPIdle   = time.Hour
	handshakeTimeout = 10 * time.Second
)

// forwardTLS adapts the TLS configuration of a listener to forwarding. What
// follows the handshake is not quay's to name, so no application protocol is
// negotiated, whatever a client offers, except that of a certificate
// authority's challenge.
func forwardTLS(cfg *tls.Config) *tls.Config {
	challenge := slices.Contains(cfg.NextProtos, acme.ALPNProto)
	plain := cfg.Clone()
	plain.NextProtos = nil
	if !challenge {
		return plain
	}
	answer := cfg.Clone()
	answer.NextProtos = []string{acme.ALPNProto}
	outer := plain.Clone()
	outer.GetConfigForClient = func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		if slices.Equal(hello.SupportedProtos, []string{acme.ALPNProto}) {
			return answer, nil
		}
		return nil, nil
	}
	return outer
}

// tcpServer forwards the connections of a listener to a cluster. It is a
// srv.Endpoint.
type tcpServer struct {
	name, address string
	cfg           config.TCP
	tls           *tls.Config // nil to forward what arrives as it is
	binder        srv.Binder
	dial          func(ctx context.Context, cluster, key string) (net.Conn, error)
	logger        *slog.Logger // nil turns the connection log off
	errorLog      *slog.Logger

	listener net.Listener
	bound    atomic.Pointer[net.Addr]
	done     chan struct{}
	err      error
	// ctx covers the connections; cancel closes all of them.
	ctx    context.Context
	cancel context.CancelFunc
	open   sync.WaitGroup
	slots  chan struct{} // nil without max_connections
}

func (s *tcpServer) Addr() net.Addr {
	if a := s.bound.Load(); a != nil {
		return *a
	}
	return nil
}

// Start listens and accepts until Shutdown.
func (s *tcpServer) Start(ctx context.Context) error {
	l, err := s.binder.Listen(ctx, "tcp", s.address)
	if err != nil {
		return err
	}
	addr := l.Addr()
	s.listener, s.done = l, make(chan struct{})
	s.bound.Store(&addr)
	s.ctx, s.cancel = context.WithCancel(context.WithoutCancel(ctx))
	if n := s.cfg.MaxConnections; n > 0 {
		s.slots = make(chan struct{}, n)
	}
	go s.accept()
	return nil
}

func (s *tcpServer) accept() {
	defer close(s.done)
	var pause time.Duration
	var refused int      // connections refused since the last warning
	var warned time.Time // of the last warning
	for {
		c, err := s.listener.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			// Out of file descriptors and the like pass.
			if ne, ok := errors.AsType[net.Error](err); ok && ne.Timeout() || isTemporary(err) {
				pause = min(max(2*pause, 5*time.Millisecond), time.Second)
				s.errorLog.Warn("quay: accept", slog.String("listener", s.name), slog.Any("error", err))
				time.Sleep(pause)
				continue
			}
			s.err = err
			return
		}
		pause = 0
		if s.slots != nil {
			select {
			case s.slots <- struct{}{}:
			default:
				// Warned at most every 10s, so that a flood does not flood
				// the log as well.
				if refused++; time.Since(warned) >= 10*time.Second {
					s.errorLog.Warn("quay: max_connections reached; connections refused",
						slog.String("listener", s.name), slog.Int("refused", refused))
					refused, warned = 0, time.Now()
				}
				_ = c.Close()
				continue
			}
		}
		s.open.Go(func() {
			s.serve(c)
			if s.slots != nil {
				<-s.slots
			}
		})
	}
}

func isTemporary(err error) bool {
	t, ok := errors.AsType[interface {
		error
		Temporary() bool
	}](err)
	return ok && t.Temporary()
}

func (s *tcpServer) serve(client net.Conn) {
	start := time.Now()
	defer client.Close()
	// Shutdown that has run out of time cuts every connection.
	stop := context.AfterFunc(s.ctx, func() { _ = client.Close() })
	defer stop()

	peer, _, err := net.SplitHostPort(client.RemoteAddr().String())
	if err != nil {
		peer = client.RemoteAddr().String()
	}
	if s.tls != nil {
		secured := tls.Server(client, s.tls)
		ctx, cancel := context.WithTimeout(s.ctx, handshakeTimeout)
		err := secured.HandshakeContext(ctx)
		cancel()
		if err != nil {
			s.errorLog.Debug("quay: handshake", slog.String("listener", s.name), slog.Any("error", err))
			return
		}
		if secured.ConnectionState().NegotiatedProtocol == acme.ALPNProto {
			return // the handshake was the challenge
		}
		client = secured
	}
	upstream, err := s.dial(s.ctx, s.cfg.Cluster, peer)
	if err != nil {
		s.errorLog.Warn("quay: tcp upstream", slog.String("listener", s.name), slog.Any("error", err))
		return
	}
	defer upstream.Close()
	stopUpstream := context.AfterFunc(s.ctx, func() { _ = upstream.Close() })
	defer stopUpstream()

	sent, received := pipe(client, upstream, s.idle())
	if s.logger != nil {
		s.logger.Info("tcp connection", slog.String("listener", s.name), slog.String("ip", peer),
			slog.Duration("duration", time.Since(start)), slog.Int64("received", received), slog.Int64("sent", sent))
	}
}

func (s *tcpServer) idle() time.Duration {
	if s.cfg.IdleTimeout > 0 {
		return s.cfg.IdleTimeout
	}
	return defaultTCPIdle
}

// pipe copies both ways until both sides are done, or nothing has moved for
// idle. It returns the bytes written to the client and read from it.
func pipe(client, upstream net.Conn, idle time.Duration) (sent, received int64) {
	timer := time.AfterFunc(idle, func() {
		_ = client.Close()
		_ = upstream.Close()
	})
	defer timer.Stop()
	touch := func() { timer.Reset(idle) }
	var wg sync.WaitGroup
	wg.Go(func() { received = forward(upstream, client, touch) })
	sent = forward(client, upstream, touch)
	wg.Wait()
	return sent, received
}

// forward copies src to dst and passes the end of src on.
func forward(dst, src net.Conn, touch func()) (n int64) {
	buf := make([]byte, 32<<10)
	for {
		read, err := src.Read(buf)
		if read > 0 {
			touch()
			written, werr := dst.Write(buf[:read])
			n += int64(written)
			if werr != nil {
				break
			}
		}
		if errors.Is(err, io.EOF) {
			// The other direction may still have something to say.
			if w, ok := dst.(interface{ CloseWrite() error }); ok && w.CloseWrite() == nil {
				return n
			}
			break
		}
		if err != nil {
			break
		}
	}
	// A broken side ends both directions.
	_ = dst.Close()
	_ = src.Close()
	return n
}

// Wait blocks until the server stops accepting.
func (s *tcpServer) Wait() error {
	<-s.done
	return s.err
}

// Shutdown stops accepting and waits for the open connections.
func (s *tcpServer) Shutdown(ctx context.Context) error {
	_ = s.listener.Close()
	<-s.done
	closed := make(chan struct{})
	go func() {
		s.open.Wait()
		close(closed)
	}()
	select {
	case <-closed:
		return nil
	case <-ctx.Done():
		_ = s.Close()
		return context.Cause(ctx)
	}
}

// Close cuts every connection.
func (s *tcpServer) Close() error {
	err := s.listener.Close()
	s.cancel()
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}
