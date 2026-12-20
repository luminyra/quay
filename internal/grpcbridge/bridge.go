// Package grpcbridge is a gRPC client connection that hands its calls to an
// http.Handler in the same process, such as a reverse proxy, without a network
// connection or a second HTTP/2 stack between them.
//
// Each call becomes an HTTP/2-shaped POST of gRPC frames. The handler runs in
// its own goroutine and answers as a gRPC server over HTTP would, with the
// status in the trailers or, for a call that fails at once, in the headers.
package grpcbridge

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/encoding"
	_ "google.golang.org/grpc/encoding/proto" // the default codec
	"google.golang.org/grpc/mem"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	spb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/protobuf/proto"
)

// DefaultMaxRecvBytes is the largest response message a Conn accepts unless
// told otherwise.
const DefaultMaxRecvBytes = 4 << 20

// Conn is a [grpc.ClientConnInterface] over a handler. It holds no resources,
// so there is nothing to close.
type Conn struct {
	handler http.Handler
	maxRecv int
	logger  *slog.Logger
}

var _ grpc.ClientConnInterface = (*Conn)(nil)

// New returns a Conn whose calls handler serves. maxRecv bounds a response
// message; zero means [DefaultMaxRecvBytes]. A panic of the handler fails its
// call and is logged.
func New(handler http.Handler, maxRecv int, logger *slog.Logger) *Conn {
	if maxRecv == 0 {
		maxRecv = DefaultMaxRecvBytes
	}
	return &Conn{handler: handler, maxRecv: maxRecv, logger: logger}
}

// Invoke makes a unary call.
func (c *Conn) Invoke(ctx context.Context, method string, args, reply any, opts ...grpc.CallOption) error {
	s, err := c.NewStream(ctx, &grpc.StreamDesc{}, method, opts...)
	if err != nil {
		return err
	}
	// As with grpc, a call that the server ended early reports its status
	// from RecvMsg.
	if err := s.SendMsg(args); err != nil && !errors.Is(err, io.EOF) {
		s.(*stream).cancel()
		return err
	}
	return s.RecvMsg(reply)
}

