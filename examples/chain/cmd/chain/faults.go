package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/luminyra/till/sdk/usage"
	"github.com/luminyra/toll"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

const (
	term = syscall.SIGTERM
	kill = syscall.SIGKILL
)

const standard = 1200*3 + 300*15 // MCU of the usual prompt at vendor A
const usual = "in=1200 out=300"

// withheld is weir's error kind of a request whose answer it did not let end,
// since it could not store the usage. The app does not charge for those.
const withheld = "usage_unavailable"

type reply struct {
	id  string
	a   answer
	err error
}

// background asks while something else happens.
func (s *suite) background(u *user, stream bool) <-chan reply {
	id, c := s.id("chat"), make(chan reply, 1)
	go func() {
		a, err := s.chat(u, id, usual, stream)
		c <- reply{id, a, err}
	}()
	return c
}

// agreed waits for the charge and fails unless weir's record says the same.
func (s *suite) agreed(u *user, id string) (usage.Charge, error) {
	c, err := s.settled(u, id)
	if err != nil {
		return c, err
	}
	rec, err := s.usage("trace_id=" + c.Ref)
	var cost int64
	for _, r := range rec {
		if r["error_kind"] != withheld {
			cost += mcu(r["cost"])
		}
	}
	return c, errors.Join(err, same("till's charge and weir's cost of "+id, c.Paid, cost))
}

