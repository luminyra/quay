package app_test

import (
	"bufio"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/luminyra/seal"
	"github.com/luminyra/seal/pass"
)

// platform stands in for a service behind quay that issues API keys to agents:
// it serves their records to quay at /internal/api-keys/{id}, and an MCP
// endpoint, a REST API and an executor protocol that read the signed
// identity.
type platform struct {
	url     string
	lookups atomic.Int32
	mu      sync.Mutex
	records map[string]map[string]any // by key ID
	revoked map[string]bool
	fail    bool
	release chan struct{} // ends the streams
}

const platformStoreToken = "store-token-0123456789"

func newPlatform(t *testing.T, secret []byte) *platform {
	t.Helper()
	a := &platform{records: map[string]map[string]any{}, revoked: map[string]bool{}, release: make(chan struct{})}
	v, err := pass.NewVerifier(pass.VerifierConfig{Secrets: [][]byte{secret}})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /internal/api-keys/{id}", func(w http.ResponseWriter, r *http.Request) {
		a.lookups.Add(1)
		a.mu.Lock()
		record, revoked, fail := a.records[r.PathValue("id")], a.revoked[r.PathValue("id")], a.fail
		a.mu.Unlock()
		switch {
		case r.Header.Get("Authorization") != "Bearer "+platformStoreToken || fail:
			http.Error(w, "no", http.StatusInternalServerError)
		case revoked:
			http.Error(w, "revoked", http.StatusGone)
		case record == nil:
			http.NotFound(w, r)
		default:
			_ = json.NewEncoder(w).Encode(record)
		}
	})
	who := func(r *http.Request) string {
		id, err := v.Read(pass.HeaderCarrier(r.Header))
		if err != nil {
			return "unverified: " + err.Error()
		}
		return fmt.Sprintf("%s %s %s %s", id.AuthMethod, id.Subject, id.Org, strings.Join(id.Scopes, ","))
	}
	// MCP Streamable HTTP: POST answers JSON or an event stream, GET opens a
	// stream, DELETE ends the session.
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Mcp-Session-Id", "s-1")
		switch r.Method {
		case http.MethodPost, http.MethodGet:
			if r.Method == http.MethodPost && !strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"jsonrpc":"2.0","id":1,"result":%q}`, who(r))
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: %s\n\n", who(r))
			w.(http.Flusher).Flush()
			select {
			case <-a.release:
			case <-r.Context().Done():
				return
			}
			fmt.Fprint(w, "data: done\n\n")
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		}
	})
	mux.HandleFunc("/v1/", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%s %s|%s", r.Method, r.URL.Path, who(r))
	})
	// Long poll: the answer comes when there is work, as a chunked body
	// whose first part is flushed at once.
	mux.HandleFunc("GET /executor/poll", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%s\n", who(r))
		w.(http.Flusher).Flush()
		select {
		case <-a.release:
		case <-r.Context().Done():
			return
		}
		fmt.Fprint(w, "task\n")
	})
	mux.HandleFunc("GET /executor/ws", func(w http.ResponseWriter, r *http.Request) {
		identity := who(r)
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		fmt.Fprintf(buf, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nX-Identity: %s\r\n\r\n", identity)
		_ = buf.Flush()
		if line, err := buf.ReadString('\n'); err == nil {
			_, _ = conn.Write([]byte("echo " + line))
		}
	})
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	a.url = s.URL
	return a
}

// issue makes a key with prefix agt and stores its record.
func (a *platform) issue(t *testing.T, subject string, scopes ...string) (key, id string) {
	t.Helper()
	key, record, err := seal.GenerateAPIKey("agt")
	if err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.records[record.ID] = map[string]any{
		"id": record.ID, "sha256": hex.EncodeToString(record.Hash[:]), "subject": subject, "tenant": "ws-1", "scopes": scopes,
	}
	return key, record.ID
}

func (a *platform) set(f func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	f()
}

// platformConfig puts quay in front of the platform: ward users and the platform's agents on /mcp
// and /v1/, agents alone on the executor routes.
func platformConfig(t *testing.T, w *wardIssuer, a *platform, secret []byte) string {
	t.Helper()
	tokenFile := filepath.Join(t.TempDir(), "token")
	write(t, tokenFile, platformStoreToken+"\n")
	return base + fmt.Sprintf(`
