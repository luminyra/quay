package gateway

import (
	"bytes"
	"io"
	"net/http"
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
// the proxy in front of quay a port for every refusal. The deadline starts only
// when nobody wants the body any longer, so that it cuts no upload short.
type clientBody struct {
	io.ReadCloser
	deadline func(time.Time) error
	ended    atomic.Bool // there is no more to read
}

// boundBody gives the body of r a deadline for when nobody wants it any
// longer. settle, called when r has been answered, starts it.
func boundBody(w http.ResponseWriter, r *http.Request) (_ *http.Request, settle func()) {
	if r.ProtoMajor != 1 || r.ContentLength == 0 {
		return r, func() {}
	}
	b := &clientBody{ReadCloser: r.Body, deadline: http.NewResponseController(w).SetReadDeadline}
	r = r.WithContext(r.Context()) // the caller's keeps its body
	r.Body = b
	return r, func() {
		if !b.ended.Load() {
			_ = b.deadline(time.Now().Add(linger)) // net/http takes it back
		}
	}
}

func (b *clientBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil {
		b.ended.Store(true)
	}
	return n, err
}

// Close reads what is left of the body, as net/http does, but not for longer
// than linger.
func (b *clientBody) Close() error {
	if b.ended.Load() {
		return b.ReadCloser.Close()
	}
	_ = b.deadline(time.Now().Add(linger))
	err := b.ReadCloser.Close()
	// From the end of the body on, net/http listens for the client leaving,
	// which a deadline would look like.
	_ = b.deadline(time.Time{})
	return err
}

// abandon starts the deadline of the body of r before the request is answered
// at length: an answer beyond net/http's buffer waits for the body, too.
func abandon(r *http.Request) {
	if b, ok := r.Body.(*clientBody); ok && !b.ended.Load() {
		_ = b.deadline(time.Now().Add(linger))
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
			rc := http.NewResponseController(w)
			_ = rc.SetReadDeadline(time.Now().Add(wait))
			body := make([]byte, r.ContentLength)
			if _, err := io.ReadFull(r.Body, body); err != nil {
				// The deadline stays, so that nobody waits for the rest.
				reject(w, r, http.StatusRequestTimeout, trans.DeadlineExceeded, msgBodyUnsent)
				return
			}
			_ = rc.SetReadDeadline(time.Time{})
			r = r.WithContext(r.Context())
			r.Body = io.NopCloser(bytes.NewReader(body))
			r.Header.Del("Expect") // nobody has to ask for it any more
			next.ServeHTTP(w, r)
		})
	}
}
