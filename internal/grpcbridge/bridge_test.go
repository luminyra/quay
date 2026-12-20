package grpcbridge_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/luminyra/quay/internal/grpcbridge"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

type msg = wrapperspb.StringValue

var discard = slog.New(slog.DiscardHandler)

// serve answers every method by the behavior that its name asks for. A
// grpc.Server is an http.Handler, so the bridge is checked against grpc's own
// server side.
func serve(_ any, s grpc.ServerStream) error {
	method, _ := grpc.MethodFromServerStream(s)
	ctx := s.Context()
	md, _ := metadata.FromIncomingContext(ctx)
	recv := func() (string, error) {
		m := &msg{}
		err := s.RecvMsg(m)
		return m.Value, err
	}
	switch method {
	case "/t.T/Echo":
		text, err := recv()
		if err != nil {
			return err
		}
		if err := s.SetHeader(metadata.Pairs("x-got", strings.Join(md.Get("x-sent"), ","), "x-raw-bin", "\x00\x01")); err != nil {
			return err
		}
		s.SetTrailer(metadata.Pairs("x-after", "done"))
		return s.SendMsg(wrapperspb.String(text))
	case "/t.T/Fail":
		s.SetTrailer(metadata.Pairs("x-after", "failed"))
		st, _ := status.New(codes.FailedPrecondition, "50% 中文\nline").WithDetails(&errdetails.ErrorInfo{Reason: "NO"})
		return st.Err()
	case "/t.T/Count":
		text, err := recv()
		if err != nil {
			return err
		}
		for _, r := range text {
			if err := s.SendMsg(wrapperspb.String(string(r))); err != nil {
				return err
			}
		}
		return nil
	case "/t.T/Chat", "/t.T/Join":
		var all strings.Builder
		for {
			text, err := recv()
			if err == io.EOF {
				break
			}
			if err != nil {
				return err
			}
			all.WriteString(text)
			if method == "/t.T/Chat" {
				if err := s.SendMsg(wrapperspb.String(text)); err != nil {
					return err
				}
			}
		}
		if method == "/t.T/Join" {
			return s.SendMsg(wrapperspb.String(all.String()))
		}
		return nil
	case "/t.T/Wait":
		<-ctx.Done()
		return status.FromContextError(ctx.Err()).Err()
	}
	return status.Error(codes.Unimplemented, "unknown")
}

func conn(t *testing.T) *grpcbridge.Conn {
	t.Helper()
	return grpcbridge.New(grpc.NewServer(grpc.UnknownServiceHandler(serve)), 0, discard)
}

func TestUnary(t *testing.T) {
	ctx := metadata.AppendToOutgoingContext(t.Context(), "x-sent", "a", "grpc-reserved", "no")
	var header, trailer metadata.MD
	out := &msg{}
	err := conn(t).Invoke(ctx, "/t.T/Echo", wrapperspb.String("hello"), out, grpc.Header(&header), grpc.Trailer(&trailer))
	if err != nil || out.Value != "hello" {
		t.Fatalf("%q, %v", out.Value, err)
	}
	if got := header.Get("x-got"); len(got) != 1 || got[0] != "a" {
		t.Errorf("x-got = %q", got)
	}
	if got := header.Get("x-raw-bin"); len(got) != 1 || got[0] != "\x00\x01" {
		t.Errorf("x-raw-bin = %q", got)
	}
	if got := trailer.Get("x-after"); len(got) != 1 || got[0] != "done" {
		t.Errorf("x-after = %q", got)
	}
}

func TestStatus(t *testing.T) {
	var trailer metadata.MD
	err := conn(t).Invoke(t.Context(), "/t.T/Fail", &msg{}, &msg{}, grpc.Trailer(&trailer))
	st := status.Convert(err)
	if st.Code() != codes.FailedPrecondition || st.Message() != "50% 中文\nline" {
		t.Fatalf("%v", err)
	}
	if d := st.Details(); len(d) != 1 || d[0].(*errdetails.ErrorInfo).Reason != "NO" {
		t.Errorf("details = %v", d)
	}
	if got := trailer.Get("x-after"); len(got) != 1 || got[0] != "failed" {
		t.Errorf("x-after = %q", got)
	}
}