auth:
  identity: {secret: %q}
  providers:
    - name: users
      ward: {issuer: %q, apps: [chat]}
    - name: agents
      api_key:
        prefix: agt
        bearer: true
        cache_ttl: -1s
        store: {url: "%s/internal/api-keys/{id}", token_file: %q, timeout: 1s}
clusters:
  - name: agents
    endpoints: [{address: %q}]
routes:
  - name: agents-mcp
    match: {path: /mcp}
    cluster: agents
    timeout: 300ms
    stream_timeout: 1h
    plugins: {auth: {providers: [users, agents]}}
  - name: agents-api
    match: {prefix: /v1/}
    cluster: agents
    timeout: 30s
    plugins: {auth: {providers: [users, agents]}}
  - name: agents-executor
    match: {prefix: /executor/}
    cluster: agents
    timeout: 90s
    stream_timeout: 24h
    plugins: {auth: {providers: [agents], scopes: [executor]}}
`, base64.StdEncoding.EncodeToString(secret), w.url, a.url, tokenFile, strings.TrimPrefix(a.url, "http://"))
}

func TestAgentAPIKeys(t *testing.T) {
	secret := []byte(strings.Repeat("s", 32))
	w := newWardIssuer(t)
	a := newPlatform(t, secret)
	q := start(t, platformConfig(t, w, a, secret))
	key, id := a.issue(t, "agent-7", "mcp", "executor")

	// A valid key, in X-API-Key or as a bearer token, reaches the platform as a
	// signed api_key identity, and the key itself does not.
	for _, header := range [][]string{{"X-API-Key", key}, {"Authorization", "Bearer " + key}} {
		res := q.get("/v1/tasks", header...)
		if res.status != 200 || res.body != "GET /v1/tasks|api_key agent-7 ws-1 mcp,executor" {
			t.Errorf("%s = %d %q", header[0], res.status, res.body)
		}
	}
	// A ward user on the same route is told apart by the method.
	user := w.token(t, w.access, "alice", "chat", nil)
	if res := q.get("/v1/tasks", "Authorization", "Bearer "+user); res.status != 200 || !strings.HasSuffix(res.body, "|jwt alice  ") {
		t.Errorf("user = %d %q", res.status, res.body)
	}

	expect := func(status int, path string, header ...string) {
		t.Helper()
		if res := q.get(path, header...); res.status != status {
			t.Errorf("%s %v = %d %s, want %d", path, header, res.status, res.body, status)
		}
	}
	// Missing, malformed and unknown keys are rejected; a malformed one
	// without asking the platform.
	before := a.lookups.Load()
	expect(http.StatusUnauthorized, "/v1/tasks")
	last := "x"
	if strings.HasSuffix(key, last) { // as one key in 62 does
		last = "y"
	}
	expect(http.StatusUnauthorized, "/v1/tasks", "X-API-Key", key[:len(key)-1]+last)
	expect(http.StatusUnauthorized, "/v1/tasks", "X-API-Key", "agt_nonsense")
	if got := a.lookups.Load(); got != before {
		t.Errorf("malformed keys caused %d lookups", got-before)
	}
	other, _, err := seal.GenerateAPIKey("agt")
	if err != nil {
		t.Fatal(err)
	}
	expect(http.StatusUnauthorized, "/v1/tasks", "X-API-Key", other)
	// The executor needs its scope, which a ward user lacks.
	limited, _ := a.issue(t, "agent-8", "mcp")
	expect(http.StatusForbidden, "/executor/poll", "X-API-Key", limited)
	expect(http.StatusUnauthorized, "/executor/poll", "Authorization", "Bearer "+user)

	// A revoked key stops working; with cache_ttl it would after that long.
	a.set(func() { a.revoked[id] = true })
	expect(http.StatusUnauthorized, "/v1/tasks", "X-API-Key", key)
	a.set(func() { a.revoked[id] = false })
	expect(http.StatusOK, "/v1/tasks", "X-API-Key", key)

	// A store that fails means the key cannot be checked.
	a.set(func() { a.fail = true })
	expect(http.StatusServiceUnavailable, "/v1/tasks", "X-API-Key", key)
	a.set(func() { a.fail = false })
	if !strings.Contains(q.log.String(), "API key store") {
		t.Error("the store failure was not logged")
	}

	// The configuration shows no store token.
	if res := q.admin("GET", "/config"); strings.Contains(res.body, platformStoreToken) {
		t.Errorf("config shows the store token: %s", res.body)
	}
}

func TestAgentStreams(t *testing.T) {
	secret := []byte(strings.Repeat("s", 32))
	w := newWardIssuer(t)
	a := newPlatform(t, secret)
	q := start(t, platformConfig(t, w, a, secret))
	key, _ := a.issue(t, "agent-7", "mcp", "executor")
	const agent = "api_key agent-7 ws-1 mcp,executor"

	send := func(method, path string, header ...string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(method, q.url(path), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-API-Key", key)
		for i := 0; i+1 < len(header); i += 2 {
			req.Header.Set(header[i], header[i+1])
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { res.Body.Close() })
		return res
	}
	// readLine reads one line within a second, which an unflushed body
	// would not give.
	readLine := func(r *bufio.Reader) string {
		t.Helper()
		got := make(chan string, 1)
		go func() { line, _ := r.ReadString('\n'); got <- line }()
		select {
		case line := <-got:
			return line
		case <-time.After(time.Second):
			t.Fatal("the stream was held back")
			return ""
		}
	}

	// MCP: a POST answered with JSON, then with an event stream that
	// outlives the route's timeout under stream_timeout, a GET stream and a
	// DELETE.
	res := send("POST", "/mcp", "Accept", "application/json")
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != 200 || !strings.Contains(string(body), agent) || res.Header.Get("Mcp-Session-Id") != "s-1" {
		t.Fatalf("json = %d %s", res.StatusCode, body)
	}
	post := send("POST", "/mcp", "Accept", "application/json, text/event-stream")
	stream := send("GET", "/mcp", "Accept", "text/event-stream")
	postBody, streamBody := bufio.NewReader(post.Body), bufio.NewReader(stream.Body)
	for _, r := range []*bufio.Reader{postBody, streamBody} {
		if line := readLine(r); line != "data: "+agent+"\n" {
			t.Fatalf("first event = %q", line)
		}
	}
	// The executor long-polls: the first part is flushed, the rest waits.
	poll := send("GET", "/executor/poll")
	pollBody := bufio.NewReader(poll.Body)
	if line := readLine(pollBody); line != agent+"\n" {
		t.Fatalf("poll = %q", line)
	}
	time.Sleep(500 * time.Millisecond) // past the /mcp timeout of 300ms
	close(a.release)
	for _, r := range []*bufio.Reader{postBody, streamBody} {
		_ = readLine(r) // the blank line after the first event
		if line := readLine(r); line != "data: done\n" {
			t.Errorf("last event = %q", line)
		}
	}
	if line := readLine(pollBody); line != "task\n" {
		t.Errorf("task = %q", line)
	}
	if res := send("DELETE", "/mcp"); res.StatusCode != http.StatusNoContent {
		t.Errorf("delete = %d", res.StatusCode)
	}

	// The executor's WebSocket is upgraded after the key is checked.
	upgrade := func(key string) (*http.Response, net.Conn, *bufio.Reader) {
		t.Helper()
		conn, err := net.Dial("tcp", q.addrs["public"].String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		fmt.Fprintf(conn, "GET /executor/ws HTTP/1.1\r\nHost: x\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nAuthorization: Bearer %s\r\n\r\n", key)
		br := bufio.NewReader(conn)
		up, err := http.ReadResponse(br, nil)
		if err != nil {
			t.Fatal(err)
		}
		return up, conn, br
	}
	up, conn, br := upgrade(key)
	if up.StatusCode != http.StatusSwitchingProtocols || up.Header.Get("X-Identity") != agent {
		t.Fatalf("upgrade = %d %v", up.StatusCode, up.Header)
	}
	fmt.Fprint(conn, "ping\n")
	if line, err := br.ReadString('\n'); err != nil || line != "echo ping\n" {
		t.Errorf("echo = %q %v", line, err)
	}
	if up, _, _ := upgrade("agt_nonsense"); up.StatusCode != http.StatusUnauthorized {
		t.Errorf("upgrade without a valid key = %d", up.StatusCode)
	}
}
