package main

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	lark "github.com/luminyra/lark/event"
	"github.com/luminyra/moor"
	murmur "github.com/luminyra/murmur/event"
	tillevent "github.com/luminyra/till/event"
	wardevent "github.com/luminyra/ward/event"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

const chatURL = "http://127.0.0.1:27211/v1/conversations"

// missed is what a service does when NATS is away as it starts, when ward
// deletes a machine or somebody it never heard of, and when an event comes
// that it does not know.
func (s *suite) missed() {
	if s.pia == nil {
		return
	}
	s.check("till, crate and murmur start without NATS", s.withoutNATS)
	s.check("ward deletes an agent: out of its chat, disconnected", s.agentDeleted)
	s.check("mast takes reports and new types, and drops none", s.reported)
	s.check("deletions that five services missed are made up for", s.catchUp)
}

// withoutNATS starts the services that publish events while NATS is stopped,
// and has them work. Their events follow once it is back.
func (s *suite) withoutNATS() (string, error) {
	names := []string{"till", "crate", "murmur"}
	for _, n := range names {
		if err := s.stop(n, term); err != nil {
			return "", err
		}
	}
	if _, err := s.compose("stop", "-t", "3", "nats"); err != nil {
		return "", err
	}
	var failed error
	for _, n := range names {
		failed = errors.Join(failed, s.restart(s.ctx, n))
	}
	var paid answer
	var post string
	var files []file
	if failed == nil {
		var err, err2, err3 error
		paid, err = s.buy(s.ada, "usd-5", 5_000_000)
		files, err2 = s.uploaded(s.pia, "without NATS")
		if err2 == nil {
			post, err3 = s.posted(s.pia, "without-nats", files...)
		}
		failed = errors.Join(err, err2, err3)
	}
	// NATS comes back whatever happened, for the checks after this one.
	if _, err := s.compose("start", "nats"); err != nil || failed != nil {
		return "", errors.Join(failed, err)
	}
	js, done, err := s.streams()
	if err != nil {
		return "", err
	}
	defer done()
	return "a payment, a file and a post meanwhile; the event of each came afterwards", errors.Join(
		eventually(s.ctx, 45*time.Second, func() error { return s.recorded(paid.str("id")) }),
		s.published(js, "CRATE_EVENTS", "crate.events."+s.app+".file.completed", files[0].key),
		s.published(js, "MURMUR_EVENTS", murmur.Subject("", s.app, murmur.PostCreated), post))
}

// streams connects to NATS as a service does.
func (s *suite) streams() (jetstream.JetStream, func(), error) {
	nc, err := nats.Connect(fmt.Sprintf("nats://127.0.0.1:%d", portNATS), nats.RetryOnFailedConnect(true), nats.MaxReconnects(-1), nats.ReconnectWait(100*time.Millisecond))
	if err != nil {
		return nil, nil, err
	}
	js, err := jetstream.New(nc)
	return js, nc.Close, err
}

// published waits for the event on subject, the last one there, that names id.
func (s *suite) published(js jetstream.JetStream, stream, subject, id string) error {
	return eventually(s.ctx, 45*time.Second, func() error {
		all, err := js.Stream(s.ctx, stream)
		if err != nil {
			return err
		}
		m, err := all.GetLastMsgForSubject(s.ctx, subject)
		if err == nil && !strings.Contains(string(m.Data), id) {
			err = fmt.Errorf("the last %s is not of %s", subject, id)
		}
		return err
	})
}

// chats makes a group of owner and members at lark.
func (s *suite) chats(owner *user, name string, members ...string) (string, error) {
	a, err := owner.as(s.ctx, "POST", chatURL+":group", map[string]any{"name": name, "memberIds": members})
	id := a.str("conversationId")
	if err == nil && (a.status != 200 || id == "") {
		err = fmt.Errorf("lark made no group: %s", a)
	}
	return id, err
}