func (s *suite) faults() {
	s.check("till is killed during a request", func() (string, error) {
		before, err := s.balance(s.ada)
		if err != nil {
			return "", err
		}
		s.a.set("slow")
		r := s.background(s.ada, false)
		time.Sleep(time.Second)
		err = s.stop("till", kill)
		s.a.set("")
		got := <-r
		hits := s.a.count()
		down, err2 := s.chat(s.ada, s.id("chat"), usual, false)
		err = errors.Join(err, err2, got.err, same("the request", got.a.status, 200), same("one without till", down.status, 503), same("requests to the vendor", s.a.count(), hits), s.restart(s.ctx, "till"))
		if err != nil {
			return "", err
		}
		c, err := s.agreed(s.ada, got.id)
		b, err2 := s.balance(s.ada)
		return fmt.Sprintf("answered 200; the next: 503 before the vendor; once back, %d MCU", c.Paid), errors.Join(err, err2, same("charged", before.balance-b.balance, standard), same("held", b.held, 0))
	})
	s.check("20 requests at once, till killed among them", func() (string, error) {
		before, err := s.balance(s.ada)
		if err != nil {
			return "", err
		}
		var wait []<-chan reply
		for range 20 {
			wait = append(wait, s.background(s.ada, false))
		}
		time.Sleep(250 * time.Millisecond)
		if err := errors.Join(s.stop("till", kill), s.restart(s.ctx, "till")); err != nil {
			return "", err
		}
		served, sum := 0, int64(0)
		codes := map[int]int{}
		for _, w := range wait {
			r := <-w
			codes[r.a.status]++
			if r.err != nil {
				return "", r.err
			}
			c, err := s.agreed(s.ada, r.id)
			if err != nil {
				return "", err
			}
			if r.a.status == 200 {
				served++
			}
			sum += c.Paid
		}
		b, err := s.balance(s.ada)
		return fmt.Sprintf("answers %v, %d MCU", codes, sum), errors.Join(err, same("sum", sum, int64(served*standard)), same("balance", b, balance{before.balance - sum, before.balance - sum, 0}))
	})
	s.check("bell is down: charged and paid; told once it is back", func() (string, error) {
		s.prefer(s.ada, map[string]any{})
		// The mails of the charges before may still be on their way.
		if err := eventually(s.ctx, 20*time.Second, s.told); err != nil {
			return "", err
		}
		told, err := mails(s.ctx, s.ada.email)
		if err := errors.Join(err, s.stop("bell", kill)); err != nil {
			return "", err
		}
		// The app may still be on its way back to till, which was killed.
		var id string
		err = eventually(s.ctx, 20*time.Second, func() error {
			id = s.id("chat")
			a, err := s.chat(s.ada, id, usual, false)
			return errors.Join(err, same("the request", a.status, 200))
		})
		c, err2 := s.agreed(s.ada, id)
		_, err3 := s.buy(s.ada, "usd-5", 5_000_000)
		if err := errors.Join(err, err2, err3, same("charge", c.Paid, standard), s.restart(s.ctx, "bell")); err != nil {
			return "", err
		}
		used, paid := matching(told, "You used 0.0081"), matching(told, "Payment received")
		return "a charge and a receipt, one mail each", errors.Join(s.mailed(s.ada, "You used 0.0081", used+1), s.mailed(s.ada, "Payment received", paid+1))
	})
	s.check("NATS is down: paid; events follow once it is back", func() (string, error) {
		told, err := mails(s.ctx, s.ada.email)
		if err != nil {
			return "", err
		}
		if _, err := s.compose("stop", "-t", "3", "nats"); err != nil {
			return "", err
		}
		p, err := s.buy(s.ada, "usd-5", 5_000_000)
		_, err2 := s.compose("start", "nats")
		if err := errors.Join(err, err2); err != nil {
			return "", err
		}
		return "", errors.Join(s.mailed(s.ada, "Payment received", matching(told, "Payment received")+1),
			eventually(s.ctx, 20*time.Second, func() error { return s.recorded(p.str("id")) }))
	})
	s.check("quay is down when Stripe calls: till asks for itself", func() (string, error) {
		p, err := s.order(s.ada, "usd-5")
		before, err2 := s.balance(s.ada)
		if err := errors.Join(err, err2, s.stop("quay", term), s.confirm(p, "pm_card_visa")); err != nil {
			return "", err
		}
		time.Sleep(500 * time.Millisecond)
		if err := s.restart(s.ctx, "quay"); err != nil {
			return "", err
		}
		start := time.Now()
		paid := func() error {
			b, err := s.balance(s.ada)
			return errors.Join(err, same("balance", b.balance, before.balance+5_000_000))
		}
		if err := eventually(s.ctx, 20*time.Second, paid); err != nil {
			return "", err
		}
		took := time.Since(start)
		h, body := s.stripeEvent("evt_late", "payment_intent.succeeded", p.str("stripePaymentIntentId"), s.secrets["STRIPE_HOOK"])
		return "credited " + took.Round(100*time.Millisecond).String() + " later (poll_after is 5s here, 10m by default); the late webhook changes nothing",
			errors.Join(s.status("the late webhook", 200, "POST", payURL+"/stripe/webhook", h, body), paid())
	})
	s.check("the app is killed during a request", func() (string, error) {
		s.a.set("slow")
		r := s.background(s.ada, false)
		time.Sleep(time.Second)
		err := s.stop("app", kill)
		s.a.set("")
		got := <-r
		if err := errors.Join(err, s.restart(s.ctx, "app")); err != nil {
			return "", err
		}
		c, err := s.agreed(s.ada, got.id)
		b, err2 := s.balance(s.ada)
		return fmt.Sprintf("the user got %d; %s, %d MCU", got.a.status, c.State, c.Paid), errors.Join(err, err2, same("held", b.held, 0))
	})
	s.check("the user leaves during a stream: charged what the vendor counts", func() (string, error) {
		s.a.set("pause")
		defer s.a.set("")
		id := s.id("chat")
		ctx, cancel := context.WithCancel(s.ctx)
		defer cancel()
		t, err := s.ada.token(s.ctx)
		if err != nil {
			return "", err
		}
		req, _ := newRequest(ctx, "POST", appURL+"/api/chat", bearer(t), map[string]any{"id": id, "prompt": usual, "stream": true})
		resp, err := client.Do(req)
		if err != nil {
			return "", err
		}
		resp.Body.Read(make([]byte, 10))
		cancel()
		resp.Body.Close()
		c, err := s.agreed(s.ada, id)
		rec, err2 := s.usage("trace_id=" + c.Ref)
		b, err3 := s.balance(s.ada)
		if len(rec) != 1 {
			return "", errors.Join(err, err2, err3, fmt.Errorf("weir has %d records", len(rec)))
		}
		// They saw one word; the vendor says 300 tokens, in its last event.
		r := rec[0]
		return fmt.Sprintf("weir: status %v %v, %v+%v tokens, cost %v, %v; till: %s %d", r["status"], r["error_kind"], r["input_tokens"], r["output_tokens"], r["cost"], r["cost_status"], c.State, c.Paid),
			errors.Join(err, err2, err3, same("the cost", fmt.Sprint(r["cost_status"]), "exact"), same("the kind", fmt.Sprint(r["error_kind"]), "canceled"), same("charge", c.Paid, standard), same("held", b.held, 0))
	})
	s.check("weir stops in good order during a request", func() (string, error) {
		s.a.set("slow")
		r := s.background(s.ada, false)
		time.Sleep(time.Second)
		err := s.stop("weir", term)
		s.a.set("")
		got := <-r
		if err := errors.Join(err, got.err, s.restart(s.ctx, "weir")); err != nil {
			return "", err
		}
		c, err := s.agreed(s.ada, got.id)
		return fmt.Sprintf("answered %d; its usage was kept: %d MCU", got.a.status, c.Paid), errors.Join(err, same("answer", got.a.status, 200), same("charge", c.Paid, standard))
	})
	s.check("weir is killed right after its answers: all are charged", func() (string, error) {
		var answered []reply
		for range 3 {
			answered = append(answered, <-s.background(s.ada, false))
		}
		if err := errors.Join(s.stop("weir", kill), s.restart(s.ctx, "weir")); err != nil {
			return "", err
		}
		for _, r := range answered {
			c, err := s.agreed(s.ada, r.id)
			if err := errors.Join(r.err, err, same("answer", r.a.status, 200), same("charge", c.Paid, standard)); err != nil {
				return "", err
			}
		}
		return fmt.Sprintf("3 answers of 200, %d MCU", 3*standard), nil
	})
	s.check("weir withholds an answer it cannot account for: free", func() (string, error) {
		before, err := s.balance(s.ada)
		if err != nil {
			return "", err
		}
		s.a.set("slow")
		r := s.background(s.ada, false)
		time.Sleep(time.Second)
		_, err = s.sql("weir", "ALTER TABLE usage_logs RENAME TO usage_logs_away")
		s.a.set("")
		got := <-r
		_, err2 := s.sql("weir", "ALTER TABLE usage_logs_away RENAME TO usage_logs")
		if err := errors.Join(err, got.err, err2, same("the answer", got.a.status, 503)); err != nil {
			return "", err
		}
		c, err := s.settled(s.ada, got.id)
		rec, err2 := s.usage("trace_id=" + c.Ref)
		after, err3 := s.balance(s.ada)
		if len(rec) != 1 {
			return "", errors.Join(err, err2, err3, fmt.Errorf("weir has %d records", len(rec)))
		}
		return fmt.Sprintf("the user got 503; weir: %v, cost %v; till: %s", rec[0]["error_kind"], rec[0]["cost"], c.State),
			errors.Join(err, err2, err3, same("weir's cost", mcu(rec[0]["cost"]), standard), same("the kind", fmt.Sprint(rec[0]["error_kind"]), withheld), same("state", c.State, usage.Free), same("balance", after, before))
	})
	s.check("ward is down: signed-in users go on", func() (string, error) {
		for _, u := range []*user{s.ada, s.ops} { // unexpired tokens to go on with
			u.mu.Lock()
			u.expires = time.Time{}
			u.mu.Unlock()
			if _, err := u.token(s.ctx); err != nil {
				return "", err
			}
		}
		if err := s.stop("ward", kill); err != nil {
			return "", err
		}
		id := s.id("chat")
		a, err := s.chat(s.ada, id, usual, false)
		in := (&user{email: s.bob.email, password: s.bob.password}).signIn(s.ctx)
		if in == nil {
			err = errors.Join(err, errors.New("a sign-in without ward"))
		}
		if err := errors.Join(err, same("a request", a.status, 200), s.restart(s.ctx, "ward")); err != nil {
			return "", err
		}
		c, err := s.agreed(s.ada, id)
		return "", errors.Join(err, same("charge", c.Paid, standard), s.bob.signIn(s.ctx))
	})
	s.check("mast is down, the app restarts: the flags stay", func() (string, error) {
		_, _, err := s.publish(fmt.Sprintf(flagDoc, 25), "before the fault")
		if err != nil {
			return "", err
		}
		before, err := s.cohort(1000)
		if err := errors.Join(err, s.stop("mast", term), s.stop("app", term), s.restart(s.ctx, "app")); err != nil {
			return "", err
		}
		after, err := s.cohort(1000)
		if err := errors.Join(err, same("the cohort", string(after.body), string(before.body)), s.restart(s.ctx, "mast")); err != nil {
			return "", err
		}
		_, took, err := s.publish(`{"flags":{"new-model":{"default":"off"}}}`, "after the fault")
		return fmt.Sprintf("the same 1000 users from the app's cache; a release after mast is back: %s", took.Round(10*time.Millisecond)), err
	})
	s.check("PostgreSQL restarts under all of them", func() (string, error) {
		if _, err := s.compose("restart", "-t", "5", "postgres"); err != nil {
			return "", err
		}
		start := time.Now()
		var id string
		if err := eventually(s.ctx, 30*time.Second, func() error {
			id = s.id("chat")
			a, err := s.chat(s.ada, id, usual, false)
			return errors.Join(err, same("answer", a.status, 200))
		}); err != nil {
			return "", err
		}
		took := time.Since(start)
		c, err := s.agreed(s.ada, id)
		err = errors.Join(err, same("charge", c.Paid, standard))
		if s.pia != nil {
			// A service may answer an error for each connection that the
			// restart broke and that was used less than a second before;
			// older ones are tried before they are used again.
			time.Sleep(time.Until(start.Add(time.Second)))
			err = errors.Join(err, eventually(s.ctx, 30*time.Second, func() error {
				f, err := s.uploaded(s.pia, "after the restart")
				if err != nil {
					return err
				}
				_, err = s.posted(s.pia, s.id("restart"), f...)
				return err
			}))
		}
		return "served again after " + took.Round(10*time.Millisecond).String(), err
	})
	if !s.quietEnd.IsZero() {
		s.check("quiet hours end: the chat message goes out once", func() (string, error) {
			time.Sleep(time.Until(s.quietEnd))
			// Ada's preferences are gone by now, but the message kept its hour.
			err := eventually(s.ctx, 15*time.Second, func() error { return same("chat messages", s.robot.count(), s.heard+1) })
			return time.Since(s.quietEnd).Round(100*time.Millisecond).String() + " after their end", err
		})
	}
	if s.pia != nil {
		s.check("posts, while the app or crate is away", s.postsWithout)
	}
	s.check("every event of till's is delivered again", s.redeliver)
}

