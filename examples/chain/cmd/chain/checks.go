package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/luminyra/till/sdk/usage"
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

// buy buys a pack as the user, pays it at the fake Stripe and waits for the
// credit. It returns till's payment.
func (s *suite) buy(u *user, pack string, credit int64) (answer, error) {
	before, err := s.balance(u)
	if err != nil {
		return answer{}, err
	}
	p, err := s.order(u, pack)
	if err != nil {
		return p, err
	}
	if err := s.confirm(p, "pm_card_visa"); err != nil {
		return p, err
	}
	return p, eventually(s.ctx, 20*time.Second, func() error {
		b, err := s.balance(u)
		return errors.Join(err, same("balance", b.balance, before.balance+credit))
	})
}

func (s *suite) order(u *user, pack string) (answer, error) {
	p, err := u.as(s.ctx, "POST", payURL+"/v1/payments", map[string]any{"customerId": u.id, "pack": pack, "idempotencyKey": s.id("order-" + u.id)})
	if err == nil && (p.status != 200 || p.str("clientSecret") == "") {
		err = fmt.Errorf("till made no payment: %s", p)
	}
	return p, err
}

func (s *suite) confirm(p answer, card string) error {
	a, err := call(s.ctx, "POST", local(portStripe, "/fake/payment_intents/"+p.str("clientSecret")+"/confirm"), nil, url.Values{"payment_method": {card}})
	if err == nil && a.status/100 != 2 && card == "pm_card_visa" {
		err = fmt.Errorf("the fake Stripe: %s", a)
	}
	return err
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