// members are the IDs of who is in a conversation, as u sees it.
func (s *suite) members(u *user, conversation string) ([]string, error) {
	a, err := u.as(s.ctx, "GET", chatURL+"/"+conversation+"/members", nil)
	if err == nil && a.status != 200 {
		err = fmt.Errorf("members: %s", a)
	}
	list, _ := a.get("members").([]any)
	var ids []string
	for _, m := range list {
		ids = append(ids, fmt.Sprint(m.(map[string]any)["userId"]))
	}
	return ids, err
}

// agentDeleted has a machine of the app in a chat and connected to pier, and
// ward delete it.
func (s *suite) agentDeleted() (string, error) {
	tokens, _, err := s.machine("agent")
	if err != nil {
		return "", err
	}
	token, err := tokens.Token(s.ctx)
	if err != nil {
		return "", err
	}
	id, err := subject(token)
	if err != nil {
		return "", err
	}
	conversation, err := s.chats(s.ada, "With an agent", id, s.bob.id)
	if err != nil {
		return "", err
	}
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", portPierTCP), 5*time.Second)
	if err != nil {
		return "", err
	}
	defer c.Close()
	if _, err := c.Write(moor.AppendFrame(nil, moor.Frame{Kind: moor.KindAuth, ID: 1, Payload: []byte(token)})); err != nil {
		return "", err
	}
	frames := bufio.NewReader(c)
	next := func(kind moor.Kind) (moor.Frame, error) {
		_ = c.SetReadDeadline(time.Now().Add(20 * time.Second))
		for {
			f, err := moor.ReadFrame(frames, 1<<20)
			if err != nil || f.Kind == kind {
				return f, err
			}
			if f.Kind == moor.KindClose {
				reason, text := moor.ParseClose(f.Payload)
				return f, fmt.Errorf("pier closed the connection: %d %s", reason, text)
			}
		}
	}
	if _, err := next(moor.KindAuthOK); err != nil {
		return "", fmt.Errorf("the agent connects: %w", err)
	}
	if _, err := must(s.ctx, 200, "POST", local(portWardHTTP, "/v1/machines/"+id+":delete"), bearer(s.secret), map[string]any{}); err != nil {
		return "", err
	}
	f, err := next(moor.KindClose)
	if err != nil {
		return "", fmt.Errorf("the agent stays connected: %w", err)
	}
	reason, text := moor.ParseClose(f.Payload)
	return fmt.Sprintf("pier: %d %s", reason, text), errors.Join(same("the reason", text, "machine deleted"),
		eventually(s.ctx, 20*time.Second, func() error {
			ids, err := s.members(s.ada, conversation)
			slices.Sort(ids)
			want := []string{s.ada.id, s.bob.id}
			slices.Sort(want)
			return errors.Join(err, same("members", strings.Join(ids, " "), strings.Join(want, " ")))
		}))
}