// killDuring kills weir during a request of a user who makes no other.
func (s *suite) killDuring() {
	s.check("weir is killed during a request", func() (string, error) {
		var err error
		if s.mia, err = s.signUp("mia", "en"); err != nil {
			return "", err
		}
		g, err := s.till("POST", "/v1/customers/"+s.mia.id+"/balances/MCU:grant", map[string]any{"amount": 100_000, "idempotencyKey": "mia", "reason": "Trial"})
		if err := errors.Join(err, same("the grant", g.status, 200)); err != nil {
			return "", err
		}
		s.a.set("slow")
		r := s.background(s.mia, false)
		time.Sleep(time.Second)
		err = s.stop("weir", kill)
		s.a.set("")
		s.lost = <-r
		if s.lost.a.status == 200 {
			err = errors.Join(err, errors.New("answered 200"))
		}
		return fmt.Sprintf("the user got %d", s.lost.a.status), errors.Join(err, s.restart(s.ctx, "weir"))
	})
}

// afterwards is what takes time to show, and the one that moves the clocks.
func (s *suite) afterwards() {
	s.check("what weir was killed during is known as unpriced", func() (string, error) {
		c, err := s.settled(s.mia, s.lost.id)
		b, err2 := s.balance(s.mia)
		return "no charge, the hold given back, the charge kept to look into", errors.Join(err, err2, same("state", c.State, usage.Unpriced), same("paid", c.Paid, 0), same("held", b.held, 0))
	})
	s.check("an expired token is refused", func() (string, error) {
		time.Sleep(time.Until(s.oldUntil.Add(31 * time.Second))) // past the leeway of all
		return "at the app, till, bell and weir", errors.Join(
			s.status("the app", 401, "GET", appURL+"/api/me", bearer(s.old), nil),
			s.status("till", 401, "GET", payURL+"/v1/packs", bearer(s.old), nil),
			s.status("bell", 401, "GET", "http://notify.localhost:27080/v1/inbox", bearer(s.old), nil),
			s.status("weir", 401, "GET", modelsURL+"/weir/v1/me", bearer(s.old), nil))
	})
	if runtime.GOOS != "darwin" {
		fmt.Fprintln(s.out, "  skip the clock passes midnight, UTC: clock.c works on macOS alone")
		return
	}
	s.check("the clock passes midnight, UTC", s.midnight)
}

