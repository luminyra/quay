package gateway_test

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/luminyra/quay/internal/gateway"
	"github.com/luminyra/seal"
)

// An api_key provider with a store asks it for each record, and only a
// usable record admits the key.
func TestAPIKeyStore(t *testing.T) {
	keys := map[string]string{} // behavior by key
	records := map[string]func(w http.ResponseWriter, id, hash string){}
	behave := func(name string, f func(w http.ResponseWriter, id, hash string)) {
		key, record, err := seal.GenerateAPIKey("k")
		if err != nil {
			t.Fatal(err)
		}
		keys[name] = key
		hash := hex.EncodeToString(record.Hash[:])
		records[record.ID] = func(w http.ResponseWriter, id, _ string) { f(w, id, hash) }
	}
	record := func(w http.ResponseWriter, fields map[string]any) { _ = json.NewEncoder(w).Encode(fields) }
	behave("good", func(w http.ResponseWriter, id, hash string) {
		record(w, map[string]any{"id": id, "sha256": hash, "subject": "agent", "scopes": []string{"a"},
			"expires_at": time.Now().Add(time.Hour), "extra": "ignored"})
	})
	behave("expired", func(w http.ResponseWriter, id, hash string) {
		record(w, map[string]any{"id": id, "sha256": hash, "subject": "agent", "expires_at": time.Now().Add(-time.Hour)})
	})
	behave("gone", func(w http.ResponseWriter, _, _ string) { w.WriteHeader(http.StatusGone) })
	behave("missing", func(w http.ResponseWriter, _, _ string) { w.WriteHeader(http.StatusNotFound) })
	behave("broken", func(w http.ResponseWriter, _, _ string) { w.WriteHeader(http.StatusBadGateway) })
	behave("garbage", func(w http.ResponseWriter, _, _ string) { fmt.Fprint(w, "{") })
	behave("null", func(w http.ResponseWriter, _, _ string) { fmt.Fprint(w, "null") })
	for _, name := range []string{"at limit", "over limit", "second value", "short read"} {
		behave(name, func(w http.ResponseWriter, id, hash string) {
			body := fmt.Sprintf(`{"id":%q,"sha256":%q,"subject":"agent"}`, id, hash)
			switch name {
			case "at limit":
				body += strings.Repeat(" ", (64<<10)-len(body))
			case "over limit":
				body += strings.Repeat(" ", (64<<10)+1-len(body))
			case "second value":
				body += "{}"
			case "short read":
				w.Header().Set("Content-Length", "65536")
			}
			fmt.Fprint(w, body)
		})
	}
	behave("short hash", func(w http.ResponseWriter, id, _ string) {
		record(w, map[string]any{"id": id, "sha256": "abcd", "subject": "agent"})
	})
	behave("bad hash", func(w http.ResponseWriter, id, _ string) {
		record(w, map[string]any{"id": id, "sha256": strings.Repeat("z", 64), "subject": "agent"})
	})
	behave("other id", func(w http.ResponseWriter, _, hash string) {
		record(w, map[string]any{"id": "AAAAAAAAAAAA", "sha256": hash, "subject": "agent"})
	})
	behave("no subject", func(w http.ResponseWriter, id, hash string) { record(w, map[string]any{"id": id, "sha256": hash}) })
	behave("wrong secret", func(w http.ResponseWriter, id, _ string) {
		record(w, map[string]any{"id": id, "sha256": strings.Repeat("0", 64), "subject": "agent"})
	})

	var lookups atomic.Int32
	var token atomic.Value
	store := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lookups.Add(1)
		token.Store(r.Header.Get("Authorization"))
		id := strings.TrimPrefix(r.URL.Path, "/keys/")
		if f := records[id]; f != nil {
			f(w, id, "")
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(store.Close)
	tokenFile := filepath.Join(t.TempDir(), "token")
	writeFile(t, tokenFile, "secret-token\n")
	provider := func(store string) string {
		return `
clusters: [{name: web, endpoints: [{address: "` + upstream(t) + `"}]}]
auth: {providers: [{name: agents, api_key: {prefix: k, cache_ttl: -1s, store: ` + store + `}}]}
routes: [{name: web, cluster: web, plugins: {auth: {providers: [agents]}}}]
`
	}
	g := apply(t, gateway.Options{}, provider(`{url: "`+store.URL+`/keys/{id}", token_file: `+tokenFile+`}`))

	for name, want := range map[string]int{
		"good": 200, "expired": 401, "gone": 401, "missing": 401, "broken": 503, "garbage": 503,
		"at limit": 200, "over limit": 503, "second value": 503, "short read": 503, "null": 503,
		"short hash": 503, "bad hash": 503, "other id": 503, "no subject": 503, "wrong secret": 401,
	} {
		if w := serve(g, "GET", "/", "X-API-Key", keys[name]); w.Code != want {
			t.Errorf("%s = %d %s, want %d", name, w.Code, w.Body, want)
		} else if want == 200 && !strings.Contains(w.Body.String(), "Identity-Auth-Method: api_key") {
			t.Errorf("%s: %s", name, w.Body)
		}
	}
	if got := token.Load(); got != "Bearer secret-token" {
		t.Errorf("token = %v", got)
	}
	before := lookups.Load()
	if w := serve(g, "GET", "/", "X-API-Key", "k_nonsense"); w.Code != 401 || lookups.Load() != before {
		t.Errorf("malformed = %d after %d lookups", w.Code, lookups.Load()-before)
	}

	// A store that cannot be reached, or does not answer in time.
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	t.Cleanup(slow.Close)
	for _, s := range []string{`{url: "http://127.0.0.1:1/keys/{id}"}`, `{url: "` + slow.URL + `/{id}", timeout: 50ms}`} {
		g := gateway.New(gateway.Options{Logger: quiet()})
		t.Cleanup(func() { _ = g.Close() })
		if err := g.Apply(decode(t, provider(s))); err != nil {
			t.Fatal(err)
		}
		if w := serve(g, "GET", "/", "X-API-Key", keys["good"]); w.Code != 503 {
			t.Errorf("%s = %d", s, w.Code)
		}
	}

	// An unreadable or empty token file rejects the configuration.
	empty := filepath.Join(t.TempDir(), "empty")
	writeFile(t, empty, "\n")
	for _, file := range []string{filepath.Join(t.TempDir(), "missing"), empty} {
		g := gateway.New(gateway.Options{Logger: quiet()})
		t.Cleanup(func() { _ = g.Close() })
		if err := g.Apply(decode(t, provider(`{url: "`+store.URL+`/{id}", token_file: `+file+`}`))); err == nil {
			t.Errorf("token file %s accepted", file)
		}
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