func TestStreams(t *testing.T) {
	open := func(t *testing.T, method string, desc grpc.StreamDesc) grpc.ClientStream {
		t.Helper()
		s, err := conn(t).NewStream(t.Context(), &desc, method)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	send := func(t *testing.T, s grpc.ClientStream, text string) {
		t.Helper()
		if err := s.SendMsg(wrapperspb.String(text)); err != nil {
			t.Fatal(err)
		}
	}
	recv := func(t *testing.T, s grpc.ClientStream) string {
		t.Helper()
		m := &msg{}
		if err := s.RecvMsg(m); err != nil {
			t.Fatal(err)
		}
		return m.Value
	}
	end := func(t *testing.T, s grpc.ClientStream) {
		t.Helper()
		for range 2 { // the outcome stays
			if err := s.RecvMsg(&msg{}); err != io.EOF {
				t.Errorf("end = %v, want EOF", err)
			}
		}
	}

	t.Run("server", func(t *testing.T) {
		s := open(t, "/t.T/Count", grpc.StreamDesc{ServerStreams: true})
		send(t, s, "abc")
		if err := s.CloseSend(); err != nil {
			t.Fatal(err)
		}
		if got := recv(t, s) + recv(t, s) + recv(t, s); got != "abc" {
			t.Errorf("got %q", got)
		}
		end(t, s)
	})
	t.Run("client", func(t *testing.T) {
		s := open(t, "/t.T/Join", grpc.StreamDesc{ClientStreams: true})
		send(t, s, "a")
		send(t, s, "b")
		if err := s.CloseSend(); err != nil {
			t.Fatal(err)
		}
		if got := recv(t, s); got != "ab" {
			t.Errorf("got %q", got)
		}
	})
	t.Run("bidirectional", func(t *testing.T) {
		s := open(t, "/t.T/Chat", grpc.StreamDesc{ClientStreams: true, ServerStreams: true})
		for _, text := range []string{"a", strings.Repeat("b", 1<<20)} {
			send(t, s, text)
			if got := recv(t, s); got != text {
				t.Errorf("echo of %d bytes returned %d", len(text), len(got))
			}
		}
		if err := s.CloseSend(); err != nil {
			t.Fatal(err)
		}
		end(t, s)
		if header, err := s.Header(); err != nil || header.Get("content-type") == nil {
			t.Errorf("header = %v, %v", header, err)
		}
	})
	t.Run("send after the end", func(t *testing.T) {
		s := open(t, "/t.T/None", grpc.StreamDesc{ClientStreams: true, ServerStreams: true})
		if err := s.RecvMsg(&msg{}); status.Code(err) != codes.Unimplemented {
			t.Fatalf("%v", err)
		}
		if err := s.SendMsg(&msg{}); err != io.EOF {
			t.Errorf("SendMsg = %v, want EOF", err)
		}
	})
}

func TestCancelAndDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := conn(t).Invoke(ctx, "/t.T/Wait", &msg{}, &msg{}); status.Code(err) != codes.DeadlineExceeded {
		t.Errorf("deadline: %v", err)
	}

	ctx, cancel = context.WithCancel(t.Context())
	s, err := conn(t).NewStream(ctx, &grpc.StreamDesc{ClientStreams: true, ServerStreams: true}, "/t.T/Chat")
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(20*time.Millisecond, cancel)
	if err := s.RecvMsg(&msg{}); status.Code(err) != codes.Canceled {
		t.Errorf("cancel: %v", err)
	}
	if _, err := conn(t).NewStream(ctx, &grpc.StreamDesc{}, "/t.T/Echo"); status.Code(err) != codes.Canceled {
		t.Errorf("new stream of a canceled context: %v", err)
	}
}

func TestMaxRecv(t *testing.T) {
	c := grpcbridge.New(grpc.NewServer(grpc.UnknownServiceHandler(serve)), 8, discard)
	err := c.Invoke(t.Context(), "/t.T/Echo", wrapperspb.String(strings.Repeat("a", 64)), &msg{})
	if status.Code(err) != codes.ResourceExhausted {
		t.Errorf("%v", err)
	}
}

// Unary calls made through a stream report the same outcomes as Invoke.
func TestUnaryStream(t *testing.T) {
	for method, want := range map[string]codes.Code{"/t.T/Echo": codes.OK, "/t.T/Fail": codes.FailedPrecondition} {
		s, err := conn(t).NewStream(t.Context(), &grpc.StreamDesc{}, method)
		if err != nil {
			t.Fatal(err)
		}
		if s.Context().Err() != nil {
			t.Fatal(s.Context().Err())
		}
		if err := s.SendMsg(wrapperspb.String("x")); err != nil {
			t.Fatal(err)
		}
		if err := s.SendMsg(&msg{}); status.Code(err) != codes.Internal {
			t.Errorf("a second message: %v", err)
		}
		if err := s.CloseSend(); err != nil {
			t.Fatal(err)
		}
		if err := s.RecvMsg(&msg{}); status.Code(err) != want {
			t.Errorf("%s: %v", method, err)
		}
		header, err := s.Header()
		if err != nil || want == codes.OK && header == nil {
			t.Errorf("%s: header %v, %v", method, header, err)
		}
	}
	if err := conn(t).Invoke(t.Context(), "/t.T/Echo", "not a message", &msg{}); status.Code(err) != codes.Internal {
		t.Errorf("a request that cannot be encoded: %v", err)
	}
	if err := conn(t).Invoke(t.Context(), "/t.T/Echo", &msg{}, "not a message"); status.Code(err) != codes.Internal {
		t.Errorf("a reply that cannot be decoded: %v", err)
	}
}

func TestBrokenHandlers(t *testing.T) {
	for name, c := range map[string]struct {
		handler http.HandlerFunc
		want    codes.Code
	}{
		"panic":    {func(http.ResponseWriter, *http.Request) { panic("boom") }, codes.Internal},
		"abort":    {func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }, codes.Internal},
		"silent":   {func(http.ResponseWriter, *http.Request) {}, codes.Internal},
		"not grpc": {func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", 503) }, codes.Unavailable},
		"truncated": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/grpc")
			_, _ = w.Write([]byte{0, 0, 0, 0, 9, 1})
		}, codes.Internal},
		"status beyond int32": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/grpc")
			w.Header().Set("Grpc-Status", "4294967295")
		}, codes.Internal},
	} {
		t.Run(name, func(t *testing.T) {
			err := grpcbridge.New(c.handler, 0, discard).Invoke(t.Context(), "/t.T/X", &msg{}, &msg{})
			if status.Code(err) != c.want {
				t.Errorf("%v, want %v", err, c.want)
			}
		})
	}
}