// recorded fails unless mast has till's event of a payment, once.
func (s *suite) recorded(payment string) error {
	a, err := must(s.ctx, 200, "GET", local(portMastHTTP, "/v1/apps/"+s.app+"/events?env=prod&name=till.payment.succeeded&subject_id="+s.ada.id), bearer(s.secrets["MAST_KEY"]), nil)
	return errors.Join(err, same("events at mast", strings.Count(string(a.body), payment) > 0, true))
}

// redeliver publishes again what till published, as JetStream may do with
// any event, and looks for a second effect.
func (s *suite) redeliver() (string, error) {
	nc, err := nats.Connect(fmt.Sprintf("nats://127.0.0.1:%d", portNATS))
	if err != nil {
		return "", err
	}
	defer nc.Close()
	js, _ := jetstream.New(nc)
	count := func() (string, error) {
		m, err := must(s.ctx, 200, "GET", fmt.Sprintf("http://127.0.0.1:%d/api/v1/messages?limit=1", portMailHTTP), nil, nil)
		n, err2 := s.sql("mast", "SELECT count(*) FROM events WHERE name LIKE 'till.%'")
		return fmt.Sprintf("%d mails, %s events at mast", m.num("total"), strings.TrimSpace(n)), errors.Join(err, err2)
	}
	// A charge's notice may still be on its way, as this one's is: counted
	// before it arrives, its mail would look like one too many.
	if got := <-s.background(s.ada, false); got.err != nil || got.a.status != 200 {
		return "", errors.Join(got.err, fmt.Errorf("a request got %d", got.a.status))
	}
	if err := eventually(s.ctx, 20*time.Second, s.told); err != nil {
		return "", err
	}
	before, err := count()
	if err != nil {
		return "", err
	}
	sent, err := again(s.ctx, js, "TILL_EVENTS")
	if err != nil {
		return "", err
	}
	stream, err := js.Stream(s.ctx, "TILL_EVENTS")
	if err != nil {
		return "", err
	}
	// Until bell and mast have gone through all of them.
	if err := eventually(s.ctx, 15*time.Second, func() error {
		for c := range stream.ListConsumers(s.ctx).Info() {
			if c.NumPending > 0 || c.NumAckPending > 0 {
				return fmt.Errorf("%s has %d events to go", c.Name, c.NumPending+uint64(c.NumAckPending))
			}
		}
		return nil
	}); err != nil {
		return "", err
	}
	time.Sleep(time.Second)
	after, err := count()
	return fmt.Sprintf("%d events again: still %s", sent, after), errors.Join(err, same("after", after, before), s.told())
}

