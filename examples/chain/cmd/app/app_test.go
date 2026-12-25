package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/luminyra/till/sdk/usage"
	ward "github.com/luminyra/ward/sdk"
	weir "github.com/luminyra/weir/sdk"
)

// testApp is an app whose weir answers with h.
func testApp(t *testing.T, h http.HandlerFunc) *app {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	tokens := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reply(w, 200, map[string]any{"access_token": "a.b.c", "token_type": "Bearer", "expires_in": 600})
	}))
	t.Cleanup(tokens.Close)
	key, _, err := ward.GenerateMachineKey()
	if err != nil {
		t.Fatal(err)
	}
	m, err := ward.NewMachineTokens(ward.MachineConfig{Issuer: tokens.URL, MachineID: "machine_0193a4c2-7d1e-7c3a-9b1f-2a3b4c5d6e7f", Key: key})
	if err != nil {
		t.Fatal(err)
	}
	costs, err := weir.New(weir.ClientConfig{URL: srv.URL, Insecure: true, Tokens: m})
	if err != nil {
		t.Fatal(err)
	}
	return &app{ward: "http://ward.test", self: "https://scribe.test", models: srv.URL, dir: t.TempDir(), http: srv.Client(), costs: costs, provisioner: m,
		logins: map[string]login{}, keys: map[string]string{}, making: map[string]*sync.Mutex{}, answered: map[string]bool{}}
}

// weir's word on the trace counts.
func TestRecorded(t *testing.T) {
	const other = "0af7651916cd43dd8448eb211c80319c"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(weir.TraceHeader, r.URL.Query().Get("as"))
	}))
	defer srv.Close()
	for _, as := range []string{"", other} {
		trace := weir.NewTrace()
		req, _ := http.NewRequestWithContext(weir.WithTrace(t.Context(), trace), "GET", srv.URL+"?as="+as, nil)
		resp, err := (&weir.Transport{}).RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if got, want := recorded(trace), cmp.Or(as, trace.Sent()); got != want {
			t.Errorf("recorded as %q: %q", as, got)
		}
	}
}

// An app must not start on a weir that knows of no costs, but may on one
// that is away.
func TestCheckCosts(t *testing.T) {
	none := map[string]any{"code": "NOT_FOUND", "details": []any{map[string]string{"reason": "WEIR_TRACE_NOT_FOUND"}}}
	if err := testApp(t, func(w http.ResponseWriter, _ *http.Request) { reply(w, 404, none) }).checkCosts(t.Context()); err != nil {
		t.Errorf("weir knows no such trace: %v", err)
	}
	for code, ok := range map[int]bool{503: true, 401: false, 403: false, 404: false} {
		a := testApp(t, func(w http.ResponseWriter, _ *http.Request) { reply(w, code, map[string]any{}) })
		if err := a.checkCosts(t.Context()); (err == nil) != ok {
			t.Errorf("weir answers %d: %v", code, err)
		}
	}
}

// What is held covers the prompt too.
func TestMaxCost(t *testing.T) {
	for _, n := range []int{1, 1000, maxPrompt} {
		if got, want := maxCost(strings.Repeat("x", n)), int64(n*inputPrice+maxTokens*outputPrice); got < want {
			t.Errorf("%d held for %d tokens, which may cost %d", got, n, want)
		}
	}
}

// An answer that nobody is charged for is an alarm.
func TestFreeAnswer(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(old)
	a := testApp(t, nil)
	a.answered["u:1"] = true
	for id, level := range map[string]string{"u:1": "level=ERROR", "u:2": "level=WARN"} {
		logs.Reset()
		if err := a.settled(t.Context(), usage.Charge{ID: id, State: usage.Unmetered}); err != nil || !strings.Contains(logs.String(), level) {
			t.Errorf("%s: %v, %s", id, err, &logs)
		}
	}
	if len(a.answered) != 0 {
		t.Error("the app remembers what is over")
	}
}

func TestLogins(t *testing.T) {
	a := testApp(t, nil)
	w := httptest.NewRecorder()
	a.login(w, httptest.NewRequest("GET", "/auth/login", nil))
	if c := w.Result().Cookies(); w.Code != 302 || len(c) != 1 || !c[0].Secure || !c[0].HttpOnly {
		t.Fatalf("%d, cookies %v", w.Code, c)
	}
	to, _ := url.Parse(w.Result().Header.Get("Location"))
	state := to.Query().Get("state")
	if _, ok := a.recall(state); !ok {
		t.Error("the sign-in is not remembered")
	}
	if _, ok := a.recall(state); ok {
		t.Error("a sign-in ended twice")
	}

	for i := range maxLogins {
		a.logins[fmt.Sprint(i)] = login{until: time.Now().Add(time.Minute)}
	}
	w = httptest.NewRecorder()
	if a.login(w, httptest.NewRequest("GET", "/auth/login", nil)); w.Code != 503 || len(a.logins) != maxLogins {
		t.Errorf("one too many: %d, %d kept", w.Code, len(a.logins))
	}
	a.logins["0"] = login{until: time.Now().Add(-time.Second)}
	if _, ok := a.recall("0"); ok {
		t.Error("a sign-in outlived its time")
	}
	a.logins["1"] = login{until: time.Now().Add(-time.Second)}
	if !a.remember("new", login{until: time.Now().Add(time.Minute)}) {
		t.Error("what ran out leaves no room")
	}
}

// While weir takes its time with one user's key, others go on.
func TestModelKey(t *testing.T) {
	release, made := make(chan struct{}), 0
	var mu sync.Mutex
	a := testApp(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/weir/v1/me" {
			reply(w, 200, map[string]any{"member": map[string]string{"id": strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")}})
			return
		}
		var in struct{ Member string }
		json.NewDecoder(r.Body).Decode(&in)
		if in.Member == "slow" {
			<-release
		}
		mu.Lock()
		made++
		mu.Unlock()
		reply(w, 200, map[string]string{"key": "key-" + in.Member})
	})
	ask := func(user string) string {
		k, err := a.modelKey(t.Context(), ward.Identity{UserID: user}, "Bearer "+user)
		if err != nil {
			t.Error(err)
		}
		return k
	}
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() { ask("slow") })
	}
	if k := ask("ada"); k != "key-ada" {
		t.Errorf("ada's key is %q", k)
	}
	close(release)
	wg.Wait()
	if made != 2 {
		t.Errorf("%d keys made for 2 users", made)
	}
	b := &app{dir: a.dir, keys: map[string]string{}}
	if err := b.loadKeys(); err != nil || len(b.keys) != 2 {
		t.Errorf("kept %v, %v", b.keys, err)
	}
}
