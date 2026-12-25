package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/luminyra/dove"
	dovenats "github.com/luminyra/dove/nats"
	murmur "github.com/luminyra/murmur/sdk"
	tillevent "github.com/luminyra/till/event"
	till "github.com/luminyra/till/sdk"
	wardevent "github.com/luminyra/ward/event"
	ward "github.com/luminyra/ward/sdk"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// The app's account at NATS, the consumer it reads each stream with, and the
// inbox that it gets its answers on.
const natsApp = "scribe"

// natsStreams are the streams that the app reads its own events from, with
// the filter of those.
func natsStreams(app string) map[string]string {
	return map[string]string{"WARD_EVENTS": ward.Subjects("", app), "TILL_EVENTS": till.Subjects("", app), postStream: murmur.Subjects("", app)}
}

// postStream is read by the app itself, and the others by the listener.
const postStream = "MURMUR_EVENTS"

// accounts writes NATS's configuration: the services connect without an
// account, as one that may do all, and app, once it has an ID, as one that
// reads its own events alone.
//
// What JetStream delivers is what a consumer filters, whatever the app may
// subscribe to. So the permission that counts is the one to create the
// consumer, which names the filter, and nothing may be granted that creates
// one without.
func (p *platform) accounts(app string) error {
	users := "    { user: services, password: services }\n"
	if app != "" {
		publish, subscribe := []string{}, []string{"_INBOX." + natsApp + ".>"}
		for stream, filter := range natsStreams(app) {
			sum := sha256.Sum256(fmt.Appendf(nil, "%d:%s", len(stream), stream))
			meta := "KV_DOVE_META_" + hex.EncodeToString(sum[:])[:16] // where dove counts rejected deliveries
			publish = append(publish,
				"$JS.API.CONSUMER.CREATE."+stream+"."+natsApp+"."+filter,
				"$JS.API.CONSUMER.INFO."+stream+"."+natsApp,
				"$JS.API.CONSUMER.MSG.NEXT."+stream+"."+natsApp,
				"$JS.ACK."+stream+"."+natsApp+".>",
				"$JS.API.STREAM.INFO."+meta, "$JS.API.DIRECT.GET."+meta+".>")
		}
		list := func(subjects []string) string { return `["` + strings.Join(subjects, `", "`) + `"]` }
		users += fmt.Sprintf("    { user: %s, password: %q, permissions: { publish: { allow: %s }, subscribe: { allow: %s } } }\n",
			natsApp, p.secrets["NATS_APP"], list(publish), list(subscribe))
	}
	return os.WriteFile(p.path("state", "nats", "nats.conf"), []byte("http_port: 8222\njetstream { store_dir: /data }\nno_auth_user: services\nauthorization {\n  users: [\n"+users+"  ]\n}\n"), 0o644)
}

// quiet takes the word of a stream not made yet and of a server restarted.
var quiet = slog.New(slog.DiscardHandler)

// listener is a backend of the app's that reads the app's events from NATS.
type listener struct {
	nc        *nats.Conn
	js        jetstream.JetStream
	denied    chan string
	seen      dove.DedupStore
	consumers []*dove.Consumer
	mu        sync.Mutex
	got       []heardEvent
}

// heardEvent is one event as the listener handled it.
type heardEvent struct{ stream, id, typ, app, user string }

func (s *suite) listener() (*listener, error) {
	l := &listener{denied: make(chan string, 64)}
	var err error
	if l.seen, err = dove.NewMemoryDedup(10_000); err != nil {
		return nil, err
	}
	l.nc, err = dovenats.Connect(dovenats.Connection{URL: fmt.Sprintf("nats://127.0.0.1:%d", portNATS)}, dovenats.ConnectOptions{Name: natsApp, Logger: quiet, Options: []nats.Option{
		nats.UserInfo(natsApp, s.secrets["NATS_APP"]), nats.CustomInboxPrefix("_INBOX." + natsApp), nats.ReconnectWait(100 * time.Millisecond),
		nats.ErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) {
			if errors.Is(err, nats.ErrPermissionViolation) {
				select {
				case l.denied <- err.Error():
				default:
				}
			}
		}),
	}})
	if err != nil {
		return nil, err
	}
	l.js, err = jetstream.New(l.nc)
	return l, err
}