// told fails unless every charge was told by one mail, or none to who opted
// out of them, and no two mails are the same.
func (s *suite) told() error {
	a, err := must(s.ctx, 200, "GET", fmt.Sprintf("http://127.0.0.1:%d/api/v1/messages?limit=500", portMailHTTP), nil, nil)
	if err != nil {
		return err
	}
	var all struct {
		Messages []struct {
			To []struct{ Address string }
		} `json:"messages"`
	}
	if err := json.Unmarshal(a.body, &all); err != nil {
		return err
	}
	if int64(len(all.Messages)) != a.num("total") {
		return fmt.Errorf("%d of %d mails listed", len(all.Messages), a.num("total"))
	}
	to := map[string]bool{}
	for _, m := range all.Messages {
		for _, t := range m.To {
			to[t.Address] = true
		}
	}
	texts := map[string]string{}
	for address := range to {
		list, err := mails(s.ctx, address)
		if err != nil {
			return err
		}
		seen := map[mail]bool{}
		for _, m := range list {
			if seen[m] {
				return fmt.Errorf("%s got %q twice: %s", address, m.Subject, m.Text)
			}
			seen[m] = true
			texts[address] += m.Text + "\n"
		}
	}
	for _, u := range []*user{s.ada, s.li, s.bob} {
		list, err := s.charges(u)
		if err != nil {
			return err
		}
		for _, c := range list {
			request := c.ID[len(u.id)+1:]
			if !c.DueAt.IsZero() {
				return fmt.Errorf("the charge %s is %s and not done with", request, c.State)
			}
			var n int
			fmt.Sscanf(request, "chat-%d", &n)
			want := 0
			if c.Paid > 0 && (u != s.li || n <= s.optedOut) {
				want = 1
			}
			got := strings.Count(texts[u.email], "Request "+request+" used") + strings.Count(texts[u.email], "请求 "+request+" 使用了")
			if err := same("mails to "+u.email+" of the charge "+request, got, want); err != nil {
				return err
			}
		}
	}
	return nil
}

