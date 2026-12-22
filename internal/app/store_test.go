package app

import (
	"bufio"
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/luminyra/quay/internal/config"
	"github.com/nats-io/nats.go"
)

func TestCountersUnreachable(t *testing.T) {
	// A port that accepts and closes is not a NATS server.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	store := &config.SharedStore{NATS: &config.NATSStore{URL: "nats://" + l.Addr().String()}}
	_, _, err = counters(t.Context(), store, slog.New(slog.DiscardHandler))
	if err == nil || !strings.HasPrefix(err.Error(), "shared_store.nats: ") {
		t.Errorf("error = %v", err)
	}
}

// NATS refuses the credentials a few times, as during a rotation: the client
// closes the connection for good at the second refusal unless told not to.
func TestConnectSurvivesRefusedCredentials(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for n := 1; ; n++ {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_, _ = io.WriteString(c, "INFO {\"server_id\":\"x\",\"version\":\"2.12.0\",\"max_payload\":1048576}\r\n")
			for in := bufio.NewScanner(c); in.Scan(); {
				if in.Text() != "PING" {
					continue
				}
				if n > 1 && n < 5 {
					_, _ = io.WriteString(c, "-ERR 'Authorization Violation'\r\n")
					break
				}
				_, _ = io.WriteString(c, "PONG\r\n")
				if n == 1 {
					break
				}
			}
			if n < 5 {
				_ = c.Close()
			} else {
				defer c.Close()
			}
		}
	}()
	back := make(chan struct{})
	closed := make(chan struct{})
	nc, err := connect("nats://"+l.Addr().String(), slog.New(slog.DiscardHandler), nats.ReconnectWait(time.Millisecond), nats.ReconnectJitter(0, 0),
		nats.ReconnectHandler(func(*nats.Conn) { close(back) }), nats.ClosedHandler(func(*nats.Conn) { close(closed) }))
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	select {
	case <-back:
	case <-closed:
		t.Fatal("the connection was closed for good")
	case <-time.After(10 * time.Second):
		t.Fatal("not reconnected")
	}
}
