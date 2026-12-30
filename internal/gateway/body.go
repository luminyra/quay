package gateway

import (
	"bytes"
	"context"
	"crypto/tls"
	"io"
	"maps"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/luminyra/trans"
)

const (
	// linger is how long quay waits, once a request is answered, for what its
	// client has not sent of the body.
	linger = 2 * time.Second
	// smallBody is the size up to which quay has the whole body of a request
	// before it asks the upstream, and smallBodyWait how long it waits for it.
	smallBody     = 16 << 10
	smallBodyWait = 30 * time.Second
)

// clientBody is the body of an HTTP/1 request.
//
// net/http reads what is left of a body before it answers, or, if a proxied
// answer was under way already, before it lets go of the connection, and waits
// for that as long as the client likes. With a deadline a client that sends no
// more is answered and disconnected. Connection: close on every refusal would
// do that too, but cost each client that did send its body the connection, and
// the proxy in front of quay a port for every refusal. That deadline starts only
// when nobody wants the body any longer, so that it cuts no upload short. While
// somebody does, each read has one of its own, idle.
type clientBody struct {
	io.ReadCloser
	rc   *http.ResponseController
	conn Lingerer      // nil if the connection is none
	idle time.Duration // 0 for no limit
	// trailer is the request's, into which net/http puts at the end of the
	// body also what was not announced.
	trailer http.Header
	ended   atomic.Bool // there is no more to read

	mu   sync.Mutex // guards the deadline, which reads and the end both set
	quit bool       // nobody wants the body any longer
}

// Lingerer is a connection that wants to know until when quay waits for a
// client that owes the rest of a body. The zero time says that it does not.
type Lingerer interface {
	Linger(until time.Time)
	// BrokenOff says that the client left in the middle of a body, so that
	// nobody reads the answer.
	BrokenOff()
}

type connKey struct{}

// ConnContext is the ConnContext of a server whose connections may be
// Lingerers.
func ConnContext(ctx context.Context, c net.Conn) context.Context {
	if t, ok := c.(*tls.Conn); ok {
		c = t.NetConn()
	}
	if l, ok := c.(Lingerer); ok {
		return context.WithValue(ctx, connKey{}, l)
	}
	return ctx
}

// until has reads fail after t, and tells the connection. The zero time takes
// it back.
func (b *clientBody) until(t time.Time) {
	if b.conn != nil {
		b.conn.Linger(t)
	}
	_ = b.rc.SetReadDeadline(t)
}

// wait gives the client linger for the rest of the body.
func (b *clientBody) wait() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.quit = true
	b.until(time.Now().Add(linger))
}

// bound sets the deadline of a read, unless wait has set the last one.
func (b *clientBody) bound(t time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.quit {
		b.until(t)
	}
}

// boundBody gives the body of r a deadline for when nobody wants it any
// longer. settle, called when r has been answered, starts it.
func boundBody(w http.ResponseWriter, r *http.Request, idle time.Duration) (_ *http.Request, settle func()) {
	if r.ProtoMajor != 1 {
		return r, func() {}
	}
	conn, _ := r.Context().Value(connKey{}).(Lingerer)
	if conn != nil {
		conn.Linger(time.Time{}) // the client may have made up for the last one
	}
	if r.ContentLength == 0 {
		return r, func() {}
	}
	b := &clientBody{ReadCloser: r.Body, rc: http.NewResponseController(w), conn: conn, idle: idle, trailer: r.Trailer}
	r = r.WithContext(r.Context()) // the caller's keeps its body
	r.Body = b
	return r, func() {
		if !b.ended.Load() {
			b.wait() // net/http takes the deadline back
		}
	}
}

func (b *clientBody) Read(p []byte) (int, error) {
	if b.idle > 0 {
		b.bound(time.Now().Add(b.idle))
	}
	announced := maps.Clone(b.trailer)
	n, err := b.ReadCloser.Read(p)
	if err != nil {
		b.ended.Store(true)
		// The policies have seen, and removed some of, the announced ones only.
		maps.DeleteFunc(b.trailer, func(name string, _ []string) bool {
			_, ok := announced[name]
			return !ok
		})
	}
	if err == io.ErrUnexpectedEOF && b.conn != nil {
		b.conn.BrokenOff()
	}
	if b.idle > 0 && (err == nil || err == io.EOF) {
		// Between reads it is the upstream that takes its time, and after the
		// last one net/http listens for the client leaving. After a failed one
		// the deadline stays, so that nobody waits for the rest.
		b.bound(time.Time{})
	}
	return n, err
}

// Close reads what is left of the body, as net/http does, but not for longer
// than linger.
func (b *clientBody) Close() error {
	if b.ended.Load() {
		return b.ReadCloser.Close()
	}
	b.wait()
	err := b.ReadCloser.Close()
	// From the end of the body on, net/http listens for the client leaving,
	// which a deadline would look like.
	b.until(time.Time{})
	return err
}

// abandon starts the deadline of the body of r before the request is answered
// at length: an answer beyond net/http's buffer waits for the body, too.
func abandon(r *http.Request) {
	if b, ok := r.Body.(*clientBody); ok && !b.ended.Load() {
		b.wait()
	}
}

// smallBodyPolicy has the whole of a small body before the upstream is asked.
// Otherwise a client that leaves in the middle, or never sends the rest, takes
// a connection to the upstream that cannot be used again, and with it a port
// for a while. A larger body, one of unknown length and those of gRPC pass as
// they come.
func smallBodyPolicy(*Gateway, *routeBuild) (trans.Middleware, error) {
	return awaitSmallBody(smallBodyWait), nil
}

func awaitSmallBody(wait time.Duration) trans.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.ContentLength <= 0 || r.ContentLength > smallBody || isNativeGRPC(r.Header) {
				next.ServeHTTP(w, r)
				return
			}
			until := func(t time.Time) { _ = http.NewResponseController(w).SetReadDeadline(t) }
			if b, ok := r.Body.(*clientBody); ok {
				b.idle, until = 0, b.bound // the whole of it has one deadline
			}
			until(time.Now().Add(wait))
			body := make([]byte, r.ContentLength)
			if _, err := io.ReadFull(r.Body, body); err != nil {
				// The deadline stays, so that nobody waits for the rest.
				reject(w, r, http.StatusRequestTimeout, trans.DeadlineExceeded, msgBodyUnsent)
				return
			}
			until(time.Time{})
			r = r.WithContext(r.Context())
			r.Body = io.NopCloser(bytes.NewReader(body))
			r.Header.Del("Expect") // nobody has to ask for it any more
			next.ServeHTTP(w, r)
		})
	}
}
