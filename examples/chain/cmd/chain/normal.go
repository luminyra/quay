package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	tillevent "github.com/luminyra/till/event"
	ward "github.com/luminyra/ward/sdk/go"
)

// status asks for a URL and fails unless it answers want.
func (s *suite) status(what string, want int, method, url string, h map[string]string, in any) error {
	a, err := call(s.ctx, method, url, h, in)
	if err == nil && a.status != want {
		err = fmt.Errorf("%s: %s, not %d", what, a, want)
	}
	return err
}

func (s *suite) login() {
	s.check("three users sign up, verify and sign in", func() (string, error) {
		var wg sync.WaitGroup
		errs := make([]error, 3)
		for i, u := range []struct {
			to         **user
			name, lang string
		}{{&s.ada, "ada", "en"}, {&s.li, "li", "zh-CN"}, {&s.bob, "bob", "en"}} {
			wg.Go(func() { *u.to, errs[i] = s.signUp(u.name, u.lang) })
		}
		wg.Wait()
		if err := errors.Join(errs...); err != nil {
			return "", err
		}
		var hops []string
		for _, t := range s.ada.b.trail {
			p, _ := url.Parse(t)
			hops = append(hops, strings.TrimSuffix(p.Host, ":27080")+p.Path)
		}
		s.ada.mu.Lock()
		s.old, s.oldUntil = s.ada.access, s.ada.expires
		s.ada.mu.Unlock()
		return strings.Join(hops, " → "), nil
	})
	if s.ada == nil || s.li == nil || s.bob == nil {
		return
	}
	s.check("quay admits ward's access tokens alone", func() (string, error) {
		me := appURL + "/api/me"
		good, err := s.ada.token(s.ctx)
		if err != nil {
			return "", err
		}
		head, sig, _ := strings.Cut(good, ".")
		return "none, garbage, tampered, ID token: 401", errors.Join(
			s.status("no token", 401, "GET", me, nil, nil),
			s.status("garbage", 401, "GET", me, bearer("garbage"), nil),
			s.status("a tampered token", 401, "GET", me, bearer(head+"."+strings.Replace(sig, sig[10:14], "AAAA", 1)), nil),
			s.status("an ID token", 401, "GET", me, bearer(s.ada.idt), nil))
	})
	s.check("a token of another app of ward's is refused", func() (string, error) {
		o, err := must(s.ctx, 200, "POST", local(portWardHTTP, "/v1/apps"), s.admin(), map[string]string{"name": "Other"})
		if err != nil {
			return "", err
		}
		h := map[string]string{"X-Ward-App": o.str("appId")}
		in := map[string]string{"email": "eve@example.test", "password": "correct horse battery eve"}
		if _, err := must(s.ctx, 200, "POST", wardIssuer+"/v1/users:register", h, in); err != nil {
			return "", err
		}
		a, err := must(s.ctx, 200, "POST", wardIssuer+"/v1/sessions:login", h, map[string]string{"identifier": in["email"], "password": in["password"]})
		if err != nil {
			return "", err
		}
		t := bearer(a.str("accessToken"))
		return "app, till, bell, mast through quay: 401; weir: 401", errors.Join(
			s.status("the app", 401, "GET", appURL+"/api/me", t, nil),
			s.status("till", 401, "GET", payURL+"/v1/packs", t, nil),
			s.status("bell", 401, "GET", "http://notify.localhost:27080/v1/inbox", t, nil),
			s.status("mast", 401, "GET", "http://flags.localhost:27080/v1/edge/apps/"+s.app+"/envs/prod/snapshot", t, nil),
			s.status("weir", 401, "GET", modelsURL+"/weir/v1/me", t, nil))
	})
	s.check("forged identity headers change nothing", func() (string, error) {
		t, err := s.ada.token(s.ctx)
		if err != nil {
			return "", err
		}
		h := bearer(t)
		for _, k := range []string{"Identity-Subject", "Identity-Sub", "Identity-App", "Identity-Roles", "Identity-Signature"} {
			h[k] = s.li.id
		}
		a, err := must(s.ctx, 200, "GET", appURL+"/api/me", h, nil)
		delete(h, "Authorization")
		return "", errors.Join(err, same("user", a.str("user"), s.ada.id),
			s.status("headers alone at quay", 401, "GET", appURL+"/api/me", h, nil),
			s.status("headers alone at the app itself", 401, "GET", local(portApp, "/api/me"), h, nil))
	})
	s.check("a code works once, with its verifier", func() (string, error) {
		// The browser is signed on, so ward gives a code at once. The app
		// knows nothing of the state and leaves the code alone.
		verifier := strings.Repeat("v", 50)
		sum := sha256.Sum256([]byte(verifier))
		code := func() (string, error) {
			q := url.Values{"response_type": {"code"}, "client_id": {s.app}, "redirect_uri": {appURL + "/auth/callback"}, "scope": {"openid"}, "state": {"x"},
				"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}}
			_, at, err := s.ada.b.do(s.ctx, "GET", wardIssuer+"/oauth2/authorize?"+q.Encode(), nil)
			if err != nil {
				return "", err
			}
			u, _ := url.Parse(at)
			if c := u.Query().Get("code"); c != "" {
				return c, nil
			}
			return "", fmt.Errorf("no code at %s", at)
		}
		trade := func(code, verifier string) (answer, error) {
			basic := map[string]string{"Authorization": "Basic " + base64.StdEncoding.EncodeToString([]byte(s.app+":"+s.secret))}
			return call(s.ctx, "POST", wardIssuer+"/oauth2/token", basic, url.Values{"grant_type": {"authorization_code"}, "code": {code},
				"redirect_uri": {appURL + "/auth/callback"}, "code_verifier": {verifier}})
		}
		first, err := code()
		if err != nil {
			return "", err
		}
		wrong, err := trade(first, strings.Repeat("w", 50))
		if err != nil {
			return "", err
		}
		second, err := code()
		if err != nil {
			return "", err
		}
		right, err1 := trade(second, verifier)
		again, err2 := trade(second, verifier)
		return "wrong verifier: " + wrong.str("error") + ", again: " + again.str("error"),
			errors.Join(err1, err2, same("the wrong verifier", wrong.str("error"), "invalid_grant"), same("the right one", right.status, 200), same("again", again.str("error"), "invalid_grant"))
	})
	s.check("a machine enrolls and calls the app as itself", func() (string, error) {
		job, enroll, err := s.machine("job")
		if err != nil {
			return "", err
		}
		s.job = job
		t, err := s.job.Token(s.ctx)
		if err != nil {
			return "", err
		}
		a, err := must(s.ctx, 200, "GET", appURL+"/api/me", bearer(t), nil)
		e, reuse := enroll()
		if reuse == nil {
			err = errors.Join(err, fmt.Errorf("the enrollment code works twice: %s", e.MachineID))
		}
		s.jobID = a.str("user")
		return s.jobID, errors.Join(err, same("machine", fmt.Sprint(a.get("machine")), "true"))
	})
}

// invite makes a machine of the app's with roles, and the code it enrolls
// with.
func (s *suite) invite(kind string, roles ...string) (id, code string, err error) {
	m, err := must(s.ctx, 200, "POST", local(portWardHTTP, "/v1/machines"), bearer(s.secret), map[string]any{"kind": kind, "displayName": kind, "roles": roles})
	if err != nil {
		return "", "", err
	}
	id = m.str("machineId")
	c, err := must(s.ctx, 200, "POST", local(portWardHTTP, "/v1/machines/"+id+":createEnrollmentCode"), bearer(s.secret), map[string]any{})
	return id, c.str("code"), err
}

// machine enrolls a machine of the app's with roles. enroll does it again
// with the same code, which must fail.
func (s *suite) machine(kind string, roles ...string) (tokens *ward.MachineTokens, enroll func() (ward.Enrolled, error), err error) {
	_, code, err := s.invite(kind, roles...)
	if err != nil {
		return nil, nil, err
	}
	key, _, err := ward.GenerateMachineKey()
	if err != nil {
		return nil, nil, err
	}
	enroll = func() (ward.Enrolled, error) {
		return ward.EnrollMachine(s.ctx, client, wardIssuer, code, key, "chain")
	}
	e, err := enroll()
	if err != nil {
		return nil, nil, err
	}
	tokens, err = ward.NewMachineTokens(ward.MachineConfig{Issuer: wardIssuer, MachineID: e.MachineID, Key: key, Client: client, Now: s.now})
	return tokens, enroll, err
}

// signed signs a body as Stripe does.
func signed(body []byte, at time.Time, secret string) map[string]string {
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(mac, "%d.%s", at.Unix(), body)
	return map[string]string{"Stripe-Signature": fmt.Sprintf("t=%d,v1=%s", at.Unix(), hex.EncodeToString(mac.Sum(nil)))}
}

// hook signs a webhook to the app as till does, by standard-webhooks.
func hook(id string, body []byte, at time.Time, secret string) map[string]string {
	key, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(secret, "whsec_"))
	mac := hmac.New(sha256.New, key)
	fmt.Fprintf(mac, "%s.%d.%s", id, at.Unix(), body)
	return map[string]string{"Content-Type": "application/json", "Webhook-Id": id, "Webhook-Timestamp": fmt.Sprint(at.Unix()),
		"Webhook-Signature": "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))}
}

func (s *suite) till(method, path string, in any) (answer, error) {
	return call(s.ctx, method, local(portTillHTTP, path), bearer(s.secrets["TILL_KEY"]), in)
}

func (s *suite) pay() {
	s.check("without a provider an order is refused, and credits nothing", func() (string, error) {
		packs, err := s.ada.as(s.ctx, "GET", payURL+"/v1/packs", nil)
		if err := errors.Join(err, same("the packs", packs.status, 200)); err != nil {
			return "", err
		}
		p, err := s.ada.as(s.ctx, "POST", payURL+"/v1/payments", map[string]any{"customerId": s.ada.id, "pack": "usd-5", "idempotencyKey": s.id("order-" + s.ada.id)})
		b, err2 := s.balance(s.ada)
		if !strings.Contains(string(p.body), "TILL_UNSUPPORTED") {
			err = errors.Join(err, fmt.Errorf("answered %s", p))
		}
		return fmt.Sprintf("%d: %s", p.status, p.str("detail")), errors.Join(err, err2, same("status", p.status, 400), same("balance", b, balance{}))
	})
	s.check("a forged event of Stripe's is refused", func() (string, error) {
		body, _ := json.Marshal(map[string]any{"id": "evt_forged", "object": "event", "type": "payment_intent.succeeded", "created": s.now().Unix(),
			"data": map[string]any{"object": map[string]any{"id": "pi_forged", "object": "payment_intent"}}})
		a, err := call(s.ctx, "POST", payURL+"/stripe/webhook", signed(body, s.now(), "whsec_guess"), body)
		if err == nil && a.status/100 != 4 {
			err = fmt.Errorf("answered %s", a)
		}
		return fmt.Sprint(a.status), err
	})
	s.check("the same grant, 8 at once: credited once", func() (string, error) {
		var wg sync.WaitGroup
		errs := make([]error, 8)
		for i := range errs {
			wg.Go(func() {
				a, err := s.till("POST", "/v1/customers/"+s.ada.id+"/balances/MCU:grant", map[string]any{"amount": 5_000_000, "idempotencyKey": "ada", "reason": "Trial"})
				errs[i] = errors.Join(err, same("the grant", a.status, 200))
			})
		}
		wg.Wait()
		b, err := s.balance(s.ada)
		_, n, err2 := s.ledger(s.ada)
		return fmt.Sprintf("balance %d, %d ledger entry", b.balance, n), errors.Join(append(errs, err, err2, same("balance", b.balance, 5_000_000), same("entries", n, 1))...)
	})
	s.check("a user pays, and reads, for themselves only", func() (string, error) {
		t, err := s.li.token(s.ctx)
		if err != nil {
			return "", err
		}
		steal, err1 := call(s.ctx, "GET", payURL+"/v1/customers/"+s.ada.id+"/balances/MCU", bearer(t), nil)
		grant, err2 := call(s.ctx, "POST", payURL+"/v1/customers/"+s.li.id+"/balances/MCU:grant", bearer(t), map[string]any{"amount": 1000, "idempotencyKey": "mine"})
		spend, err3 := call(s.ctx, "POST", payURL+"/v1/customers/"+s.ada.id+"/balances/MCU:spend", bearer(t), map[string]any{"id": "x", "amount": 1000})
		return "another's balance, a grant, another's spend: 403", errors.Join(err1, err2, err3, same("another's balance", steal.status, 403),
			same("a grant to oneself", grant.status, 403), same("spending another's credit", spend.status, 403))
	})
	s.check("the app takes till's webhook, and no forged one", func() (string, error) {
		body, err := json.Marshal(tillevent.Message[any]{Type: tillevent.PaymentSucceeded, Timestamp: s.now().UTC(), Data: s.payment(s.ada, "pay-hook")})
		if err != nil {
			return "", err
		}
		send := func(what string, want int, secret string) error {
			return s.status(what, want, "POST", local(portApp, "/hooks/till"), hook("evt-hook", body, s.now(), secret), body)
		}
		forged := send("a forged webhook", 401, "whsec_"+base64.StdEncoding.EncodeToString([]byte("a guess")))
		before, err := call(s.ctx, "GET", local(portApp, "/debug/payments"), nil, nil)
		taken := send("till's webhook", 204, s.secrets["TILL_HOOK"])
		after, err2 := call(s.ctx, "GET", local(portApp, "/debug/payments"), nil, nil)
		had, _ := before.get("pay-hook").([]any)
		has, _ := after.get("pay-hook").([]any)
		return "", errors.Join(forged, err, taken, err2, same("events after the forged one", len(had), 0), same("events", len(has), 1))
	})
}

// attributed fails unless weir's record names the app, the project and the
// member of the user.
func (s *suite) attributed(u *user, r map[string]any) error {
	t, err := s.ops.token(s.ctx)
	if err != nil {
		return err
	}
	get := func(path string) string {
		a, e := must(s.ctx, 200, "GET", modelsURL+"/weir/v1/admin"+path, bearer(t), nil)
		err = errors.Join(err, e)
		return a.str("id") + a.str("ward_user_id")
	}
	app, project := get("/apps/scribe"), get("/projects/scribe-prod")
	m := get("/members/" + fmt.Sprint(r["member_id"]))
	if !strings.HasSuffix(m, u.id) {
		err = errors.Join(err, fmt.Errorf("the member %s is not user %s", m, u.id))
	}
	return errors.Join(err, same("application", fmt.Sprint(r["application_id"]), app), same("project", fmt.Sprint(r["project_id"]), project))
}

// asked makes one request and checks all sides of its charge.
func (s *suite) asked(u *user, prompt string, stream bool, status int, want int64) (string, map[string]any, error) {
	before, err := s.balance(u)
	if err != nil {
		return "", nil, err
	}
	id := s.id("chat")
	a, err := s.chat(u, id, prompt, stream)
	if err != nil {
		return "", nil, err
	}
	if a.status != status {
		return "", nil, fmt.Errorf("the model answered %s, not %d", a, status)
	}
	if done := strings.HasSuffix(strings.TrimSpace(string(a.body)), "data: [DONE]"); status == 200 && stream != done {
		return "", nil, fmt.Errorf("the model answered %s", a)
	}
	c, err := s.settled(u, id)
	if err != nil {
		return "", nil, err
	}
	rec, err := s.usage("trace_id=" + c.Ref)
	if err != nil {
		return "", nil, err
	}
	if len(rec) != 1 {
		return "", nil, fmt.Errorf("weir has %d records of the request", len(rec))
	}
	after, err := s.balance(u)
	left := before.balance - want
	r := rec[0]
	return fmt.Sprintf("%v, attempt %v, %v+%v tokens, weir %v USD, till %d MCU, balance %d → %d", r["provider"], r["attempts"], r["input_tokens"], r["output_tokens"], r["cost"], c.Paid, before.balance, after.balance),
		r, errors.Join(err, same("charge", c.Paid, want), same("balance", after, balance{left, left, 0}), s.attributed(u, r))
}

func (s *suite) models() {
	const prompt = "Say hello in=1200 out=300"
	price := func(in, out int64) int64 { return priced(1200, 300, in, out) }
	s.check("an answer is charged what weir logged", func() (string, error) {
		e, r, err := s.asked(s.ada, prompt, false, 200, price(3, 15))
		return e, errors.Join(err, same("tokens in", number(r["input_tokens"]), 1200), same("tokens out", number(r["output_tokens"]), 300))
	})
	s.check("a streamed answer too", func() (string, error) {
		e, _, err := s.asked(s.ada, prompt, true, 200, price(3, 15))
		return e, err
	})
	s.check("a fraction of an MCU is rounded up", func() (string, error) {
		// A cached token is 0.3 MCU: 3 + 0.3 + 15.
		e, r, err := s.asked(s.ada, "in=2 cached=1 out=1", false, 200, 19)
		return e, errors.Join(err, same("weir's cost", fmt.Sprint(r["cost"]), "0.0000183"))
	})
	s.check("a cost over the hold is taken whole", func() (string, error) {
		// More tokens than the prompt has bytes, as no vendor should count.
		e, _, err := s.asked(s.ada, "in=5000 out=300", false, 200, priced(5000, 300, 3, 15))
		c, err2 := s.settled(s.ada, s.last())
		return fmt.Sprintf("held %d; %s", c.Max, e), errors.Join(err, err2, same("a cost over the hold", c.Cost > c.Max, true))
	})
	s.check("a request ID that cannot be is the caller's mistake", func() (string, error) {
		n := s.a.count()
		for _, id := range []string{"a b", "é", "x:rest", strings.Repeat("a", 200)} {
			a, err := s.chat(s.ada, id, "hello", false)
			if err := errors.Join(err, same(id, a.status, 400)); err != nil {
				return "", err
			}
		}
		return "400, and none reached the vendor", same("requests to A", s.a.count(), n)
	})
	for _, mode := range []string{"500", "429"} {
		for _, stream := range []bool{false, true} {
			s.check(fmt.Sprintf("vendor A answers %s, stream %v: B takes over at its price", mode, stream), func() (string, error) {
				s.a.set(mode)
				defer s.a.set("")
				time.Sleep(1100 * time.Millisecond) // past the cooldown of the check before
				e, r, err := s.asked(s.ada, prompt, stream, 200, price(6, 30))
				return e, errors.Join(err, same("provider", fmt.Sprint(r["provider"]), "vendor-b"))
			})
		}
	}
	time.Sleep(1100 * time.Millisecond)
	s.check("vendor A refuses the request: no failover, no charge", func() (string, error) {
		s.a.set("400")
		defer s.a.set("")
		n := s.b.count()
		e, _, err := s.asked(s.ada, prompt, false, 400, 0)
		return e, errors.Join(err, same("requests to B", s.b.count(), n))
	})
	s.check("both vendors fail: an error, no charge, no hold", func() (string, error) {
		s.a.set("500")
		s.b.set("500")
		defer s.a.set("")
		defer s.b.set("")
		e, _, err := s.asked(s.ada, prompt, false, 500, 0)
		return e, err
	})
	time.Sleep(1100 * time.Millisecond)
	s.check("a stream breaks off half way", func() (string, error) {
		s.a.set("cut")
		defer s.a.set("")
		id := s.id("chat")
		a, err := s.chat(s.ada, id, prompt, true)
		c, err2 := s.settled(s.ada, id)
		rec, err3 := s.usage("trace_id=" + c.Ref)
		if len(rec) != 1 {
			return "", errors.Join(err2, err3, fmt.Errorf("%d records", len(rec)))
		}
		b, err4 := s.balance(s.ada)
		if c.Paid <= 0 || c.Paid > price(3, 15) {
			err4 = errors.Join(err4, fmt.Errorf("charged %d MCU", c.Paid))
		}
		return fmt.Sprintf("the client: %q (error: %v); weir: status %v, %v, cost %v; till: %s %d", tail(a.body), err, rec[0]["status"], rec[0]["error_kind"], rec[0]["cost"], c.State, c.Paid),
			errors.Join(err2, err3, err4, same("the cost", fmt.Sprint(rec[0]["cost_status"]), "estimated"), same("till's charge", c.Paid, mcu(rec[0]["cost"])), same("held", b.held, 0))
	})
	s.check("the same request sent twice is charged once", func() (string, error) {
		id := s.id("chat")
		before, err := s.balance(s.ada)
		var wg sync.WaitGroup
		codes := make([]int, 5)
		for i := range codes {
			wg.Go(func() { a, _ := s.chat(s.ada, id, prompt, false); codes[i] = a.status })
		}
		wg.Wait()
		c, err2 := s.settled(s.ada, id)
		after, err3 := s.balance(s.ada)
		slices.Sort(codes)
		return fmt.Sprintf("answers %v, %d MCU", codes, c.Paid), errors.Join(err, err2, err3, same("charged", before.balance-after.balance, price(3, 15)), same("answers", fmt.Sprint(codes), "[200 409 409 409 409]"))
	})
	s.check("a machine is charged as itself", func() (string, error) {
		g, err := s.till("POST", "/v1/customers/"+s.jobID+"/balances/MCU:grant", map[string]any{"amount": 100_000, "idempotencyKey": "job", "reason": "Trial"})
		if err == nil && g.status != 200 {
			err = fmt.Errorf("grant: %s", g)
		}
		if err != nil {
			return "", err
		}
		t, err := s.job.Token(s.ctx)
		if err != nil {
			return "", err
		}
		id := s.id("chat")
		if _, err := must(s.ctx, 200, "POST", appURL+"/api/chat", bearer(t), map[string]any{"id": id, "prompt": prompt}); err != nil {
			return "", err
		}
		return "", eventually(s.ctx, 10*time.Second, func() error {
			a, err := s.till("GET", "/v1/customers/"+s.jobID+"/balances/MCU", nil)
			return errors.Join(err, same("balance", a.num("balance"), 100_000-price(3, 15)))
		})
	})
	s.check("the role that reads costs does nothing else", func() (string, error) {
		id := s.id("chat")
		a, err := s.chat(s.ada, id, prompt, false)
		if err := errors.Join(err, same("the request", a.status, 200)); err != nil {
			return "", err
		}
		c, err := s.settled(s.ada, id)
		if err != nil {
			return "", err
		}
		billing, _, err := s.machine("billing", "weir.usage.read")
		if err != nil {
			return "", err
		}
		t, err := billing.Token(s.ctx)
		if err != nil {
			return "", err
		}
		mine, err := s.ada.token(s.ctx)
		if err != nil {
			return "", err
		}
		costs := modelsURL + "/weir/v1/app/costs/" + c.Ref
		a, err = must(s.ctx, 200, "GET", costs, bearer(t), nil)
		return "the app's costs: 200; all usage, prices, budgets, keys: 403; a user without the role: 403", errors.Join(err, same("the cost", mcu(a.str("cost")), c.Paid),
			s.status("a user", 403, "GET", costs, bearer(mine), nil),
			s.status("everybody's usage", 403, "GET", modelsURL+"/weir/v1/admin/usage/recent", bearer(t), nil),
			s.status("a price", 403, "PUT", modelsURL+"/weir/v1/admin/models/std-a", bearer(t), map[string]any{"price": map[string]any{"rates": map[string]string{"input_tokens": "0"}}}),
			s.status("a budget", 403, "PUT", modelsURL+"/weir/v1/admin/budgets/application:scribe", bearer(t), map[string]any{"limits": []any{}}),
			s.status("a key for another", 403, "POST", modelsURL+"/weir/v1/admin/keys", bearer(t), map[string]any{"name": "x"}),
			s.status("a key of its own", 403, "POST", modelsURL+"/weir/v1/me/keys", bearer(t), map[string]any{"name": "x"}))
	})
	s.check("weir's own budget refuses: no charge", func() (string, error) {
		t, err := s.ops.token(s.ctx)
		if err != nil {
			return "", err
		}
		subject := modelsURL + "/weir/v1/admin/budgets/application:scribe"
		if _, err := must(s.ctx, 200, "PUT", subject, bearer(t), map[string]any{"limits": []any{map[string]string{"window": "day", "max": "0.001"}}}); err != nil {
			return "", err
		}
		e, r, err := s.asked(s.ada, prompt, false, 429, 0)
		d, err2 := call(s.ctx, "DELETE", subject, bearer(t), nil)
		return fmt.Sprintf("%v; %s", r["error_kind"], e), errors.Join(err, err2, same("the budget's removal", d.status/100, 2))
	})
}

func tail(b []byte) string { s := strings.TrimSpace(string(b)); return s[max(0, len(s)-60):] }

func (s *suite) credit() {
	s.check("a user cannot call models past the app", func() (string, error) {
		t, err := s.bob.token(s.ctx)
		if err != nil {
			return "", err
		}
		in := map[string]any{"name": "mine"}
		if err := s.status("a key through quay", 403, "POST", modelsURL+"/weir/v1/me/keys", bearer(t), in); err != nil {
			return "", err
		}
		// Whoever has such a key all the same, as from weir itself, gets no
		// model for it.
		a, err := must(s.ctx, 201, "POST", local(portWeir, "/weir/v1/me/keys"), bearer(t), in)
		if err != nil {
			return "", err
		}
		n := s.a.count()
		for _, model := range []string{"standard", "next"} {
			ask := map[string]any{"model": model, "messages": []any{map[string]string{"role": "user", "content": "hello"}}}
			err = errors.Join(err, s.status(model, 403, "POST", modelsURL+"/v1/chat/completions", bearer(a.str("key")), ask))
		}
		return "a key of their own: 403 at quay; with one from weir, both models: 403, none reached the vendor", errors.Join(err, same("requests to A", s.a.count(), n))
	})
	s.check("without credit a request is refused", func() (string, error) {
		n := s.a.count()
		for range 3 {
			a, err := s.chat(s.bob, s.id("chat"), "hello", false)
			if err := errors.Join(err, same("answer", a.str("error"), "insufficient_credit"), same("status", a.status, 402)); err != nil {
				return "", err
			}
		}
		return "3 requests: 402, none reached the vendor", same("requests to A", s.a.count(), n)
	})
	s.check("10 requests at once on credit for a few", func() (string, error) {
		if err := s.grant(s.bob, 50_000); err != nil {
			return "", err
		}
		var wg sync.WaitGroup
		codes, ids := make([]int, 10), make([]string, 10)
		for i := range codes {
			ids[i] = s.id("chat")
			wg.Go(func() { a, _ := s.chat(s.bob, ids[i], "in=1000 out=200", false); codes[i] = a.status })
		}
		wg.Wait()
		served, cost := 0, int64(0)
		for i, code := range codes {
			switch code {
			case 200:
				c, err := s.settled(s.bob, ids[i])
				if err != nil {
					return "", err
				}
				served++
				cost += c.Paid
			case 402:
			default:
				return "", fmt.Errorf("a request got %d", code)
			}
		}
		b, err := s.balance(s.bob)
		if served == 0 || b.balance < 0 {
			err = errors.Join(err, fmt.Errorf("%d served, balance %d", served, b.balance))
		}
		return fmt.Sprintf("%d served, %d refused with 402, 50000 − %d = %d MCU", served, 10-served, cost, b.balance),
			errors.Join(err, same("balance", b, balance{50_000 - cost, 50_000 - cost, 0}))
	})
	s.check("a long prompt is held for, and one too long refused", func() (string, error) {
		before, err := s.balance(s.bob)
		n := s.a.count()
		poor, err2 := s.chat(s.bob, s.id("chat"), long(30_000), false)
		huge, err3 := s.chat(s.ada, s.id("chat"), long(300_000), false)
		if err := errors.Join(err, err2, err3, same("bob's request", poor.status, 402), same("a prompt of 300 kB", huge.status, 413), same("requests to A", s.a.count(), n)); err != nil {
			return "", err
		}
		after, err := s.balance(s.bob)
		e, _, err2 := s.asked(s.ada, long(30_000), false, 200, priced(30_000, 300, 3, 15))
		c, err3 := s.settled(s.ada, s.last())
		return fmt.Sprintf("30000 tokens for bob, who has %d MCU: 402; for ada, held %d: %s", before.available, c.Max, e),
			errors.Join(err, err2, err3, same("bob's balance", after, before), same("a cost within the hold", c.Cost <= c.Max, true))
	})
}

// long is a prompt of n bytes, and as many tokens.
func long(n int) string {
	head := fmt.Sprintf("in=%d out=300 ", n)
	return head + strings.Repeat("x", n-len(head))
}

func (s *suite) prefer(u *user, p map[string]any) error {
	a, err := u.as(s.ctx, "PUT", "http://notify.localhost:27080/v1/preferences", p)
	if err == nil && a.status != 200 {
		err = fmt.Errorf("preferences: %s", a)
	}
	return err
}

// mailed waits until an address has exactly want mails with part in their
// subject.
func (s *suite) mailed(u *user, part string, want int) error {
	return eventually(s.ctx, 12*time.Second, func() error {
		list, err := mails(s.ctx, u.email)
		return errors.Join(err, same("mails with "+part, matching(list, part), want))
	})
}

func (s *suite) notify() {
	s.check("a payment, a refund and a charge are told once each", func() (string, error) {
		if _, err := s.tellPaid(s.ada); err != nil {
			return "", err
		}
		for i, cents := range []int64{200, 300} {
			p := s.payment(s.li, "pay-refunded").Payment
			p.AmountRefunded = 200 + 300*int64(i)
			id := fmt.Sprintf("refund-%d", i+1)
			if err := s.tell("evt-"+id, tillevent.RefundSucceeded, tillevent.RefundData{AppID: s.app, UserID: s.li.id, Payment: p,
				Refund: tillevent.Refund{ID: id, PaymentID: p.ID, Amount: cents, Currency: "usd", Status: "succeeded", CreateTime: s.now().UTC()}}); err != nil {
				return "", err
			}
		}
		// Three refusals and one tellings a day.
		return "receipts, refunds, charges and the end of credit", errors.Join(
			s.mailed(s.ada, "Payment received: 5.00 USD", 1), s.mailed(s.ada, "You used 0.0081 USD", 4),
			s.mailed(s.li, "2.00 USD", 1), s.mailed(s.li, "3.00 USD", 1),
			s.mailed(s.bob, "Your credit has run out", 1))
	})
	s.check("what a receipt says", func() (string, error) {
		list, err := mails(s.ctx, s.ada.email)
		for _, m := range list {
			if strings.Contains(m.Subject, "Payment received") {
				text := strings.Join(strings.Fields(m.Text), " ")
				if strings.Contains(text, "for  ") || strings.Contains(m.Text, "for .") || !strings.Contains(text, "5 USD of credit") {
					err = errors.New("it does not say what was bought")
				}
				return text, err
			}
		}
		return "", errors.Join(err, errors.New("no receipt"))
	})
	s.check("mail in the user's language, once they chose it", func() (string, error) {
		if err := s.prefer(s.li, map[string]any{"locale": "zh-CN", "timeZone": "Asia/Shanghai"}); err != nil {
			return "", err
		}
		_, err := s.tellPaid(s.li)
		if err := errors.Join(err, s.grant(s.li, 5_000_000)); err != nil {
			return "", err
		}
		if _, _, err := s.asked(s.li, "in=1200 out=300", false, 200, 8100); err != nil {
			return "", err
		}
		return "付款成功, 本次使用", errors.Join(s.mailed(s.li, "付款成功：5.00 USD", 1), s.mailed(s.li, "本次使用 0.0081 美元", 1))
	})
	s.check("opting out of mail keeps the inbox", func() (string, error) {
		if err := s.prefer(s.li, map[string]any{"locale": "zh-CN", "optOuts": []any{map[string]string{"category": "usage", "channel": "CHANNEL_EMAIL"}}}); err != nil {
			return "", err
		}
		s.optedOut = s.seq
		if _, _, err := s.asked(s.li, "in=1000 out=100", false, 200, 4500); err != nil {
			return "", err
		}
		if err := eventually(s.ctx, 10*time.Second, func() error {
			a, err := s.li.as(s.ctx, "GET", "http://notify.localhost:27080/v1/inbox", nil)
			if err == nil && !strings.Contains(string(a.body), "0.0045") {
				err = errors.New("nothing in the inbox")
			}
			return err
		}); err != nil {
			return "", err
		}
		return "in the inbox, not in the mail", s.mailed(s.li, "0.0045", 0)
	})
	s.check("quiet hours hold back chat, not mail", func() (string, error) {
		now := s.now().UTC()
		end := now.Add(12 * time.Second).Truncate(time.Minute).Add(time.Minute)
		s.quietEnd = end.Add(-s.offset)
		if err := s.prefer(s.ada, map[string]any{"timeZone": "UTC", "quietHours": map[string]string{"start": now.Add(-time.Hour).Format("15:04"), "end": end.Format("15:04")}}); err != nil {
			return "", err
		}
		s.heard = s.robot.count()
		a, err := call(s.ctx, "POST", local(portBellHTTP, "/v1/notifications"), bearer(s.secrets["BELL_KEY"]), map[string]any{
			"recipient": map[string]string{"userId": s.ada.id, "feishuGroup": "ops"}, "template": "credit.low", "data": map[string]string{"left": "0"}, "idempotencyKey": "quiet"})
		if err == nil && a.status != 200 {
			err = fmt.Errorf("bell: %s", a)
		}
		if err := errors.Join(err, s.mailed(s.ada, "Your credit has run out", 1)); err != nil {
			return "", err
		}
		again, err := call(s.ctx, "POST", local(portBellHTTP, "/v1/notifications"), bearer(s.secrets["BELL_KEY"]), map[string]any{
			"recipient": map[string]string{"userId": s.ada.id, "feishuGroup": "ops"}, "template": "credit.low", "data": map[string]string{"left": "0"}, "idempotencyKey": "quiet"})
		return "mail at once; chat waits for " + end.Format("15:04") + " UTC; sent again: a duplicate", errors.Join(err, same("chat messages", s.robot.count(), s.heard), same("duplicate", fmt.Sprint(again.get("duplicate")), "true"))
	})
}

func (s *suite) flags() {
	on := func(n int) (map[int]bool, error) {
		a, err := s.cohort(n)
		m := map[int]bool{}
		l, _ := a.get("on").([]any)
		for _, v := range l {
			m[int(number(v))] = true
		}
		return m, err
	}
	const n = 10000
	var quarter map[int]bool
	var v25 int64
	// Before the checks whose many evaluations use up the app's rate limit.
	s.check("nobody forges an event of till's at mast", func() (string, error) {
		count := func() (string, error) { return s.sql("mast", "SELECT count(*) FROM events WHERE name LIKE 'till.%'") }
		before, err := count()
		if err != nil {
			return "", err
		}
		for _, key := range []string{"MAST_KEY", "MAST_READ_KEY"} {
			a, err := must(s.ctx, 200, "POST", local(portMastHTTP, "/v1/apps/"+s.app+"/events:ingest"), bearer(s.secrets[key]), map[string]any{"events": []any{
				map[string]string{"eventId": "till:evt_forged", "name": "till.payment.succeeded", "subjectId": s.li.id, "env": "prod"},
				map[string]string{"name": "till.payment.succeeded", "subjectId": s.li.id, "source": "platform:till", "env": "prod"}}})
			if err := errors.Join(err, same("rejected", a.num("rejected"), 2), same("accepted", a.num("accepted"), 0)); err != nil {
				return "", fmt.Errorf("%w: %s", err, a)
			}
		}
		time.Sleep(time.Second) // what is accepted is stored a moment later
		after, err := count()
		return "by its ID and by its source, with either key", errors.Join(err, same("events of till's", after, before))
	})
	s.check("published to 25%: in the app within seconds", func() (string, error) {
		v, took, err := s.publish(fmt.Sprintf(flagDoc, 25), "a quarter")
		if err != nil {
			return "", err
		}
		v25 = v
		if quarter, err = on(n); err != nil {
			return "", err
		}
		again, err := on(n)
		share := float64(len(quarter)) / n * 100
		if math.Abs(share-25) > 1.5 {
			err = errors.Join(err, errors.New("not a quarter"))
		}
		for i := range n {
			if quarter[i] != again[i] {
				return "", fmt.Errorf("user-%d changes from one request to the next", i)
			}
		}
		return fmt.Sprintf("v%d after %s; %.2f%% of %d users, the same when asked again", v, took.Round(time.Millisecond), share, n), err
	})
	s.check("the app, mast and the edge agree on every user", func() (string, error) {
		for i := range 40 {
			a, err := must(s.ctx, 200, "POST", s.mast(":evaluate"), bearer(s.secrets["MAST_KEY"]), map[string]any{"flagKey": "new-model", "caller": map[string]string{"subject": fmt.Sprintf("user-%d", i)}})
			if err != nil {
				return "", err
			}
			if got := strings.Contains(string(a.body), `"variant":"on"`); got != quarter[i] {
				return "", fmt.Errorf("user-%d: mast says %s, the app %v", i, a, quarter[i])
			}
		}
		var evidence []string
		for _, u := range []*user{s.ada, s.li, s.bob} {
			me, err := u.as(s.ctx, "GET", appURL+"/api/me", nil)
			edge, err2 := u.as(s.ctx, "GET", "http://flags.localhost:27080/v1/edge/apps/"+s.app+"/envs/prod/snapshot", nil)
			if err := errors.Join(err, err2, same("the edge's status", edge.status, 200),
				same("the edge's flag", fmt.Sprint(edge.get("flags", "new-model", "value")), fmt.Sprint(me.get("new_model")))); err != nil {
				return edge.String(), err
			}
			evidence = append(evidence, fmt.Sprint(me.get("new_model")))
		}
		return "40 made-up users at mast; ada, li, bob at the edge: " + strings.Join(evidence, ", "), nil
	})
	s.check("raised to 50%: nobody loses it", func() (string, error) {
		_, took, err := s.publish(fmt.Sprintf(flagDoc, 50), "half")
		if err != nil {
			return "", err
		}
		half, err := on(n)
		for i := range quarter {
			if !half[i] {
				return "", fmt.Errorf("user-%d lost it", i)
			}
		}
		return fmt.Sprintf("%.2f%% after %s", float64(len(half))/n*100, took.Round(time.Millisecond)), err
	})
	kill := func(killed bool) (int, time.Duration, error) {
		a, err := must(s.ctx, 200, "POST", s.mast("/flags/new-model:kill"), bearer(s.secrets["MAST_OPERATOR"]), map[string]any{"killed": killed, "comment": "chain"})
		if err != nil {
			return 0, 0, err
		}
		took, err := s.applied(a.num("version"))
		m, err2 := on(n)
		return len(m), took, errors.Join(err, err2)
	}
	s.check("killed while the app is turned off, which reaches its backend alone", func() (string, error) {
		turn := func(what string) error {
			_, err := must(s.ctx, 200, "POST", local(portMastHTTP, "/v1/admin/apps/"+s.app+":"+what), bearer(s.secrets["MAST_OPERATOR"]), map[string]any{})
			return err
		}
		before, err := on(n)
		if err := errors.Join(err, turn("disable")); err != nil {
			return "", err
		}
		off := s.status("the app's key", 403, "POST", s.mast(":evaluate"), bearer(s.secrets["MAST_READ_KEY"]), map[string]any{"flagKey": "new-model"})
		begin := time.Now()
		_, killing := must(s.ctx, 200, "POST", s.mast("/flags/new-model:kill"), bearer(s.secrets["MAST_OPERATOR"]), map[string]any{"killed": true, "comment": "while off"})
		reached := eventually(s.ctx, 10*time.Second, func() error {
			m, err := on(n)
			return errors.Join(err, same("users", len(m), 0))
		})
		took := time.Since(begin)
		if err := errors.Join(off, killing, reached, turn("enable")); err != nil {
			return "", err
		}
		back, _, err := kill(false)
		return "after " + took.Round(time.Millisecond).String(), errors.Join(err, same("users once on and restored", back, len(before)))
	})
	s.check("killed, rolled back while killed, restored", func() (string, error) {
		killed, took, err := kill(true)
		if err := errors.Join(err, same("users while killed", killed, 0)); err != nil {
			return "", err
		}
		a, err := must(s.ctx, 200, "POST", s.mast("/releases:rollback"), bearer(s.secrets["MAST_OPERATOR"]), map[string]any{"targetVersion": v25, "comment": "back"})
		if err != nil {
			return "", err
		}
		if _, err := s.applied(a.num("version")); err != nil {
			return "", err
		}
		still, err := on(n)
		if err := errors.Join(err, same("users after the rollback", len(still), 0)); err != nil {
			return "", err
		}
		restored, _, err := kill(false)
		return fmt.Sprintf("off for all after %s; still off after the rollback to v%d; %d users once restored, as in v%d", took.Round(time.Millisecond), v25, restored, v25), errors.Join(err, same("users", restored, len(quarter)))
	})
	s.check("a user's request takes the model of their flag", func() (string, error) {
		if _, _, err := s.publish(`{"flags":{"new-model":{"default":"off","rules":[{"id":"named","subjects":["`+s.li.id+`"],"serve":"on"}]}}}`, "li alone"); err != nil {
			return "", err
		}
		e, r, err := s.asked(s.li, "in=1200 out=300", false, 200, priced(1200, 300, 1, 5))
		e2, r2, err2 := s.asked(s.ada, "in=1200 out=300", false, 200, priced(1200, 300, 3, 15))
		return e + " | " + e2, errors.Join(err, err2, same("li's route", fmt.Sprint(r["route"]), "next"), same("ada's route", fmt.Sprint(r2["route"]), "standard"))
	})
	s.check("a model without a price is refused: no call, no charge", func() (string, error) {
		t, err := s.ops.token(s.ctx)
		if err != nil {
			return "", err
		}
		model, n := modelsURL+"/weir/v1/admin/models/next-a", s.a.count()
		d, err := call(s.ctx, "DELETE", model, bearer(t), nil)
		if err := errors.Join(err, same("the price's removal", d.status/100, 2)); err != nil {
			return "", err
		}
		e, r, err := s.asked(s.li, usual, false, 503, 0)
		calls := s.a.count() - n
		_, err2 := must(s.ctx, 200, "PUT", model, bearer(t), nextPrice)
		_, _, err3 := s.asked(s.li, usual, false, 200, priced(1200, 300, 1, 5)) // priced again
		return fmt.Sprintf("the user: 503; weir: %v %v, %v; %s", r["status"], r["error_kind"], r["cost_status"], e), errors.Join(err, err2, err3,
			same("requests to the vendor", calls, 0), same("weir's answer", number(r["status"]), 403), same("the kind", fmt.Sprint(r["error_kind"]), "unpriced"))
	})
	s.check("an invalid document is refused, the app keeps its own", func() (string, error) {
		a, err := call(s.ctx, "POST", s.mast("/releases"), bearer(s.secrets["MAST_OPERATOR"]), map[string]any{"documentJson": `{"flags":{"new-model":{"default":"sometimes"}}}`, "expectedBaseVersion": s.version})
		b, err2 := call(s.ctx, "POST", s.mast("/releases"), bearer(s.secrets["MAST_KEY"]), map[string]any{"documentJson": `{"flags":{"new-model":{"default":"sometimes"}}}`, "expectedBaseVersion": s.version})
		return fmt.Sprintf("operator: %d; a key that may publish: %d", a.status, b.status), errors.Join(err, err2, same("an operator", a.status, 400), same("a key that may publish", b.status, 400))
	})
	s.check("the app's key reads flags and changes nothing", func() (string, error) {
		read, base := bearer(s.secrets["MAST_READ_KEY"]), s.version
		doc := map[string]any{"documentJson": `{"flags":{"new-model":{"default":"on"}}}`, "expectedBaseVersion": base}
		_, err := must(s.ctx, 200, "POST", s.mast(":evaluate"), read, map[string]any{"flagKey": "new-model", "caller": map[string]string{"subject": "user-1"}})
		if err := errors.Join(err,
			s.status("publishing", 403, "POST", s.mast("/releases"), read, doc),
			s.status("killing", 403, "POST", s.mast("/flags/new-model:kill"), read, map[string]any{"killed": true}),
			s.status("rolling back", 403, "POST", s.mast("/releases:rollback"), read, map[string]any{"targetVersion": 1})); err != nil {
			return "", err
		}
		a, err := s.cohort(1)
		return "evaluates: 200; publishes, kills, rolls back: 403", errors.Join(err, same("the app's version", a.num("version"), base))
	})
	s.check("mast lists the app and has till's events", func() (string, error) {
		return "", eventually(s.ctx, 10*time.Second, func() error {
			a, err := must(s.ctx, 200, "GET", s.mast("/instances"), bearer(s.secrets["MAST_OPERATOR"]), nil)
			if err != nil {
				return err
			}
			list, _ := a.get("instances").([]any)
			if len(list) != 1 {
				return fmt.Errorf("instances: %s", a)
			}
			e, err := must(s.ctx, 200, "GET", local(portMastHTTP, "/v1/apps/"+s.app+"/events?env=prod&name=till.payment.succeeded&subject_id="+s.ada.id), bearer(s.secrets["MAST_KEY"]), nil)
			if l, _ := e.get("events").([]any); len(l) != 1 {
				err = errors.Join(err, fmt.Errorf("till's events of ada: %s", e))
			}
			return err
		})
	})
}
