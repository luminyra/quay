// Command app is "Scribe", an example app of the Luminyra platform, written
// as an outside developer would: with the services' SDKs and public APIs
// alone. Its users sign in at ward, ask a model through weir and pay for
// what they used with prepaid credit in till; bell tells them what they
// spent and when their credit runs out, and mast decides who gets the new
// model. They also post to a feed at murmur, with files that they uploaded to
// crate.
//
// weir knows what a request cost and till keeps the credit, but neither
// knows of the other. The app connects them with their SDKs: weir/sdk gives
// each request a trace and reads what it cost, till/sdk/go/usage holds and takes
// that much, and billing.go says what a request may cost. It stands between
// crate and murmur in the same way, in posts.go.
//
// All of it runs on one machine, where the app talks to its gRPC services
// without TLS (Insecure) and to ward and weir over HTTP. Between machines,
// leave Insecure out and use https URLs.
package main

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"

	bell "github.com/luminyra/bell/sdk/go"
	"github.com/luminyra/cask/postgres"
	crate "github.com/luminyra/crate/sdk/go"
	mast "github.com/luminyra/mast/sdk/go"
	murmur "github.com/luminyra/murmur/sdk/go"
	"github.com/luminyra/seal"
	"github.com/luminyra/till/event"
	till "github.com/luminyra/till/sdk/go"
	"github.com/luminyra/till/sdk/go/usage"
	"github.com/luminyra/toll"
	"github.com/luminyra/vane"
	ward "github.com/luminyra/ward/sdk/go"
	weir "github.com/luminyra/weir/sdk/go"
	"github.com/luminyra/weir/sdk/go/meter"
)

type app struct {
	ward, appID, secret, self, models string

	verifier    *ward.Verifier
	costs       *weir.Client        // reads what requests cost
	provisioner *ward.MachineTokens // makes keys there
	till        *till.Client
	bell        *bell.Client
	flags       *vane.Flags
	syncer      *mast.Syncer
	reporter    *mast.Reporter
	charges     *usage.Charges
	posts       *posts
	http        *http.Client // for calls that answer at once
	streams     *http.Client // for models, which take their time

	mu     sync.Mutex
	logins map[string]login       // pending sign-ins by state
	keys   map[string]string      // each user's weir key
	making map[string]*sync.Mutex // held while a user's key is made
	paid   map[string][]string    // payment ID -> IDs of till's events about it
	dir    string
}

