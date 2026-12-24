package main

import (
	"context"
	"errors"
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
	return usage.Config{CallTimeout: 20 * time.Second, Grace: 10 * time.Second, Settled: a.tell}
}

func chargeID(user, request string) string { return user + ":" + request }

// cost is the app's meter: what weir says of the request with the charge's
// trace ID.
func (a *app) cost(ctx context.Context, c usage.Charge) (usage.Reading, error) {
	t, err := a.billing.Token(ctx)
	if err != nil {
		return usage.Reading{}, err
	}
	var trace struct {
		Status  string      `json:"status"`
		Settled bool        `json:"settled"`
		Cost    toll.Amount `json:"cost"` // nano-dollars
	}
	err = a.weir(ctx, "GET", "/weir/v1/app/costs/"+c.Ref, "Bearer "+t, nil, &trace)
	var refused *weirError
	switch {
	case errors.As(err, &refused) && refused.status == http.StatusNotFound:
		return usage.Reading{Status: usage.Absent}, nil
	case err != nil:
		return usage.Reading{}, err
	case trace.Settled:
		return usage.Reading{Status: usage.Final, Cost: (int64(trace.Cost) + 999) / 1000}, nil // rounded up
	case trace.Status == "unknown":
		return usage.Reading{Status: usage.Unknown}, nil
	}
	return usage.Reading{Status: usage.Pending}, nil
}

func usd(mcu int64) string { return (toll.Amount(mcu) * 1000).String() }

func (a *app) left(ctx context.Context, user string) (string, error) {
	b, err := a.till.Credits.GetBalance(ctx, &paymentv1.GetBalanceRequest{CustomerId: user, Currency: currency})
	return usd(b.GetAvailable()), err
}

// tell has bell tell the customer what a request cost, once.
func (a *app) tell(ctx context.Context, c usage.Charge) error {
	if c.State == usage.Unpriced {
		slog.Warn("the cost is not known: look into it", slog.String("charge", c.ID), slog.String("trace", c.Ref))
	}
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
