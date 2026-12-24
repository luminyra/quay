package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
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
)

// testApp is an app whose weir answers with h.
func testApp(t *testing.T, h http.HandlerFunc) *app {
	t.Helper()
	weir := httptest.NewServer(h)
	t.Cleanup(weir.Close)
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
	return &app{ward: "http://ward.test", self: "https://scribe.test", models: weir.URL, dir: t.TempDir(), http: weir.Client(), billing: m, provisioner: m,
		logins: map[string]login{}, keys: map[string]string{}, making: map[string]*sync.Mutex{}, answered: map[string]bool{}}
}

func TestCost(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(old)
	one := func(status string, settled bool, kind, cost string) string {
		return fmt.Sprintf(`{"status":%q,"settled":%t,"cost":%q,"requests":[{"error_kind":%q,"cost":%q}]}`, status, settled, cost, kind, cost)
	}
	for name, test := range map[string]struct {
		code int
		body string
		want usage.Reading
	}{
		"whole":     {200, one("exact", true, "", "0.0081"), usage.Reading{Status: usage.Final, Cost: 8100}},
		"fraction":  {200, one("exact", true, "", "0.000018301"), usage.Reading{Status: usage.Final, Cost: 19}},
		"nothing":   {200, one("exact", true, "", "0"), usage.Reading{Status: usage.Final}},
		"cut off":   {200, one("estimated", true, "canceled", "0.0001"), usage.Reading{Status: usage.Final, Cost: 100}},
		"withheld":  {200, one("exact", true, "usage_unavailable", "0.0081"), usage.Reading{Status: usage.Final}},
		"under way": {200, one("pending", false, "", "0"), usage.Reading{Status: usage.Pending}},
		"unknown":   {200, one("unknown", false, "interrupted", "0"), usage.Reading{Status: usage.Unknown}},
		"none":      {404, `{}`, usage.Reading{Status: usage.Absent}},
	} {
		a := testApp(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/weir/v1/app/costs/trace" || r.Header.Get("Authorization") != "Bearer a.b.c" {
				t.Errorf("%s: asked %s", name, r.URL)
			}
			w.WriteHeader(test.code)
			io.WriteString(w, test.body)
		})
		logs.Reset()
		if got, err := a.cost(t.Context(), usage.Charge{ID: "u:1", Ref: "trace"}); err != nil || got != test.want {
			t.Errorf("%s: %+v, %v; want %+v", name, got, err, test.want)
		}
		// What was given away is logged, with what it cost, and nothing else.
		var want string
		if name == "withheld" {
			want = "charge=u:1 trace=trace cost=0.0081\n"
		}
		if got := logs.String(); !strings.HasSuffix(got, want) || strings.Count(got, "\n") != strings.Count(want, "\n") {
			t.Errorf("%s: logged %q, want %q", name, got, want)
		}
	}
	a := testApp(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) })
	if _, err := a.cost(t.Context(), usage.Charge{Ref: "trace"}); err == nil {
		t.Error("weir is away, and the cost is known")
	}
}

// weir's word on the trace counts.
func TestAnsweredBy(t *testing.T) {
	for got, want := range map[string]string{"": "sent", "sent": "sent", "other": "other"} {
		if trace := answeredBy("sent", http.Header{"X-Weir-Trace-Id": {got}}); trace != want {
			t.Errorf("answered with %q: %q", got, trace)
		}
	}
}

// An app must not start on a weir that knows of no costs, but may on one
// that is away.
func TestCheckCosts(t *testing.T) {
	for code, ok := range map[int]bool{200: true, 503: true, 403: false, 404: false} {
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
