package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"time"

	tillevent "github.com/luminyra/till/event"
	"github.com/luminyra/till/sdk/go/usage"
	"github.com/nats-io/nats.go"
)

// same fails unless got is want.
func same[T comparable](what string, got, want T) error {
	if got != want {
		return fmt.Errorf("%s: %v, not %v", what, got, want)
	}
	return nil
}

func (s *suite) id(prefix string) string { s.seq++; return fmt.Sprintf("%s-%d", prefix, s.seq) }

// last is the ID of the request before.
func (s *suite) last() string { return fmt.Sprintf("chat-%d", s.seq) }

// chat asks the app's model through quay.
func (s *suite) chat(u *user, id, prompt string, stream bool) (answer, error) {
	return u.as(s.ctx, "POST", appURL+"/api/chat", map[string]any{"id": id, "prompt": prompt, "stream": stream})
}

// settled waits for the end of the charge of a request: over two minutes at
// most, which one takes that weir was killed during.
func (s *suite) settled(u *user, id string) (c usage.Charge, err error) {
	err = eventually(s.ctx, 150*time.Second, func() error {
		a, err := u.as(s.ctx, "GET", appURL+"/api/charges/"+id, nil)
		if err != nil {
			return err
		}
		if a.status == 404 {
			return stopNow{fmt.Errorf("the app has no charge %s", id)}
		}
		c = usage.Charge{}
		if json.Unmarshal(a.body, &c); c.ID == "" || c.State == usage.Open || c.State == usage.Priced {
			return fmt.Errorf("the charge is %q: %s", c.State, a)
		}
		return nil
	})
	return c, err
}

type balance struct{ balance, available, held int64 }

// balance is what the user reads of their credit, at till through quay.
func (s *suite) balance(u *user) (balance, error) {
	a, err := u.as(s.ctx, "GET", payURL+"/v1/customers/"+u.id+"/balances/MCU", nil)
	if err == nil && a.status != 200 {
		err = fmt.Errorf("balance: %s", a)
	}
	return balance{a.num("balance"), a.num("available"), a.num("held")}, err
}

// ledger sums a user's statement at till by kind of entry, read with the
// app's key.
func (s *suite) ledger(u *user) (map[string]int64, int, error) {
	sums, n, page := map[string]int64{}, 0, ""
	for {
		a, err := must(s.ctx, 200, "GET", local(portTillHTTP, "/v1/customers/"+u.id+"/balances/MCU/entries?page_size=100&page_token="+url.QueryEscape(page)), bearer(s.secrets["TILL_KEY"]), nil)
		if err != nil {
			return nil, 0, err
		}
		list, _ := a.get("entries").([]any)
		for _, e := range list {
			m := e.(map[string]any)
			sums[m["kind"].(string)] += number(m["amount"])
			n++
		}
		if page = a.str("nextPageToken"); page == "" {
			return sums, n, nil
		}
	}
}

// usage is weir's records of a trace, or those that query selects.
func (s *suite) usage(query string) ([]map[string]any, error) {
	t, err := s.ops.token(s.ctx)
	if err != nil {
		return nil, err
	}
	a, err := must(s.ctx, 200, "GET", modelsURL+"/weir/v1/admin/usage/recent?limit=500&"+query, bearer(t), nil)
	if err != nil {
		return nil, err
	}
	var page struct{ Requests []map[string]any }
	json.Unmarshal(a.body, &page)
	return page.Requests, nil
}

// grant has the app's backend give a user credit, which a payment would: till
// takes none without a provider.
func (s *suite) grant(u *user, amount int64) error {
	before, err := s.balance(u)
	if err != nil {
		return err
	}
	a, err := s.till("POST", "/v1/customers/"+u.id+"/balances/MCU:grant", map[string]any{"amount": amount, "idempotencyKey": s.id("grant-" + u.id), "reason": "Trial"})
	if err := errors.Join(err, same("the grant", a.status, 200)); err != nil {
		return fmt.Errorf("%w: %s", err, a)
	}
	b, err := s.balance(u)
	return errors.Join(err, same("balance", b.balance, before.balance+amount))
}

// tell publishes an event as till does. It is of what till cannot do here, or
// not yet, and has bell, mast and the app take it by till's contract.
func (s *suite) tell(id string, typ tillevent.Type, data any) error {
	js, done, err := s.streams()
	if err != nil {
		return err
	}
	defer done()
	body, err := json.Marshal(tillevent.Message[any]{Type: typ, Timestamp: s.now().UTC(), Data: data})
	if err != nil {
		return err
	}
	m := nats.NewMsg(tillevent.Subject("", s.app, typ))
	m.Data = body
	m.Header.Set("Dove-Id", id)
	m.Header.Set(tillevent.HeaderType, string(typ))
	m.Header.Set(tillevent.HeaderApp, s.app)
	return eventually(s.ctx, 20*time.Second, func() error { _, err := js.PublishMsg(s.ctx, m); return err })
}

// payment is a pack of 5 USD that a user paid for, as till's events have it.
func (s *suite) payment(u *user, id string) tillevent.PaymentData {
	return tillevent.PaymentData{AppID: s.app, UserID: u.id, Payment: tillevent.Payment{ID: id, CustomerID: u.id, Purpose: "top_up", Amount: 500, Currency: "usd",
		Status: "succeeded", Description: "5 USD of credit", Pack: "usd-5", Credit: 5_000_000, CreditCurrency: "mcu", CreateTime: s.now().UTC(), SucceedTime: s.now().UTC()}}
}

// tellPaid tells that a user paid, and returns the ID of the payment.
func (s *suite) tellPaid(u *user) (string, error) {
	id := s.id("pay")
	return id, s.tell("evt-"+id, tillevent.PaymentSucceeded, s.payment(u, id))
}

// priced is what a request costs in MCU at a price per million tokens.
func priced(input, output, inRate, outRate int64) int64 { return input*inRate + output*outRate }

const flagDoc = `{"flags":{"new-model":{"description":"The new model","default":"off","rules":[{"id":"ramp","percent":%d,"serve":"on"}]}}}`

// publish releases a document at mast, as an operator, and waits for the
// app to run it.
func (s *suite) publish(doc, comment string) (int64, time.Duration, error) {
	a, err := must(s.ctx, 200, "POST", s.mast("/releases"), bearer(s.secrets["MAST_OPERATOR"]), map[string]any{"documentJson": doc, "comment": comment, "expectedBaseVersion": s.version})
	if err != nil {
		return 0, 0, err
	}
	v := a.num("version")
	took, err := s.applied(v)
	return v, took, err
}

func (s *suite) mast(path string) string {
	return local(portMastHTTP, "/v1/apps/"+s.app+"/envs/prod"+path)
}

func (s *suite) applied(version int64) (time.Duration, error) {
	s.version = version
	start := time.Now()
	err := eventually(s.ctx, 10*time.Second, func() error {
		a, err := s.cohort(1)
		return errors.Join(err, same("the app's version", a.num("version"), version))
	})
	return time.Since(start), err
}

func (s *suite) cohort(n int) (answer, error) {
	return must(s.ctx, 200, "GET", local(portApp, fmt.Sprintf("/debug/cohort?n=%d", n)), nil, nil)
}
