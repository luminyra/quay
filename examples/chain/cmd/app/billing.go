package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	bell "github.com/luminyra/bell/sdk"
	paymentv1 "github.com/luminyra/till/api/gen/go/till/payment/v1"
	"github.com/luminyra/till/sdk/usage"
	"github.com/luminyra/toll"
)

// currency is the app's own, which its packs in till credit: MCU, millionths
// of a US dollar, since a request costs fractions of a cent.
const currency = "MCU"

// charging is how the app charges. Its times are short for the checks to
// see their ends; till/sdk/usage has defaults for an app that people use.
func (a *app) charging() usage.Config {
	return usage.Config{CallTimeout: 20 * time.Second, Grace: 10 * time.Second, UnknownGrace: 10 * time.Second, Settled: a.settled}
}

func chargeID(user, request string) string { return user + ":" + request }

// What is held for a request before weir is asked: the most it may cost. A
// prompt has no more tokens than bytes, but for the few that frame a message,
// and an answer no more than it was allowed. The prices are those of the
// dearest model that weir may choose, in MCU a token, and go up with it.
//
// What a request costs beyond its hold is taken too, but only while the
// customer has it, so an app that holds too little gives some away.
const (
	inputPrice  = 6
	outputPrice = 30
	framing     = 100
	maxTokens   = 500
	maxPrompt   = 64 << 10 // bytes
)

func maxCost(prompt string) int64 {
	return int64(len(prompt)+framing)*inputPrice + maxTokens*outputPrice
}

// withheld is weir's error kind of a request that weir could not account
// for and therefore did not let end. That is no fault of the customer's, who
// got no whole answer, so it is free, whatever the vendor took. The app logs
// each, since its owner pays the vendor for it.
const withheld = "usage_unavailable"

// checkCosts fails when weir cannot say what requests cost: then it would
// know of none, and all would be free. A weir that is away may still.
func (a *app) checkCosts(ctx context.Context) error {
	t, err := a.billing.Token(ctx)
	if err == nil {
		err = a.weir(ctx, "GET", "/weir/v1/app/usage", "Bearer "+t, nil, new(any))
	}
	if refused, ok := errors.AsType[*weirError](err); ok && (refused.status == 403 || refused.status == 404) {
		return fmt.Errorf("weir does not tell the app its costs; it takes a weir with /weir/v1/app/costs and the role weir.usage.read: %w", err)
	}
	if err != nil {
		slog.Warn("weir cannot be asked for costs yet", slog.Any("error", err))
	}
	return nil
}

// cost is the app's meter: what weir says of the request with the charge's
// trace ID, but for what it withheld.
func (a *app) cost(ctx context.Context, c usage.Charge) (usage.Reading, error) {
	t, err := a.billing.Token(ctx)
	if err != nil {
		return usage.Reading{}, err
	}
	var trace struct {
		Status   string      `json:"status"`
		Settled  bool        `json:"settled"`
		Cost     toll.Amount `json:"cost"` // of all requests, in nano-dollars
		Requests []struct {  // the first 100, of which a charge here has one
			ErrorKind string      `json:"error_kind"`
			Cost      toll.Amount `json:"cost"`
		} `json:"requests"`
	}
	err = a.weir(ctx, "GET", "/weir/v1/app/costs/"+c.Ref, "Bearer "+t, nil, &trace)
	var refused *weirError
	switch {
	case errors.As(err, &refused) && refused.status == http.StatusNotFound:
		return usage.Reading{Status: usage.Absent}, nil
	case err != nil:
		return usage.Reading{}, err
	case trace.Settled:
		cost := int64(trace.Cost)
		for _, r := range trace.Requests {
			if r.ErrorKind == withheld {
				slog.WarnContext(ctx, "a request was free, since weir withheld its answer",
					slog.String("charge", c.ID), slog.String("trace", c.Ref), slog.String("cost", r.Cost.String()))
				cost -= int64(r.Cost)
			}
		}
		return usage.Reading{Status: usage.Final, Cost: (cost + 999) / 1000}, nil // rounded up
	case trace.Status == "unknown":
		return usage.Reading{Status: usage.Unknown}, nil
	}
	return usage.Reading{Status: usage.Pending}, nil
}

// answeredBy returns the trace to find the cost of the call by: weir says
// under which it recorded the call. That is another than was sent only by a
// mistake in the app, such as a malformed traceparent.
func answeredBy(sent string, h http.Header) string {
	got := h.Get("X-Weir-Trace-Id")
	if got == "" || got == sent { // none in an answer that is not weir's, such as quay's
		return sent
	}
	slog.Error("weir recorded a request under another trace than the app sent", slog.String("sent", sent), slog.String("recorded", got))
	return got
}

func usd(mcu int64) string { return (toll.Amount(mcu) * 1000).String() }

func (a *app) left(ctx context.Context, user string) (string, error) {
	b, err := a.till.Credits.GetBalance(ctx, &paymentv1.GetBalanceRequest{CustomerId: user, Currency: currency})
	return usd(b.GetAvailable()), err
}

// settled hears of every charge that ended.
func (a *app) settled(ctx context.Context, c usage.Charge) error {
	if err := a.tell(ctx, c); err != nil {
		return err // and is called again
	}
	a.mu.Lock()
	answered := a.answered[c.ID]
	delete(a.answered, c.ID)
	a.mu.Unlock()
	log := slog.With(slog.String("charge", c.ID), slog.String("trace", c.Ref))
	switch {
	case c.State == usage.Unpriced:
		log.Warn("the cost is not known: look into it")
	case c.State == usage.Unmetered && answered:
		log.Error("an answer was free, since weir knows nothing of it: does the application there still have durable_usage?")
	case c.State == usage.Unmetered:
		log.Warn("weir knows nothing of a request")
	case c.State == usage.Short:
		log.Warn("a request cost more than was held, and than the customer had left", slog.Int64("cost", c.Cost), slog.Int64("paid", c.Paid))
	}
	return nil
}

// tell has bell tell the customer what a request cost, once.
func (a *app) tell(ctx context.Context, c usage.Charge) error {
	if c.Paid == 0 {
		return nil
	}
	left, err := a.left(ctx, c.Customer)
	if err != nil {
		return err
	}
	_, _, err = a.bell.Send(ctx, bell.Message{UserID: c.Customer, Template: "charge.posted", IdempotencyKey: "charge:" + c.ID,
		Data: map[string]string{"request": strings.TrimPrefix(c.ID, c.Customer+":"), "amount": usd(c.Paid), "left": left}})
	return err
}

// lowCredit has bell tell the customer, once a day, that their credit ran
// out. It is best effort: the refused request says so too.
func (a *app) lowCredit(ctx context.Context, user string) {
	left, err := a.left(ctx, user)
	if err == nil {
		_, _, err = a.bell.Send(ctx, bell.Message{UserID: user, FeishuGroup: "ops", Template: "credit.low",
			IdempotencyKey: "low:" + user + ":" + time.Now().UTC().Format(time.DateOnly), Data: map[string]string{"left": left}})
	}
	if err != nil {
		slog.Warn("no low credit notice", slog.String("user", user), slog.Any("error", err))
	}
}