var services = []string{"ward", "quay", "weir", "till", "bell", "mast", "app"}

// midnight restarts the services with a clock just before the end of the
// day, and goes on over it.
func (s *suite) midnight() (string, error) {
	var wg sync.WaitGroup
	errs := make([]error, len(services))
	for i, name := range services {
		wg.Go(func() { errs[i] = s.stop(name, term) })
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return "", err
	}
	const lead = 10 * time.Second
	now := time.Now().UTC()
	next := now.Truncate(24 * time.Hour).Add(24 * time.Hour)
	s.offset = next.Add(-lead).Sub(now).Truncate(time.Second)
	day, following := next.Add(-time.Hour).Format(time.DateOnly), next.Format(time.DateOnly)
	for _, name := range services {
		if err := s.restart(s.ctx, name); err != nil {
			return "", err
		}
	}
	for _, u := range []*user{s.ada, s.li, s.bob, s.ops} {
		u.mu.Lock()
		u.expires = time.Time{} // by the services' clocks
		u.mu.Unlock()
	}
	t, err := s.ops.token(s.ctx)
	if err != nil {
		return "", err
	}
	// Ada may spend one request a day. Li's crosses midnight.
	t2, err := s.member(s.ada)
	if err != nil {
		return "", err
	}
	budget := modelsURL + "/weir/v1/admin/budgets/member:" + t2
	if _, err := must(s.ctx, 200, "PUT", budget, bearer(t), map[string]any{"limits": []any{map[string]string{"window": "day", "max": "0.01"}}}); err != nil {
		return "", err
	}
	before, err := s.balance(s.ada)
	if err != nil {
		return "", err
	}
	r1 := <-s.background(s.ada, false)
	r2 := <-s.background(s.ada, false)
	left := func() time.Duration { return next.Sub(s.now()) }
	if left() < 1500*time.Millisecond {
		return "", fmt.Errorf("only %s to midnight: the services took too long to start", left())
	}
	time.Sleep(left() - 1500*time.Millisecond)
	s.a.set("slow")
	defer s.a.set("")
	across := <-s.background(s.li, false)
	s.a.set("")
	r3 := <-s.background(s.ada, false)
	c, err := s.agreed(s.li, across.id)
	if err := errors.Join(err, same("the request over midnight", across.a.status, 200), same("its charge", c.Paid, standard)); err != nil {
		return "", err
	}
	var sum int64
	evidence := []string{"over midnight: 200, 8100 MCU"}
	for i, r := range []reply{r1, r2, r3} {
		if r.err != nil {
			return "", r.err
		}
		c, err := s.agreed(s.ada, r.id)
		if err != nil {
			return "", err
		}
		sum += c.Paid
		evidence = append(evidence, fmt.Sprintf("request %d: %d, %d MCU", i+1, r.a.status, c.Paid))
	}
	b, err := s.balance(s.ada)
	if err := errors.Join(err, same("balance", b, balance{before.balance - sum, before.balance - sum, 0}), same("the day's first", r1.a.status, 200), same("over the day's budget", r2.a.status, 429), same("after midnight", r3.a.status, 200)); err != nil {
		return strings.Join(evidence, "; "), err
	}
	for _, d := range []string{day, following} {
		a, err := call(s.ctx, "POST", local(portTillInt, "/reconciliations?day="+d), nil, nil)
		if err != nil || a.status != 200 {
			return "", fmt.Errorf("reconcile %s: %s %w", d, a, err)
		}
		evidence = append(evidence, d+": "+a.str("Status")+fmt.Sprintf(", %d transactions, %d matched", a.num("Transactions"), a.num("Matched")))
		if a.str("Status") != "ok" {
			return "", fmt.Errorf("reconcile %s: %s", d, a)
		}
	}
	return strings.Join(evidence, "; "), nil
}

