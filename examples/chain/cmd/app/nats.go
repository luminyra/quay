package main

import (
	"context"
	"log/slog"
	"math"
	"time"

	"github.com/luminyra/dove"
	dovenats "github.com/luminyra/dove/nats"
	murmur "github.com/luminyra/murmur/sdk/go"
	"github.com/luminyra/resil"
	"github.com/nats-io/nats.go"
)

// natsConfig is the app's account at NATS. All that it may do there is read
// the app's own events, from the consumers that the platform made for it,
// which have the account's name.
type natsConfig struct{ url, account, password string }

// hearPosts gives murmur's events of the app to e until ctx ends. Only this
// function knows how the app reads events.
func hearPosts(ctx context.Context, cfg natsConfig, appID string, e murmur.Events) error {
	nc, err := dovenats.Connect(dovenats.Connection{URL: cfg.url}, dovenats.ConnectOptions{Name: cfg.account,
		Options: []nats.Option{nats.UserInfo(cfg.account, cfg.password)}})
	if err != nil {
		return err
	}
	defer nc.Close()
	e.AppID = appID
	// An event is never given up on: the files of a post would stay for good.
	// The platform's consumers wait for an answer as long as AckWait says.
	c, err := dovenats.NewGrantConsumer(nc, dovenats.Grant{Stream: "MURMUR_EVENTS", Consumer: cfg.account, AckWait: 10 * time.Second}, e.Dove(),
		dove.ConsumerConfig{MaxAttempts: math.MaxInt32, HandlerTimeout: postTimeout,
			Backoff: resil.Retry{Delay: 500 * time.Millisecond, MaxDelay: time.Minute, Multiplier: 2}, Logger: slog.Default()})
	if err != nil {
		return err
	}
	if err := c.Start(ctx); err != nil {
		return err
	}
	<-ctx.Done()
	stopping, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return c.Shutdown(stopping)
}