// NewStream starts a call. The caller ends it by reading to its status or by
// canceling ctx.
func (c *Conn) NewStream(ctx context.Context, desc *grpc.StreamDesc, method string, opts ...grpc.CallOption) (grpc.ClientStream, error) {
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	s := &stream{conn: c, desc: *desc, codec: encoding.GetCodecV2("proto"), running: make(chan struct{})}
	for _, o := range opts {
		switch o := o.(type) {
		case grpc.HeaderCallOption:
			s.headerAddr = append(s.headerAddr, o.HeaderAddr)
		case grpc.TrailerCallOption:
			s.trailerAddr = append(s.trailerAddr, o.TrailerAddr)
		case grpc.ForceCodecV2CallOption:
			s.codec = o.CodecV2
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	s.ctx, s.cancel = ctx, cancel

	header := outgoingHeader(ctx)
	header.Set("Content-Type", "application/grpc+"+strings.ToLower(s.codec.Name()))
	header.Set("Te", "trailers")
	if deadline, ok := ctx.Deadline(); ok {
		header.Set("Grpc-Timeout", encodeTimeout(time.Until(deadline)))
	}
	s.req = (&http.Request{
		Method: http.MethodPost,
		URL:    &url.URL{Path: method},
		Proto:  "HTTP/2.0", ProtoMajor: 2,
		Header:     header,
		Host:       "localhost",
		RemoteAddr: "@",
		Body:       http.NoBody,
	}).WithContext(ctx)

	if desc.ClientStreams {
		body, send := io.Pipe()
		s.req.Body, s.req.ContentLength, s.send = body, -1, send
		s.start()
	}
	return s, nil
}

type stream struct {
	conn        *Conn
	desc        grpc.StreamDesc
	codec       encoding.CodecV2
	ctx         context.Context
	cancel      context.CancelFunc
	req         *http.Request
	headerAddr  []*metadata.MD
	trailerAddr []*metadata.MD

	send *io.PipeWriter // of a client stream

	started bool          // owned by the sending goroutine
	running chan struct{} // closed once res is set
	res     *response

	// Owned by the receiving goroutine.
	done    error // the outcome of the call, once known
	trailer metadata.MD
}

func (s *stream) Context() context.Context { return s.ctx }

// start runs the handler. A call with one request message starts when the
// message is known, so that the request has a length and can be replayed.
func (s *stream) start() {
	if s.started {
		return
	}
	s.started = true
	body, received := io.Pipe()
	w := &response{header: http.Header{}, body: body, pipe: received, wrote: make(chan struct{})}
	s.res = w
	close(s.running)

	// A canceled call releases a handler that is blocked on either pipe.
	stop := context.AfterFunc(s.ctx, func() {
		_ = body.CloseWithError(context.Canceled)
		if s.send != nil {
			_ = s.send.CloseWithError(context.Canceled)
		}
	})
	request := s.req.Body
	go func() {
		defer stop()
		defer func() {
			if p := recover(); p != nil {
				// As in net/http, only the sentinel itself, not an error wrapping
				// it, aborts quietly.
				if p != http.ErrAbortHandler {
					s.conn.logger.Error("grpcbridge: handler panic", slog.Any("panic", p), slog.String("stack", string(debug.Stack())))
				}
				w.abort()
			}
			w.finish()
			// Fails further sends, as a finished server call does.
			_ = request.Close()
		}()
		s.conn.handler.ServeHTTP(w, s.req)
	}()
}

// SendMsg sends a request message. It reports io.EOF once the server has ended
// the call; RecvMsg then returns its status.
func (s *stream) SendMsg(m any) error {
	data, err := s.codec.Marshal(m)
	if err != nil {
		return status.Errorf(codes.Internal, "grpcbridge: marshal: %v", err)
	}
	defer data.Free()
	n := data.Len()
	if uint64(n) > math.MaxUint32 {
		return status.Error(codes.ResourceExhausted, "grpcbridge: message too large")
	}
	frame := make([]byte, 5+n)
	binary.BigEndian.PutUint32(frame[1:5], uint32(n))
	data.CopyTo(frame[5:])

	if !s.desc.ClientStreams {
		if s.started {
			return status.Error(codes.Internal, "grpcbridge: a second message on a call that takes one")
		}
		s.req.Body = io.NopCloser(bytes.NewReader(frame))
		s.req.ContentLength = int64(len(frame))
		s.start()
		return nil
	}
	if _, err := s.send.Write(frame); err != nil {
		return io.EOF
	}
	return nil
}

// CloseSend ends the request messages.
func (s *stream) CloseSend() error {
	if s.send != nil {
		return s.send.Close()
	}
	s.start()
	return nil
}

// await blocks until the response headers, or the whole response of a handler
// that wrote none.
func (s *stream) await() error {
	select {
	case <-s.running:
		// Headers that have arrived stay readable after the call has ended.
		select {
		case <-s.res.wrote:
			return nil
		default:
		}
		select {
		case <-s.res.wrote:
			return nil
		case <-s.ctx.Done():
		}
	case <-s.ctx.Done():
		select {
		case <-s.running:
			return s.await()
		default:
		}
	}
	return status.FromContextError(s.ctx.Err()).Err()
}

// Header returns the response metadata, which is nil for a response that is
// only a status.
func (s *stream) Header() (metadata.MD, error) {
	if err := s.await(); err != nil {
		return nil, err
	}
	if s.res.trailersOnly() {
		return nil, nil
	}
	return incomingMetadata(s.res.sent), nil
}

// Trailer returns the trailing metadata once RecvMsg has returned an error.
func (s *stream) Trailer() metadata.MD { return s.trailer }

// RecvMsg reads a response message, and returns io.EOF after the last one of a
// call that succeeded.
func (s *stream) RecvMsg(m any) error {
	if s.done != nil {
		return s.done
	}
	if err := s.await(); err != nil {
		return s.end(err, nil)
	}
	if err := s.res.httpError(); err != nil {
		return s.end(err, nil)
	}
	data, err := s.readFrame()
	if errors.Is(err, io.EOF) {
		outcome := s.outcome()
		if errors.Is(outcome, io.EOF) && !s.desc.ServerStreams {
			outcome = status.Error(codes.Internal, "grpcbridge: a unary call succeeded without a response")
		}
		return outcome
	}
	if err != nil {
		return s.end(err, nil)
	}
	if err := s.codec.Unmarshal(mem.BufferSlice{mem.SliceBuffer(data)}, m); err != nil {
		return s.end(status.Errorf(codes.Internal, "grpcbridge: unmarshal: %v", err), nil)
	}
	if s.desc.ServerStreams {
		return nil
	}
	// A call with one response succeeds only if its status does.
	switch _, err := s.readFrame(); {
	case err == nil:
		return s.end(status.Error(codes.Internal, "grpcbridge: a second response to a unary call"), nil)
	case !errors.Is(err, io.EOF):
		return s.end(err, nil)
	}
	if outcome := s.outcome(); !errors.Is(outcome, io.EOF) {
		return outcome
	}
	return nil
}

// readFrame returns the next message, or io.EOF when the response ends between
// messages.
func (s *stream) readFrame() ([]byte, error) {
	var prefix [5]byte
	if _, err := io.ReadFull(s.res.body, prefix[:]); err != nil {
		return nil, s.readError(err)
	}
	if prefix[0] != 0 {
		return nil, status.Error(codes.Internal, "grpcbridge: compressed response, which was not asked for")
	}
	n := binary.BigEndian.Uint32(prefix[1:])
	if uint64(n) > uint64(s.conn.maxRecv) {
		return nil, status.Errorf(codes.ResourceExhausted, "grpcbridge: received message larger than max (%d vs. %d)", n, s.conn.maxRecv)
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(s.res.body, data); err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return nil, s.readError(err)
	}
	return data, nil
}

func (s *stream) readError(err error) error {
	if ctxErr := s.ctx.Err(); ctxErr != nil {
		return status.FromContextError(ctxErr).Err()
	}
	if errors.Is(err, io.EOF) {
		return io.EOF
	}
	return status.Errorf(codes.Internal, "grpcbridge: response cut short: %v", err)
}

// outcome reads the status of a response whose body has ended and returns
// io.EOF for success.
func (s *stream) outcome() error {
	all := s.res.trailer
	if s.res.trailersOnly() {
		all = s.res.sent
	}
	text := all.Get("Grpc-Status")
	// A code beyond int32 is no status that spb.Status can carry.
	code, err := strconv.ParseUint(text, 10, 31)
	switch {
	case s.res.aborted:
		return s.end(status.Error(codes.Internal, "grpcbridge: the call was aborted"), nil)
	case err != nil:
		if ctxErr := s.ctx.Err(); ctxErr != nil {
			return s.end(status.FromContextError(ctxErr).Err(), nil)
		}
		return s.end(status.Error(codes.Internal, "grpcbridge: response without a grpc-status"), nil)
	}
	trailer := incomingMetadata(all)
	if code == 0 {
		return s.end(io.EOF, trailer)
	}
	st := &spb.Status{Code: int32(code), Message: decodeMessage(all.Get("Grpc-Message"))}
	if details := all.Get("Grpc-Status-Details-Bin"); details != "" {
		if raw, err := decodeBinary(details); err == nil {
			full := &spb.Status{}
			if proto.Unmarshal(raw, full) == nil && full.Code == st.Code {
				st = full
			}
		}
	}
	return s.end(status.FromProto(st).Err(), trailer)
}

// end records how the call ended and releases it.
func (s *stream) end(err error, trailer metadata.MD) error {
	s.done, s.trailer = err, trailer
	if len(s.headerAddr) > 0 && s.isRunning() {
		select {
		case <-s.res.wrote:
			if !s.res.trailersOnly() {
				md := incomingMetadata(s.res.sent)
				for _, addr := range s.headerAddr {
					*addr = md
				}
			}
		default:
		}
	}
	for _, addr := range s.trailerAddr {
		*addr = trailer
	}
	s.cancel()
	return err
}

func (s *stream) isRunning() bool {
	select {
	case <-s.running:
		return true
	default:
		return false
	}
}

// response is the ResponseWriter of a call. The handler's goroutine writes it;
// sent is read after wrote is closed, and trailer after the body has ended.
type response struct {
	header http.Header
	body   *io.PipeReader
	pipe   *io.PipeWriter
	wrote  chan struct{}

	code    int
	sent    http.Header // the headers as they were written
	trailer http.Header
	aborted bool
}

func (w *response) Header() http.Header { return w.header }

func (w *response) WriteHeader(code int) {
	if w.code != 0 || code < 200 {
		return
	}
	w.code, w.sent = code, w.header.Clone()
	close(w.wrote)
}

func (w *response) Write(b []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	return w.pipe.Write(b)
}

// Flush sends the headers, as that of net/http does. A write needs none: it
// reaches the caller at once.
func (w *response) Flush() { w.WriteHeader(http.StatusOK) }

func (w *response) abort() { w.aborted = true }

// finish collects the trailers, as net/http does, and ends the body.
func (w *response) finish() {
	w.trailer = http.Header{}
	if w.code != 0 {
		for _, names := range w.sent.Values("Trailer") {
			for name := range strings.SplitSeq(names, ",") {
				name = http.CanonicalHeaderKey(strings.TrimSpace(name))
				if v := w.header[name]; len(v) > 0 {
					w.trailer[name] = v
				}
			}
		}
		for name, v := range w.header {
			if after, ok := strings.CutPrefix(name, http.TrailerPrefix); ok {
				w.trailer[http.CanonicalHeaderKey(after)] = v
			}
		}
	}
	w.WriteHeader(http.StatusOK)
	_ = w.pipe.Close()
}

func (w *response) trailersOnly() bool { return w.sent.Get("Grpc-Status") != "" }

// httpError reports a response that is not gRPC, by the code that gRPC gives
// its HTTP status.
func (w *response) httpError() error {
	if w.code == http.StatusOK && (w.sent.Get("Grpc-Status") != "" || strings.HasPrefix(w.sent.Get("Content-Type"), "application/grpc")) {
		return nil
	}
	if w.code == http.StatusOK && w.sent.Get("Content-Type") == "" {
		return nil // a handler that wrote nothing: the status check reports it
	}
	code := codes.Unknown
	switch w.code {
	case http.StatusBadRequest:
		code = codes.Internal
	case http.StatusUnauthorized:
		code = codes.Unauthenticated
	case http.StatusForbidden:
		code = codes.PermissionDenied
	case http.StatusNotFound:
		code = codes.Unimplemented
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		code = codes.Unavailable
	}
	return status.Error(code, fmt.Sprintf("grpcbridge: not a gRPC response: %d %s", w.code, http.StatusText(w.code)))
}

var errMetadata = errors.New("grpcbridge: not base64")

// reserved reports whether a metadata key belongs to the protocol rather than
// to the application.
func reserved(key string) bool {
	switch key {
	case "content-type", "user-agent", "te", "host", "connection", "trailer", "transfer-encoding", "content-length", "upgrade", "keep-alive":
		return true
	}
	return key == "" || key[0] == ':' || strings.HasPrefix(key, "grpc-") && key != "grpc-trace-bin"
}

func outgoingHeader(ctx context.Context) http.Header {
	md, _ := metadata.FromOutgoingContext(ctx)
	h := make(http.Header, len(md)+4)
	for key, values := range md {
		key = strings.ToLower(key)
		if reserved(key) {
			continue
		}
		name := http.CanonicalHeaderKey(key)
		for _, v := range values {
			if strings.HasSuffix(key, "-bin") {
				v = base64.RawStdEncoding.EncodeToString([]byte(v))
			}
			h[name] = append(h[name], v)
		}
	}
	return h
}

func incomingMetadata(h http.Header) metadata.MD {
	md := metadata.MD{}
	for name, values := range h {
		key := strings.ToLower(name)
		if strings.HasPrefix(name, http.TrailerPrefix) || key != "content-type" && reserved(key) {
			continue
		}
		for _, v := range values {
			if strings.HasSuffix(key, "-bin") {
				raw, err := decodeBinary(v)
				if err != nil {
					continue
				}
				v = string(raw)
			}
			md[key] = append(md[key], v)
		}
	}
	return md
}

func decodeBinary(v string) ([]byte, error) {
	enc := base64.RawStdEncoding
	if len(v)%4 == 0 {
		enc = base64.StdEncoding
	}
	raw, err := enc.DecodeString(v)
	if err != nil {
		return nil, errMetadata
	}
	return raw, nil
}

// decodeMessage reverses the percent-encoding of grpc-message.
func decodeMessage(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
				b.WriteByte(byte(n))
				i += 2
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// encodeTimeout renders d as grpc-timeout, in at most eight digits, rounding up.
func encodeTimeout(d time.Duration) string {
	if d <= 0 {
		return "1n"
	}
	const most = 99999999
	for _, u := range []struct {
		unit   time.Duration
		suffix string
	}{{time.Nanosecond, "n"}, {time.Microsecond, "u"}, {time.Millisecond, "m"}, {time.Second, "S"}, {time.Minute, "M"}} {
		if n := (d-1)/u.unit + 1; n <= most {
			return strconv.FormatInt(int64(n), 10) + u.suffix
		}
	}
	return strconv.FormatInt(int64((d-1)/time.Hour+1), 10) + "H"
}