// start reads both streams, from where the consumers stand.
func (l *listener) start(ctx context.Context, app string) error {
	record := func(stream, id, typ, app, user string) error {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.got = append(l.got, heardEvent{stream, id, typ, app, user})
		return nil
	}
	// A server that went away before it knew of an acknowledgement sends the
	// event again: the receiver drops it by its ID.
	cfg := dove.ConsumerConfig{Logger: quiet, Middleware: []dove.Middleware{dove.Dedup(l.seen, dove.DedupConfig{})}}
	for stream, filter := range natsStreams(app) {
		if stream == postStream {
			continue
		}
		src, err := dovenats.NewSubscriber(dovenats.Config{JS: l.js, Stream: stream}, dovenats.Subscription{Topic: filter, Group: natsApp, Durable: natsApp}, dovenats.SubscriberOptions{Logger: quiet})
		if err != nil {
			return err
		}
		c := ward.NewConsumer(src, ward.Events{User: func(_ context.Context, m wardevent.Message[wardevent.UserData]) error {
			return record(stream, m.ID, string(m.Type), m.Data.AppID, m.Data.UserID)
		}}, cfg)
		if stream == "TILL_EVENTS" {
			c = till.NewConsumer(src, till.Events{PaymentSucceeded: func(_ context.Context, m tillevent.Message[tillevent.PaymentData]) error {
				return record(stream, m.ID, string(m.Type), m.Data.AppID, m.Data.UserID)
			}}, cfg)
		}
		if err := c.Start(ctx); err != nil {
			return err
		}
		l.consumers = append(l.consumers, c)
	}
	return nil
}

func (l *listener) stop() (err error) {
	for _, c := range l.consumers {
		err = errors.Join(err, c.Close())
	}
	l.consumers = nil
	return err
}

func (l *listener) heard() []heardEvent {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]heardEvent(nil), l.got...)
}

// toldOnce waits until the listener has heard of typ about user, and fails when
// it heard so more than once, or of any event of another app.
func (s *suite) toldOnce(l *listener, typ, user string) error {
	err := eventually(s.ctx, 30*time.Second, func() error {
		for _, e := range l.heard() {
			if e.typ == typ && e.user == user {
				return nil
			}
		}
		return fmt.Errorf("no %s of %s", typ, user)
	})
	return errors.Join(err, l.clean(s.app))
}

func (l *listener) clean(app string) (err error) {
	ids := map[string]int{}
	for _, e := range l.heard() {
		if ids[e.id]++; ids[e.id] == 2 {
			err = errors.Join(err, fmt.Errorf("%s %s came twice", e.typ, e.id))
		}
		if e.app != app {
			err = errors.Join(err, fmt.Errorf("%s of the app %s", e.typ, e.app))
		}
	}
	return err
}

// register makes a user of app at ward, who does not sign in, and returns
// their ID.
func (s *suite) register(app, name string) (string, error) {
	a, err := must(s.ctx, 200, "POST", local(portWardHTTP, "/v1/apps/"+app+"/users"), s.admin(), map[string]string{"email": name + "@example.test"})
	id := a.str("userId")
	if err == nil && id == "" {
		err = fmt.Errorf("ward made no user: %s", a)
	}
	return id, err
}

