package main

import (
	"context"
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

const (
	// natsApp is the app's user at NATS, and the consumer it reads each stream
	// with.
	natsApp = "scribe"
	// ackWait is short, for the events that a check takes and leaves.
	ackWait = 10 * time.Second
)

// natsStreams are the streams that the app reads its own events from, with
// the filter of those.
func natsStreams(app string) map[string]string {
	return map[string]string{"WARD_EVENTS": ward.Subjects("", app), "TILL_EVENTS": till.Subjects("", app), postStream: murmur.Subjects("", app)}
}

// postStream is read by the app itself, and the others by the listener.
const postStream = "MURMUR_EVENTS"

// accounts writes NATS's configuration: the services connect without a
// password, to the account that has the streams, and app, once it has an ID,
// to one of its own. All that this shares with the other are the consumers
// that grant makes, to take their messages and to acknowledge them.
func (p *platform) accounts(app string) error {
	var exports, imports, publish []string
	account := ""
	if app != "" {
		for stream := range natsStreams(app) {
			next, ack := "CONSUMER.MSG.NEXT."+stream+"."+natsApp, "$JS.ACK."+stream+"."+natsApp+".>"
			exports = append(exports, fmt.Sprintf("{ service: %q, response_type: stream, accounts: [APP] }", "$JS.API."+next), fmt.Sprintf("{ service: %q, accounts: [APP] }", ack))
			imports = append(imports, fmt.Sprintf("{ service: { account: PLATFORM, subject: %q }, to: %q }", "$JS.API."+next, dovenats.DefaultGrantPrefix+"."+next), fmt.Sprintf("{ service: { account: PLATFORM, subject: %q } }", ack))
			publish = append(publish, dovenats.DefaultGrantPrefix+"."+next, ack)
		}
		account = fmt.Sprintf(`  APP {
    limits: { max_connections: 4, max_subscriptions: 100, max_payload: 4KB }
    imports: [ %s ]
    users: [ { user: %s, password: %q, permissions: { publish: { allow: ["%s"] }, subscribe: { allow: ["_INBOX.>"] } } } ]
  }
`, strings.Join(imports, ", "), natsApp, p.secrets["NATS_APP"], strings.Join(publish, `", "`))
	}
	return os.WriteFile(p.path("state", "nats", "nats.conf"), fmt.Appendf(nil, `http_port: 8222
jetstream { store_dir: /data }
no_auth_user: services
accounts {
  PLATFORM {
    jetstream: enabled
    users: [ { user: services, password: services } ]
    exports: [ %s ]
  }
%s}
`, strings.Join(exports, ", "), account), 0o644)
}

// grant makes the app's consumers in the streams, each over the app's own
// events, as the operator of the platform: the app may not. A service makes
// its stream with its first event, so this makes those that are not there yet.
func grant(ctx context.Context, app string, streams ...string) error {
	nc, err := nats.Connect(fmt.Sprintf("nats://127.0.0.1:%d", portNATS))
	if err != nil {
		return err
	}
	defer nc.Close()
	js, err := jetstream.New(nc)
	if err != nil {
		return err
	}
	for _, stream := range streams {
		filter := natsStreams(app)[stream]
		all := strings.TrimSuffix(filter, app+".>") + ">"
		err := dovenats.EnsureStream(ctx, js, jetstream.StreamConfig{Name: stream, Subjects: []string{all}})
		if err == nil {
			_, err = js.CreateOrUpdateConsumer(ctx, stream, jetstream.ConsumerConfig{
				Durable: natsApp, FilterSubject: filter, AckPolicy: jetstream.AckExplicitPolicy, AckWait: ackWait,
				MaxAckPending: 256, MaxWaiting: 16, MaxRequestBatch: 64, MaxRequestExpires: time.Minute,
			})
		}
		if err != nil {
			return fmt.Errorf("consumer of %s: %w", stream, err)
		}
	}
	return nil
}

// quiet takes the word of a stream not made yet and of a server restarted.
var quiet = slog.New(slog.DiscardHandler)

// listener is a backend of the app's that reads the app's events from NATS.
type listener struct {
	nc        *nats.Conn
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
		nats.UserInfo(natsApp, s.secrets["NATS_APP"]), nats.ReconnectWait(100 * time.Millisecond),
		nats.ErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) {
			if errors.Is(err, nats.ErrPermissionViolation) {
				select {
				case l.denied <- err.Error():
				default:
				}
			}
		}),
	}})
	return l, err
}