func env(name string) string {
	v := os.Getenv(name)
	if v == "" {
		fmt.Fprintln(os.Stderr, "app:", name, "is not set")
		os.Exit(2)
	}
	return v
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		slog.Error("app", slog.Any("error", err))
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	a := &app{ward: env("WARD_ISSUER"), appID: env("WARD_APP"), secret: env("WARD_SECRET_KEY"), self: env("APP_URL"),
		models: env("MODELS_URL"), dir: env("STATE_DIR"), http: &http.Client{Timeout: 10 * time.Second}, streams: &http.Client{Transport: &weir.Transport{}},
		logins: map[string]login{}, keys: map[string]string{}, making: map[string]*sync.Mutex{}, paid: map[string][]string{}}
	var err error
	if a.verifier, err = ward.NewVerifier(ward.VerifierConfig{Issuer: a.ward, Apps: []string{a.appID}, GatewaySecrets: []string{env("IDENTITY_SECRET")},
		JWKS: seal.JWKSConfig{AllowHTTP: true}}); err != nil {
		return err
	}
	billing, err := a.identify(ctx, "billing", env("BILLING_CODE"))
	if err != nil {
		return fmt.Errorf("the backend's own identity: %w", err)
	}
	if a.costs, err = weir.New(weir.ClientConfig{URL: a.models, Insecure: true, Tokens: billing}); err != nil {
		return err
	}
	if err := a.checkCosts(ctx); err != nil {
		return err
	}
	if a.provisioner, err = a.identify(ctx, "keys", env("KEYS_CODE")); err != nil {
		return fmt.Errorf("the backend's own identity: %w", err)
	}
	if a.till, err = till.Dial(till.ClientConfig{Address: env("TILL_ADDRESS"), Key: env("TILL_KEY"), Insecure: true}); err != nil {
		return err
	}
	defer a.till.Close()
	if a.bell, err = bell.Dial(bell.ClientConfig{Address: env("BELL_ADDRESS"), Key: env("BELL_KEY"), Insecure: true}); err != nil {
		return err
	}
	defer a.bell.Close()
	client, err := mast.Dial(mast.ClientConfig{Address: env("MAST_ADDRESS"), Key: env("MAST_KEY"), Insecure: true})
	if err != nil {
		return err
	}
	defer client.Close()
	a.reporter = mast.NewReporter(client, mast.ReporterConfig{AppID: a.appID, Env: "prod"})
	if a.flags, err = vane.New(vane.Document{}, vane.Options{Observe: a.reporter.Observe}); err != nil {
		return err
	}
	a.syncer = mast.NewSyncer(client, a.flags, mast.SyncConfig{AppID: a.appID, Env: "prod", Service: "scribe", CachePath: filepath.Join(a.dir, "flags.json")})
	if err := a.loadKeys(); err != nil {
		return err
	}
	db, err := sql.Open(postgres.Driver, env("DATABASE_URL"))
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, usage.Schema); err != nil {
		return fmt.Errorf("the table of charges: %w", err)
	}
	if _, err := db.ExecContext(ctx, postSchema); err != nil {
		return fmt.Errorf("the tables of posts: %w", err)
	}
	files, err := crate.Dial(crate.ClientConfig{Address: env("CRATE_ADDRESS"), Key: env("CRATE_KEY"), Insecure: true})
	if err != nil {
		return err
	}
	defer files.Close()
	feed, err := murmur.Dial(murmur.ClientConfig{Address: env("MURMUR_ADDRESS"), Key: env("MURMUR_KEY"), Insecure: true})
	if err != nil {
		return err
	}
	defer feed.Close()
	a.posts = &posts{db: db, files: files, feed: feed.Feed}
	events := natsConfig{url: env("NATS_URL"), account: env("NATS_ACCOUNT"), password: env("NATS_PASSWORD")}
	costs, err := meter.New(a.costs, meter.Config{Price: meter.RoundUp(toll.Micro)}, a.charging())
	if err != nil {
		return err
	}
	if a.charges, err = usage.New(a.till.Credits, costs, usage.NewPostgres(db), a.charging()); err != nil {
		return err
	}
	hook, err := till.Webhook{Secrets: []string{env("TILL_HOOK")},
		PaymentSucceeded: func(_ context.Context, m event.Message[event.PaymentData]) error {
			a.heard(m.ID, m.Data.Payment.ID)
			return nil
		},
		Refund: func(_ context.Context, m event.Message[event.RefundData]) error {
			a.heard(m.ID, m.Data.Payment.ID)
			return nil
		}}.Handler()
	if err != nil {
		return err
	}

	api := http.NewServeMux()
	api.HandleFunc("GET /api/me", a.me)
	api.HandleFunc("POST /api/chat", a.chat)
	api.HandleFunc("GET /api/charges/{id}", a.charge)
	api.HandleFunc("POST /api/posts", a.post)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("GET /auth/login", a.login)
	mux.HandleFunc("GET /auth/callback", a.callback)
	mux.HandleFunc("POST /auth/refresh", a.refresh)
	mux.Handle("POST /hooks/till", hook)
	mux.HandleFunc("GET /debug/cohort", a.cohort)      // direct only: quay has no route to it
	mux.HandleFunc("GET /debug/payments", a.debugPaid) // the same
	mux.Handle("/api/", a.verifier.HTTP(api))
	srv := &http.Server{Addr: env("LISTEN"), Handler: mux, ReadHeaderTimeout: 10 * time.Second}

	var wg sync.WaitGroup
	wg.Go(func() {
		if err := hearPosts(ctx, events, a.appID, a.posts.events()); err != nil {
			slog.Error("murmur's events", slog.Any("error", err))
		}
	})
	wg.Go(func() { a.posts.tidy(ctx) })
	wg.Go(func() { a.syncer.Run(ctx) })
	wg.Go(func() { a.reporter.Run(ctx) })
	wg.Go(func() { a.charges.Run(ctx) })
	wg.Go(func() {
		<-ctx.Done()
		stopping, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(stopping)
	})
	err = srv.ListenAndServe()
	wg.Wait()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func (a *app) heard(eventID, payment string) {
	a.mu.Lock()
	a.paid[payment] = append(a.paid[payment], eventID)
	a.mu.Unlock()
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func refuse(w http.ResponseWriter, status int, code string) {
	reply(w, status, map[string]string{"error": code})
}

// flagContext is who a flag is asked for: the caller that quay vouched for.
func flagContext(ctx context.Context, who ward.Identity) context.Context {
	return vane.NewContext(ctx, vane.FromIdentity(who.Pass()))
}

// newModel names the route that the caller's requests take.
func (a *app) newModel(ctx context.Context) bool { return a.flags.Bool(ctx, "new-model", false) }

func (a *app) me(w http.ResponseWriter, r *http.Request) {
	who, _ := ward.FromContext(r.Context())
	reply(w, 200, map[string]any{"user": who.UserID, "app": who.AppID, "machine": who.IsMachine(), "email": who.Email,
		"new_model": a.newModel(flagContext(r.Context(), who)), "flags_version": a.syncer.Version()})
}

type chatRequest struct {
	Prompt string `json:"prompt"`
	Stream bool   `json:"stream"`
	// ID names the request, so that one sent again is charged once.
	ID string `json:"id"`
}

func (a *app) chat(w http.ResponseWriter, r *http.Request) {
	who, _ := ward.FromContext(r.Context())
	var in chatRequest
	if json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in) != nil || in.Prompt == "" || in.ID == "" {
		refuse(w, 400, "bad_request")
		return
	}
	if len(in.Prompt) > maxPrompt {
		refuse(w, 413, "prompt_too_long")
		return
	}
	model := "standard"
	if a.newModel(flagContext(r.Context(), who)) {
		model = "next"
	}
	key, err := a.modelKey(r.Context(), who, r.Header.Get("Authorization"))
	if err != nil {
		slog.Error("no weir key", slog.String("user", who.UserID), slog.Any("error", err))
		refuse(w, 503, "models_unavailable")
		return
	}
	// The trace is the app's own, never one that came with the request: with
	// that, a user could mix up the costs of several.
	trace := weir.NewTrace()
	c, err := a.charges.Hold(r.Context(), usage.Request{ID: chargeID(who.UserID, in.ID), Customer: who.UserID, Currency: currency,
		Max: maxCost(in.Prompt), Ref: trace.ID(), Note: "Model request " + in.ID})
	switch {
	case errors.Is(err, usage.ErrNoCredit):
		a.lowCredit(r.Context(), who.UserID)
		refuse(w, 402, "insufficient_credit")
		return
	case errors.Is(err, usage.ErrExists):
		refuse(w, 409, "already_asked")
		return
	case errors.Is(err, usage.ErrInvalid): // the ID, which the caller chose
		refuse(w, 400, "bad_request_id")
		return
	case err != nil:
		slog.Error("no hold", slog.String("user", who.UserID), slog.Any("error", err))
		refuse(w, 503, "payments_unavailable")
		return
	}
	// Whatever comes of the call, it is charged by what weir says it cost,
	// also when the user leaves half way: weir then reads the answer to its
	// end, for 30 seconds at most, and the vendor charges for all of it.
	defer func() {
		c.Ref = recorded(trace)
		if !trace.Answered() {
			slog.Warn("weir did not answer a request", slog.String("charge", c.ID), slog.String("trace", c.Ref))
		}
		a.charges.Done(r.Context(), c)
	}()
	body, _ := json.Marshal(map[string]any{"model": model, "stream": in.Stream, "max_tokens": maxTokens,
		"messages": []any{map[string]string{"role": "user", "content": in.Prompt}}})
	ctx, cancel := context.WithDeadline(weir.WithTrace(r.Context(), trace), c.EndsAt)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", a.models+"/v1/chat/completions", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.streams.Do(req)
	if err != nil {
		refuse(w, 502, "models_unavailable")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode == 403 {
		// weir does not serve this to the app at all, as when the model has
		// no price. That is for the app's operator, not for its user.
		why, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		slog.Error("weir refuses the app a model", slog.String("model", model), slog.String("charge", c.ID), slog.String("error", string(why)))
		refuse(w, 503, "models_unavailable")
		return
	}
	h := w.Header()
	h.Set("X-Charge-Id", c.ID)
	h.Set("X-Model", model)
	h.Set("Content-Type", resp.Header.Get("Content-Type"))
	w.WriteHeader(resp.StatusCode)
	if _, err := io.Copy(flushing{w}, resp.Body); err != nil {
		panic(http.ErrAbortHandler) // the caller must see that the answer broke off
	}
}

// flushing sends each part of an answer on as it comes.
type flushing struct{ http.ResponseWriter }

func (f flushing) Write(b []byte) (int, error) {
	n, err := f.ResponseWriter.Write(b)
	f.ResponseWriter.(http.Flusher).Flush()
	return n, err
}

func (a *app) charge(w http.ResponseWriter, r *http.Request) {
	who, _ := ward.FromContext(r.Context())
	switch c, err := a.charges.Get(r.Context(), chargeID(who.UserID, r.PathValue("id"))); {
	case errors.Is(err, usage.ErrNotFound):
		refuse(w, 404, "not_found")
	case err != nil:
		refuse(w, 503, "charges_unavailable")
	default:
		reply(w, 200, c)
	}
}

// cohort lists which of n made-up subjects get the new model.
func (a *app) cohort(w http.ResponseWriter, r *http.Request) {
	n, _ := strconv.Atoi(cmp.Or(r.URL.Query().Get("n"), "10000"))
	on := []int{}
	for i := range n {
		ev := a.flags.Evaluate(vane.NewContext(r.Context(), vane.Context{Subject: fmt.Sprintf("user-%d", i), App: a.appID}), "new-model")
		if v, _ := ev.Value.(bool); v {
			on = append(on, i)
		}
	}
	reply(w, 200, map[string]any{"version": a.syncer.Version(), "on": on})
}

func (a *app) debugPaid(w http.ResponseWriter, _ *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	reply(w, 200, a.paid)
}