// again sends every message of a stream once more, as a service does that
// crashed before it knew that NATS had them.
func again(ctx context.Context, js jetstream.JetStream, name string) (uint64, error) {
	stream, err := js.Stream(ctx, name)
	if err != nil {
		return 0, err
	}
	info := stream.CachedInfo().State
	for seq := info.FirstSeq; seq <= info.LastSeq; seq++ {
		m, err := stream.GetMsg(ctx, seq)
		if err != nil {
			return 0, err
		}
		msg := &nats.Msg{Subject: m.Subject, Data: m.Data, Header: m.Header}
		msg.Header.Del(jetstream.MsgIDHeader) // the stream itself would drop it
		if _, err := js.PublishMsg(ctx, msg); err != nil {
			return 0, err
		}
	}
	return info.Msgs, nil
}

func (s *suite) events() {
	services, err := nats.Connect(fmt.Sprintf("nats://127.0.0.1:%d", portNATS), nats.MaxReconnects(-1), nats.ReconnectWait(100*time.Millisecond))
	var l *listener
	if err == nil {
		defer services.Close()
		l, err = s.listener()
	}
	if err != nil {
		s.check("the app connects to NATS", func() (string, error) { return "", err })
		return
	}
	defer l.nc.Close()
	defer l.stop()
	all, _ := jetstream.New(services)
	var other string
	s.check("the app hears its own events, and no other app's", func() (string, error) {
		a, err := must(s.ctx, 200, "POST", local(portWardHTTP, "/v1/apps"), s.admin(), map[string]string{"name": "Other"})
		if err != nil {
			return "", err
		}
		other = a.str("appId")
		_, err = s.register(other, "olga")
		if err := errors.Join(err, l.start(s.ctx, s.app)); err != nil {
			return "", err
		}
		eve, err := s.register(s.app, "eve")
		if err != nil {
			return "", err
		}
		_, err = s.register(other, "oscar")
		_, err2 := s.buy(s.ada, "usd-5", 5_000_000)
		if err := errors.Join(err, err2, s.toldOnce(l, "user.created", eve), s.toldOnce(l, "payment.succeeded", s.ada.id)); err != nil {
			return "", err
		}
		// They are in the stream, or their absence would prove nothing.
		theirs := 0
		err = eventually(s.ctx, 20*time.Second, func() error {
			stream, err := all.Stream(s.ctx, "WARD_EVENTS")
			if err != nil {
				return err
			}
			info, err := stream.Info(s.ctx, jetstream.WithSubjectFilter(ward.Subjects("", other)))
			if err != nil {
				return err
			}
			theirs = 0
			for _, n := range info.State.Subjects {
				theirs += int(n)
			}
			if theirs < 2 {
				return fmt.Errorf("%d events of the other app in the stream", theirs)
			}
			return nil
		})
		return fmt.Sprintf("%d of its own; %d of the other app stay in ward's stream", len(l.heard()), theirs), errors.Join(err, l.clean(s.app))
	})
	s.check("NATS refuses the app every other way", func() (string, error) {
		for len(l.denied) > 0 {
			<-l.denied
		}
		var failed error
		n := 0
		refused := func(what string, do func(context.Context) error) {
			n++
			ctx, cancel := context.WithTimeout(s.ctx, 200*time.Millisecond)
			defer cancel()
			if do(ctx) == nil {
				failed = errors.Join(failed, errors.New(what+": allowed"))
				return
			}
			select {
			case <-l.denied:
			case <-time.After(5 * time.Second):
				failed = errors.Join(failed, errors.New(what+": failed, but was not refused"))
			}
		}
		for _, filter := range []string{"", ward.Subjects("", ""), ward.Subjects("", other), wardevent.Filter("", "", "user.deleted")} {
			refused("a consumer of "+filter, func(ctx context.Context) error {
				_, err := l.js.CreateOrUpdateConsumer(ctx, "WARD_EVENTS", jetstream.ConsumerConfig{Durable: natsApp, FilterSubject: filter})
				return err
			})
		}
		for _, subject := range []string{ward.Subjects("", ""), ward.Subjects("", other), "_INBOX.>", ">"} {
			refused("a subscription to "+subject, func(ctx context.Context) error {
				sub, err := l.nc.SubscribeSync(subject)
				if err == nil {
					_, err = sub.NextMsgWithContext(ctx)
				}
				return err
			})
		}
		refused("an event of its own making", func(ctx context.Context) error {
			_, err := l.js.Publish(ctx, wardevent.Subject("", s.app, wardevent.UserDeleted), []byte("{}"))
			return err
		})
		return fmt.Sprintf("%d ways", n), failed
	})
	s.check("away, over a restart and every event sent twice", func() (string, error) {
		if err := l.stop(); err != nil {
			return "", err
		}
		away, err := s.register(s.app, "fay")
		if err != nil {
			return "", err
		}
		if err := eventually(s.ctx, 20*time.Second, func() error {
			stream, err := all.Stream(s.ctx, "WARD_EVENTS")
			if err != nil {
				return err
			}
			m, err := stream.GetLastMsgForSubject(s.ctx, wardevent.Subject("", s.app, wardevent.UserCreated))
			if err == nil && !strings.Contains(string(m.Data), away) {
				err = errors.New("the event is not in the stream")
			}
			return err
		}); err != nil {
			return "", err
		}
		sent := uint64(0)
		for _, name := range []string{"WARD_EVENTS", "TILL_EVENTS"} {
			n, err := again(s.ctx, all, name)
			if err != nil {
				return "", err
			}
			sent += n
		}
		if _, err := s.compose("restart", "-t", "3", "nats"); err != nil {
			return "", err
		}
		if err := errors.Join(l.start(s.ctx, s.app), s.toldOnce(l, "user.created", away)); err != nil {
			return "", err
		}
		return fmt.Sprintf("%d events again; the app handled none twice and missed none", sent), l.drained(s.ctx, all, s.app)
	})
	s.check("NATS restarts under the app's consumers", func() (string, error) {
		if _, err := s.compose("restart", "-t", "3", "nats"); err != nil {
			return "", err
		}
		gus, err := s.register(s.app, "gus")
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("%d events in all, each once", len(l.heard())+1), errors.Join(s.toldOnce(l, "user.created", gus), l.drained(s.ctx, all, s.app))
	})
}