// books compares all of weir's usage with all of till's credit.
func (s *suite) books() {
	s.check("every user: the app's charges, till's ledger, weir's costs", func() (string, error) {
		var evidence []string
		for name, u := range map[string]*user{"ada": s.ada, "li": s.li, "bob": s.bob, "mia": s.mia, "the job": {id: s.jobID}} {
			if u == nil {
				continue
			}
			err := eventually(s.ctx, 45*time.Second, func() error {
				_, _, open, err := s.chargesOf(u)
				return errors.Join(err, same(name+": open charges", open, 0))
			})
			charged, traces, _, err1 := s.chargesOf(u)
			sums, _, err2 := s.ledger(u)
			traced, err3 := s.sql("weir", "SELECT coalesce(sum((cost + 999) / 1000), 0) FROM usage_logs WHERE trace_id IN ('"+strings.Join(traces, "','")+"') AND error_kind <> '"+withheld+"'")
			weir := number(strings.TrimSpace(traced))
			if err := errors.Join(err, err1, err2, err3, same(name+": till's spends", -sums["spend"], charged), same(name+": weir's cost", weir, charged)); err != nil {
				return fmt.Sprint(sums), err
			}
			evidence = append(evidence, fmt.Sprintf("%s %d", name, charged))
		}
		return strings.Join(evidence, ", ") + " MCU, equal on all sides", nil
	})
	s.check("weir recorded every request under the app's trace", func() (string, error) {
		log, err := os.ReadFile(s.path("logs", "app.log"))
		return "", errors.Join(err, same("answers that name another", strings.Count(string(log), "under another trace"), 0))
	})
	s.check("every charge was told by one mail, no mail came twice", func() (string, error) {
		return "", eventually(s.ctx, 20*time.Second, s.told)
	})
}

func (s *suite) chargesOf(u *user) (sum int64, traces []string, open int, err error) {
	list, err := s.charges(u)
	for _, c := range list {
		sum += c.Paid
		if traces = append(traces, c.Ref); !c.DueAt.IsZero() {
			open++
		}
	}
	return sum, traces, open, err
}

// charges is what the app's database has of a user's requests.
func (s *suite) charges(u *user) (list []usage.Charge, err error) {
	out, err := s.sql("scribe", "SELECT id, ref, state, paid, due_at IS NULL FROM till_charges WHERE customer = '"+u.id+"' AND state <> 'refused'")
	for line := range strings.Lines(out) {
		f := strings.Split(strings.TrimSpace(line), "|")
		if len(f) != 5 {
			return nil, fmt.Errorf("a charge of %q", line)
		}
		c := usage.Charge{ID: f[0], Customer: u.id, Ref: f[1], State: usage.State(f[2]), Paid: number(f[3])}
		if f[4] != "t" {
			c.DueAt = time.Now()
		}
		list = append(list, c)
	}
	return list, err
}

// mcu is a cost of weir's, dollars in decimals, rounded up to millionths.
func mcu(v any) int64 {
	a, _ := toll.ParseAmount(fmt.Sprint(v))
	return (int64(a) + 999) / 1000
}

// member is weir's name for a user.
func (s *suite) member(u *user) (string, error) {
	_, traces, _, err := s.chargesOf(u)
	if err != nil {
		return "", err
	}
	for _, trace := range traces {
		rec, err := s.usage("trace_id=" + trace)
		if err != nil || len(rec) == 0 {
			continue
		}
		t, err := s.ops.token(s.ctx)
		if err != nil {
			return "", err
		}
		a, err := must(s.ctx, 200, "GET", modelsURL+"/weir/v1/admin/members/"+fmt.Sprint(rec[0]["member_id"]), bearer(t), nil)
		return a.str("name"), err
	}
	return "", errors.New("weir has no request of theirs")
}