// reported has users report a message and a post, and till tell of a
// subscription that only its customer can cancel and of a type that nobody
// knows yet.
func (s *suite) reported() (string, error) {
	conversation, err := s.chats(s.ada, "Reports", s.bob.id)
	if err != nil {
		return "", err
	}
	sent, err := s.bob.as(s.ctx, "POST", chatURL+"/"+conversation+"/messages", map[string]any{"clientMsgId": "spam-1", "kind": "MESSAGE_KIND_TEXT", "text": "buy now"})
	if err := errors.Join(err, same("bob's message", sent.status, 200)); err != nil {
		return "", err
	}
	a, err := s.ada.as(s.ctx, "POST", chatURL+"/"+conversation+":report", map[string]any{"seqs": []string{sent.str("message", "seq")}, "kind": "spam"})
	if err := errors.Join(err, same("ada's report of it", a.status, 200)); err != nil {
		return "", fmt.Errorf("%w: %s", err, a)
	}
	post, err := s.posted(s.pia, "reported")
	if err != nil {
		return "", err
	}
	a, err = must(s.ctx, 200, "POST", local(portMurmurHTTP, "/v1/feed/posts/"+post+"/reports"), s.asUser(s.bob), map[string]string{"kind": "spam"})
	if err != nil {
		return "", err
	}
	js, done, err := s.streams()
	if err != nil {
		return "", err
	}
	defer done()
	// The fake Stripe has no App Store, of which till tells the first, and a
	// type of the future is not to be had from a till of today: both are
	// published here, as till does.
	const future tillevent.Type = "payout.sent"
	for typ, data := range map[tillevent.Type]any{
		tillevent.SubscriptionCancellationNeeded: tillevent.SubscriptionData{AppID: s.app, UserID: s.ada.id, Subscription: tillevent.Subscription{ID: "sub_chain", CustomerID: s.ada.id, PlanID: "pro"}},
		future:                                   map[string]string{"appId": s.app},
	} {
		body, err := json.Marshal(tillevent.Message[any]{Type: typ, Timestamp: time.Now().UTC(), Data: data})
		if err != nil {
			return "", err
		}
		m := nats.NewMsg(tillevent.Subject("", s.app, typ))
		m.Data = body
		m.Header.Set("Dove-Id", "chain-"+string(typ))
		m.Header.Set(tillevent.HeaderType, string(typ))
		m.Header.Set(tillevent.HeaderApp, s.app)
		if _, err := js.PublishMsg(s.ctx, m); err != nil {
			return "", err
		}
	}
	names := []string{"lark." + string(lark.ReportCreated), "murmur." + string(murmur.ReportCreated), "till." + string(tillevent.SubscriptionCancellationNeeded)}
	// mast subscribes again within half a minute of NATS's last restart.
	if err := eventually(s.ctx, 60*time.Second, func() (failed error) {
		for _, name := range names {
			n, err := s.sql("mast", "SELECT count(*) FROM events WHERE name = '"+name+"'")
			failed = errors.Join(failed, err, same(name+" at mast", n, "1"))
		}
		return failed
	}); err != nil {
		return "", err
	}
	return strings.Join(names, ", ") + "; the log names the unknown one, and no event is skipped", eventually(s.ctx, 20*time.Second, func() error {
		log, err := os.ReadFile(s.path("logs", "mast.log"))
		return errors.Join(err, same("lines of the unknown type", strings.Count(string(log), "platform event type not known to this version"), 1),
			same("lines of skipped events", strings.Count(string(log), "platform event skipped"), 0))
	})
}

// asUser is how the app calls murmur in the place of a user.
func (s *suite) asUser(u *user) map[string]string {
	h := bearer(s.secrets["MURMUR_KEY"])
	h["Murmur-User-Id"] = u.id
	return h
}