// drained waits until the app's consumers are through their streams, and
// fails unless it handled every event of the app's in them, each once.
func (l *listener) drained(ctx context.Context, js jetstream.JetStream, app string) error {
	want := map[string]bool{}
	for name, filter := range natsStreams(app) {
		if name == postStream {
			continue
		}
		stream, err := js.Stream(ctx, name)
		if err != nil {
			return err
		}
		if err := eventually(ctx, 30*time.Second, func() error {
			c, err := stream.Consumer(ctx, natsApp)
			if err != nil {
				return err
			}
			if i := c.CachedInfo(); i.NumPending > 0 || i.NumAckPending > 0 {
				return fmt.Errorf("%s: %d events to go", name, i.NumPending+uint64(i.NumAckPending))
			}
			return nil
		}); err != nil {
			return err
		}
		prefix := strings.TrimSuffix(filter, ">")
		stream, err = js.Stream(ctx, name)
		if err != nil {
			return err
		}
		for seq := stream.CachedInfo().State.FirstSeq; seq <= stream.CachedInfo().State.LastSeq; seq++ {
			m, err := stream.GetMsg(ctx, seq)
			if err != nil {
				return err
			}
			if typ, ok := strings.CutPrefix(m.Subject, prefix); ok && (strings.HasPrefix(typ, "user.") || typ == string(tillevent.PaymentSucceeded)) {
				want[m.Header.Get("Dove-Id")] = true
			}
		}
	}
	got := map[string]bool{}
	for _, e := range l.heard() {
		got[e.id] = true
	}
	for id := range want {
		if !got[id] {
			return fmt.Errorf("the event %s was missed", id)
		}
	}
	return errors.Join(same("events", len(got), len(want)), l.clean(app))
}
