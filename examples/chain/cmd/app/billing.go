package main

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	bell "github.com/luminyra/bell/sdk/go"
	paymentv1 "github.com/luminyra/till/api/gen/go/till/payment/v1"
	"github.com/luminyra/till/sdk/go/usage"
	"github.com/luminyra/toll"
	weir "github.com/luminyra/weir/sdk/go"
)

// currency is the app's own, which its packs in till credit: MCU, millionths
// of a US dollar, since a request costs fractions of a cent.
const currency = "MCU"

// charging is how the app charges. Its times are short for the checks to
// see their ends; till/sdk/go/usage has defaults for an app that people use.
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

// checkCosts fails when weir does not tell the app what requests cost: then
// nobody could be charged. A weir or a ward that is away may be back soon.
func (a *app) checkCosts(ctx context.Context) error {
	err := a.costs.Check(ctx)
	if errors.Is(err, weir.ErrUnavailable) || errors.Is(err, weir.ErrToken) {
		slog.Warn("weir cannot be asked for costs yet", slog.Any("error", err))
		return nil
	}
	return err
}

// recorded returns the trace to find the cost of a call by, which is the one
// that weir recorded it under. That is another than was sent only when
// something in between replaces trace IDs.
func recorded(t *weir.Trace) string {
	if t.ID() != t.Sent() {
		slog.Error("weir recorded a request under another trace than the app sent", slog.String("sent", t.Sent()), slog.String("recorded", t.ID()))
	}
	return t.ID()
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
	log := slog.With(slog.String("charge", c.ID), slog.String("trace", c.Ref))
	switch {
	case c.State == usage.Unpriced:
		log.Warn("the cost is not known: look into it")
	case c.State == usage.Unmetered:
		// Right for a request that weir did not answer, which the log says
		// too. Otherwise an answer was given away, and so is every next one.
		log.Error("a request was free, since weir knows nothing of it: if weir answered it, are the user's key and the app's machine of the same application there, and does that have durable_usage?")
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
