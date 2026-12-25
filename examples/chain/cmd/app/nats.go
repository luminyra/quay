package main

import (
	"context"
	"log/slog"
	"math"
	"time"

	"github.com/luminyra/dove"
	dovenats "github.com/luminyra/dove/nats"
	murmur "github.com/luminyra/murmur/sdk"
	"github.com/luminyra/resil"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// natsConfig is the app's account at NATS, which may read the app's own events
// alone. The account's name is that of its consumers and its inbox too, as
// its permissions say.
type natsConfig struct{ url, account, password string }

// hearPosts gives murmur's events of the app to e until ctx ends. Only this
// function knows how the app reads events.
func hearPosts(ctx context.Context, cfg natsConfig, appID string, e murmur.Events) error {
	nc, err := dovenats.Connect(dovenats.Connection{URL: cfg.url}, dovenats.ConnectOptions{Name: cfg.account,
		Options: []nats.Option{nats.UserInfo(cfg.account, cfg.password), nats.CustomInboxPrefix("_INBOX." + cfg.account)}})
	if err != nil {
		return err
	}
	defer nc.Close()
	js, err := jetstream.New(nc)
	if err != nil {
		return err
	}
	src, err := dovenats.NewSubscriber(dovenats.Config{JS: js, Stream: "MURMUR_EVENTS"},
		dovenats.Subscription{Topic: murmur.Subjects("", appID), Group: cfg.account, Durable: cfg.account}, dovenats.SubscriberOptions{})
	if err != nil {
		return err
	}
	// An event is never given up on: the files of a post would stay for good.
	c := murmur.NewConsumer(src, e, dove.ConsumerConfig{MaxAttempts: math.MaxInt32, HandlerTimeout: postTimeout,
		Backoff: resil.Retry{Delay: 500 * time.Millisecond, MaxDelay: time.Minute, Multiplier: 2}, Logger: slog.Default()})
	if err := c.Start(ctx); err != nil {
		return err
	}
	<-ctx.Done()
	stopping, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return c.Shutdown(stopping)
}
