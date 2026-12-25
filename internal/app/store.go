package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/luminyra/quay/internal/config"
	"github.com/luminyra/resil"
	resilnats "github.com/luminyra/resil/nats"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// counters connects to the shared store. The caller closes it with the
// returned function.
func counters(ctx context.Context, s *config.SharedStore, logger *slog.Logger) (resil.CounterStore, func(), error) {
	n := s.NATS
	nc, err := connect(n.URL, logger)
	if err != nil {
		return nil, nil, fmt.Errorf("shared_store.nats: %w", err)
	}
	js, err := jetstream.New(nc)
	if err == nil {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		var store *resilnats.CounterStore
		window := n.MaxWindow
		if window == 0 {
			window = config.DefaultMaxWindow
		}
		store, err = resilnats.NewCounterStore(ctx, resilnats.CounterConfig{
			JetStream: js, Stream: n.Stream, Replicas: n.Replicas, Memory: n.Memory, MaxWindow: window,
		})
		if err == nil {
			return store, nc.Close, nil
		}
	}
	nc.Close()
	return nil, nil, fmt.Errorf("shared_store.nats: %w", err)
}

// connect opens the connection of the shared store. No error quotes address, which
// may hold a password.
func connect(address string, logger *slog.Logger, opts ...nats.Option) (*nats.Conn, error) {
	// Reconnecting never gives up, not even when NATS refuses the
	// credentials, as during a rotation: limits fall back to each replica's
	// own meanwhile.
	malformed := errors.New("url: is malformed: want nats://host:4222, or several separated by commas")
	for server := range strings.SplitSeq(address, ",") {
		// The client would look up a word alone, which may be a password in the
		// wrong place, and its error would tell it.
		if server = strings.TrimSpace(server); server != "" && !strings.Contains(server, ":") {
			return nil, malformed
		}
	}
	nc, err := nats.Connect(address, append([]nats.Option{
		nats.Name("quay"), nats.MaxReconnects(-1), nats.IgnoreAuthErrorAbort(),
		nats.ReconnectHandler(func(*nats.Conn) { logger.Info("shared store reconnected") }),
		nats.DisconnectErrHandler(func(_ *nats.Conn, err error) {
			if err != nil { // nil when quay itself closes
				logger.Warn("shared store disconnected", slog.Any("error", err))
			}
		}),
	}, opts...)...)
	if _, ok := errors.AsType[*url.Error](err); ok {
		return nil, malformed
	}
	return nc, err
}
