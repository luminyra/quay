package app

import (
	"context"
	"log/slog"
	"net"
	"strings"
	"testing"

	"github.com/luminyra/quay/internal/config"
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
	_, _, err = counters(context.Background(), store, slog.New(slog.DiscardHandler))
	if err == nil || !strings.HasPrefix(err.Error(), "shared_store.nats: ") {
		t.Errorf("error = %v", err)
	}
}