// catchUp has ward delete a user while the services that keep something of
// them are stopped, and the event gone by the time they are back, as after a
// week. Each finds it out from ward.
func (s *suite) catchUp() (string, error) {
	zoe, err := s.signUp("zoe", "en")
	if err != nil {
		return "", err
	}
	// Something at each: credit and a request make her a member of weir.
	g, err := s.till("POST", "/v1/customers/"+zoe.id+"/balances/MCU:grant", map[string]any{"amount": 100_000, "idempotencyKey": "zoe", "reason": "Trial"})
	if err := errors.Join(err, same("the grant", g.status, 200)); err != nil {
		return "", err
	}
	request := s.id("chat")
	a, err := s.chat(zoe, request, usual, false)
	if err := errors.Join(err, same("her request", a.status, 200)); err != nil {
		return "", err
	}
	if _, err := s.agreed(zoe, request); err != nil {
		return "", err
	}
	files, err := s.uploaded(zoe, "zoe's")
	if err != nil {
		return "", err
	}
	if _, err := s.posted(zoe, "zoes", files...); err != nil {
		return "", err
	}
	conversation, err := s.chats(s.ada, "With zoe", zoe.id)
	if err != nil {
		return "", err
	}
	for _, u := range []*user{s.ada, zoe} {
		if out, err := s.command("atoll", "quota", "set", s.app+"/user/"+u.id, "1", "1", "512"); err != nil {
			return "", fmt.Errorf("%w: %s", err, out)
		}
	}

	names := []string{"weir", "crate", "murmur", "lark", "atoll"}
	for _, n := range names {
		if err := s.stop(n, term); err != nil {
			return "", err
		}
	}
	gone, err := zoe.as(s.ctx, "POST", wardIssuer+"/v1/me:delete", map[string]string{"password": zoe.password})
	if err := errors.Join(err, same("ward deletes her", gone.status, 200)); err != nil {
		return "", err
	}
	js, done, err := s.streams()
	if err != nil {
		return "", err
	}
	defer done()
	subject := wardevent.Subject("", s.app, wardevent.UserDeleted)
	if err := s.published(js, "WARD_EVENTS", subject, zoe.id); err != nil {
		return "", err
	}
	stream, err := js.Stream(s.ctx, "WARD_EVENTS")
	if err != nil {
		return "", err
	}
	if err := stream.Purge(s.ctx, jetstream.WithPurgeSubject(subject)); err != nil {
		return "", err
	}
	for _, n := range names {
		if err := s.restart(s.ctx, n); err != nil {
			return "", err
		}
	}
	time.Sleep(2 * time.Second) // what an event would have done by now
	left := func() (string, error) {
		var kept []string
		var failed error
		for _, q := range [][3]string{
			{"weir", "weir", "SELECT count(*) FROM members WHERE ward_user_id = '" + zoe.id + "' AND NOT disabled"},
			{"crate", "crate", "SELECT count(*) FROM files WHERE uploader = '" + zoe.id + "' AND status = 'ready'"},
			{"murmur", "murmur", "SELECT count(*) FROM posts WHERE author = '" + zoe.id + "' AND deleted_at IS NULL"},
			{"lark", "lark", "SELECT count(*) FROM members WHERE user_id = '" + zoe.id + "'"},
			{"atoll", "atoll", "SELECT count(*) FROM quotas WHERE tenant = '" + s.app + "/user/" + zoe.id + "'"},
		} {
			n, err := s.sql(q[1], q[2])
			failed = errors.Join(failed, err)
			if n != "0" {
				kept = append(kept, q[0])
			}
		}
		return strings.Join(kept, " "), failed
	}
	kept, err := left()
	if err := errors.Join(err, same("who still has her", kept, strings.Join(names, " "))); err != nil {
		return "", err
	}

	for _, n := range names {
		what := "user"
		if n == "atoll" {
			what = "caller"
		}
		out, err := s.command(n, what, "delete", s.app)
		// She is the last who signed up, so ward's data might be older than
		// the service's: it says so, and leaves the naming to the operator.
		if err == nil || !strings.Contains(out, zoe.id+"  deleted at ward") || !strings.Contains(out, "Nothing was deleted") {
			return "", fmt.Errorf("%s does not list her, and stop: %w: %s", n, err, out)
		}
		if out, err = s.command(n, what, "delete", s.app, zoe.id, "-yes"); err != nil || !strings.Contains(out, "Total: 1 deleted") {
			return "", fmt.Errorf("%s does not delete her: %w: %s", n, err, out)
		}
	}
	if err := eventually(s.ctx, 20*time.Second, func() error {
		kept, err := left()
		return errors.Join(err, same("who still has her", kept, ""))
	}); err != nil {
		return "", err
	}
	ids, err := s.members(s.ada, conversation)
	return strings.Join(names, ", ") + ": listed first, and then gone", errors.Join(err, same("who is in the chat", strings.Join(ids, " "), s.ada.id), s.gone(files[0]))
}

// command runs a service's command with its configuration, which goes after
// the other arguments.
func (s *suite) command(name string, args ...string) (string, error) {
	return s.program(name, append(args, "-config", s.path("config", name+".toml"))...)
}

// program runs a service's program to its end.
func (s *suite) program(name string, args ...string) (string, error) {
	cmd := exec.Command(s.path("bin", name), args...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + s.path("home"), "TMPDIR=" + os.TempDir()}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// subject is whom an access token is of.
func subject(token string) (string, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", errors.New("the token is no JWT")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", err
	}
	var claims struct{ Sub string }
	return claims.Sub, json.Unmarshal(raw, &claims)
}