// start reads ward's and till's streams, from where the consumers stand.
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
	for stream, handler := range map[string]dove.Handler{
		"WARD_EVENTS": ward.Events{AppID: app, User: func(_ context.Context, m wardevent.Message[wardevent.UserData]) error {
			return record("WARD_EVENTS", m.ID, string(m.Type), m.Data.AppID, m.Data.UserID)
		}}.Dove(),
		"TILL_EVENTS": till.Events{AppID: app, PaymentSucceeded: func(_ context.Context, m tillevent.Message[tillevent.PaymentData]) error {
			return record("TILL_EVENTS", m.ID, string(m.Type), m.Data.AppID, m.Data.UserID)
		}}.Dove(),
	} {
		c, err := dovenats.NewGrantConsumer(l.nc, dovenats.Grant{Stream: stream, Consumer: natsApp, AckWait: ackWait}, handler, cfg)
		if err != nil {
			return err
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
		if errors.Is(err, jetstream.ErrMsgNotFound) {
			continue // a check took it out
		}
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
		if err := errors.Join(err, grant(s.ctx, s.app, "WARD_EVENTS", "TILL_EVENTS"), l.start(s.ctx, s.app)); err != nil {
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
		request := func(subject string) func(context.Context) error {
			return func(ctx context.Context) error {
				_, err := l.nc.RequestWithContext(ctx, subject, []byte(`{}`))
				return err
			}
		}
		for _, call := range []string{
			"CONSUMER.CREATE.WARD_EVENTS." + natsApp, "CONSUMER.CREATE.WARD_EVENTS." + natsApp + "." + ward.Subjects("", s.app), "CONSUMER.INFO.WARD_EVENTS." + natsApp,
			"STREAM.INFO.WARD_EVENTS", "STREAM.MSG.GET.WARD_EVENTS", "CONSUMER.MSG.NEXT.WARD_EVENTS.other",
		} {
			refused(call, request("$JS.API."+call))
			refused(call+" as granted", request(dovenats.DefaultGrantPrefix+"."+call))
		}
		for _, subject := range []string{ward.Subjects("", ""), ward.Subjects("", other), ">"} {
			refused("a subscription to "+subject, func(ctx context.Context) error {
				sub, err := l.nc.SubscribeSync(subject)
				if err == nil {
					_, err = sub.NextMsgWithContext(ctx)
				}
				return err
			})
		}
		refused("an event of its own making", func(ctx context.Context) error {
			return request(wardevent.Subject("", s.app, wardevent.UserDeleted))(ctx)
		})
		return fmt.Sprintf("%d ways", n), failed
	})
	s.check("what the app is sent does not come into a stream", func() (string, error) {
		stream, err := all.Stream(s.ctx, "WARD_EVENTS")
		if err != nil {
			return "", err
		}
		if err := l.stop(); err != nil {
			return "", err
		}
		if _, err := s.register(s.app, "gil"); err != nil {
			return "", err
		}
		before, err := stream.Info(s.ctx)
		if err != nil {
			return "", err
		}
		// NATS sends an event to the reply subject of whoever asks for it. The
		// app names that of an event of the other app, and one of its own.
		for _, reply := range []string{wardevent.Subject("", other, wardevent.UserDeleted), wardevent.Subject("", s.app, wardevent.UserDeleted)} {
			if err := l.nc.PublishRequest(dovenats.DefaultGrantPrefix+".CONSUMER.MSG.NEXT.WARD_EVENTS."+natsApp, reply, []byte(`{"batch":5,"expires":2000000000}`)); err != nil {
				return "", err
			}
		}
		time.Sleep(3 * time.Second)
		after, err := stream.Info(s.ctx)
		if err != nil {
			return "", err
		}
		// ward's own events, which come in meanwhile, are of the type that
		// their subject says; gil's is not one of a deletion.
		for seq := before.State.LastSeq + 1; seq <= after.State.LastSeq; seq++ {
			m, err := stream.GetMsg(s.ctx, seq)
			if err != nil {
				return "", err
			}
			typ, err := wardevent.TypeOf(m.Data)
			if err != nil || !strings.HasSuffix(m.Subject, "."+string(typ)) {
				return "", errors.Join(err, fmt.Errorf("the app made an event: %s of type %q", m.Subject, typ))
			}
		}
		return "2 ways", nil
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
			if errors.Is(err, jetstream.ErrMsgNotFound) {
				continue
			}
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
