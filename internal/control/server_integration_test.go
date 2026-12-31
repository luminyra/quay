//go:build integration

package control

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/luminyra/cask"
	"github.com/luminyra/cask/casktest"
	adapterconsul "github.com/luminyra/quay/internal/adapter/consul"
	"github.com/luminyra/quay/internal/adapter/persistence"
	"github.com/luminyra/quay/internal/control/migrations"
	portcontrol "github.com/luminyra/quay/internal/port/control"
	"github.com/luminyra/quay/internal/problem"
	"github.com/luminyra/seal"
)

// databaseURL returns the URL of an empty schema that is dropped when the
// test ends. It skips the test when the environment names no database.
func databaseURL(t testing.TB) string {
	t.Helper()
	const env = "QUAY_TEST_DATABASE_URL"
	if os.Getenv(env) == "" {
		t.Skip("set " + env + " or run make integration")
	}
	return casktest.URL(t, env)
}

func newStore(t testing.TB) *Store {
	t.Helper()
	db, err := cask.Open("pgx", cask.PoolConfig{URL: databaseURL(t)}, cask.Config{Dialect: cask.Postgres})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	s := NewStore(db)
	if err := db.Migrate(t.Context(), migrations.FS); err != nil {
		t.Fatal(err)
	}
	return s
}

type harness struct {
	t      *testing.T
	store  *Store
	server *Server
	http   *httptest.Server
	keys   map[Role]string
}

func newHarness(t *testing.T, edit func(*Config)) *harness {
	h := &harness{t: t, store: newStore(t), keys: map[Role]string{}}
	cfg := Config{HTTP: HTTP{CORSOrigins: []string{"https://console.example"}, LongPoll: 2 * time.Second}}
	cfg.Database.URL = "postgres://the-store"
	for _, r := range []Role{RoleViewer, RoleEditor, RolePublisher, RoleNode} {
		secret, k := key(t, string(r), r)
		h.keys[r] = secret
		cfg.Keys = append(cfg.Keys, k)
	}
	if edit != nil {
		edit(&cfg)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.DiscardHandler)
	s, err := NewServer(cfg, h.store, logger, nil)
	if err != nil {
		t.Fatal(err)
	}
	s.hub.SetInterval(50 * time.Millisecond)
	h.server = s
	h.http = httptest.NewServer(s.Handler())
	t.Cleanup(h.http.Close)
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	for _, w := range s.Workers() {
		wg.Go(func() { _ = w(ctx) })
	}
	t.Cleanup(func() { cancel(); wg.Wait() })
	return h
}

type result struct {
	status int
	header http.Header
	body   []byte
}

func (r result) json(t *testing.T, v any) {
	t.Helper()
	if err := json.Unmarshal(r.body, v); err != nil {
		t.Fatalf("%s: %v", r.body, err)
	}
}

func (h *harness) call(role Role, method, path string, body any) result {
	h.t.Helper()
	var r io.Reader
	contentType := "application/json"
	switch b := body.(type) {
	case nil:
	case string:
		r, contentType = strings.NewReader(b), "application/toml"
	default:
		data, err := json.Marshal(b)
		if err != nil {
			h.t.Fatal(err)
		}
		r = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, h.http.URL+path, r)
	if err != nil {
		h.t.Fatal(err)
	}
	if role != "" {
		req.Header.Set("Authorization", "Bearer "+h.keys[role])
	}
	req.Header.Set("Content-Type", contentType)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return result{resp.StatusCode, resp.Header, data}
}

func (h *harness) want(r result, status int) result {
	h.t.Helper()
	if r.status != status {
		h.t.Fatalf("status %d, want %d: %s", r.status, status, r.body)
	}
	return r
}

const imported = `[[auth.providers]]
name = "keys"
api_key.prefix = "demo"
api_key.keys = [{ id = "tZ6Du78cemnD", sha256 = "14dce2c37cfecbc5200357c373acef5ad02df05d431f40f3f7f935f46be7fd8a", subject = "demo-client" }]

[[clusters]]
name = "echo"
protocol = "h2c"
endpoints = [{ address = "127.0.0.1:50051" }]

[[routes]]
name = "echo"
match.prefix = "/v1"
cluster = "echo"
timeout = "5s"
plugins.auth.providers = ["keys"]
plugins.max_concurrency = 100
`

func TestAPI(t *testing.T) {
	h := newHarness(t, nil)

	// Who may do what.
	h.want(h.call("", http.MethodGet, "/v1/overview", nil), http.StatusUnauthorized)
	h.want(h.call(RoleNode, http.MethodGet, "/v1/overview", nil), http.StatusForbidden)
	h.want(h.call(RoleViewer, http.MethodPost, "/v1/draft/import", imported), http.StatusForbidden)
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/node/config?node=x", nil), http.StatusForbidden)
	var me Caller
	h.want(h.call(RoleEditor, http.MethodGet, "/v1/me", nil), http.StatusOK).json(t, &me)
	if me.Role != RoleEditor || me.Name != "key:editor" || me.Via != "key" {
		t.Errorf("me = %+v", me)
	}
	var login map[string]any
	h.want(h.call("", http.MethodGet, "/v1/login", nil), http.StatusOK).json(t, &login)
	if login["ward"] != nil {
		t.Errorf("login = %v", login)
	}

	// Nothing is published yet.
	var overview map[string]any
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/overview", nil), http.StatusOK).json(t, &overview)
	if overview["active"] != nil {
		t.Errorf("overview = %v", overview)
	}
	h.want(h.call(RoleNode, http.MethodGet, "/v1/node/config?node=gw-1&wait=0s", nil), http.StatusNotFound)

	// Import and review.
	var draft DraftView
	h.want(h.call(RoleEditor, http.MethodPost, "/v1/draft/import", imported), http.StatusOK).json(t, &draft)
	if len(draft.Changes) != 3 || len(draft.Problems) != 0 || !strings.Contains(draft.Diff, "+[[routes]]") {
		t.Fatalf("draft = %+v", draft)
	}
	h.want(h.call(RoleEditor, http.MethodPost, "/v1/draft/import", "[[routes]]\nname = 1\n"), http.StatusUnprocessableEntity)
	h.want(h.call(RoleEditor, http.MethodPost, "/v1/draft/import",
		"[[auth.providers]]\nname = \"h\"\nhmac.keys = [{id = \"k\", secret = \"plain\", subject = \"s\"}]\n"), http.StatusUnprocessableEntity)

	// Publishing needs a message and the reviewed draft.
	h.want(h.call(RoleEditor, http.MethodPost, "/v1/revisions", map[string]string{"message": "x"}), http.StatusForbidden)
	h.want(h.call(RolePublisher, http.MethodPost, "/v1/revisions", map[string]string{"message": " "}), http.StatusBadRequest)
	h.want(h.call(RolePublisher, http.MethodPost, "/v1/revisions", map[string]string{"message": "x", "draft_sha256": "nope"}), http.StatusConflict)
	h.want(h.call(RolePublisher, http.MethodPost, "/v1/revisions", map[string]any{"message": "x", "unknown": 1}), http.StatusBadRequest)
	var rev Revision
	h.want(h.call(RolePublisher, http.MethodPost, "/v1/revisions", map[string]string{"message": "First", "draft_sha256": draft.SHA256}), http.StatusCreated).json(t, &rev)
	if rev.Number != 1 || rev.Author != "key:publisher" || rev.Document != "" {
		t.Fatalf("revision = %+v", rev)
	}
	h.want(h.call(RolePublisher, http.MethodPost, "/v1/revisions", map[string]string{"message": "again"}), http.StatusConflict)

	// A gateway gets it, and 304 while nothing changes.
	r := h.want(h.call(RoleNode, http.MethodGet, "/v1/node/config?node=gw-1&revision=0", nil), http.StatusOK)
	if r.header.Get("Quay-Revision") != "1" || !strings.Contains(string(r.body), "[[routes]]") {
		t.Fatalf("node config = %v %s", r.header, r.body)
	}
	h.want(h.call(RoleNode, http.MethodGet, "/v1/node/config?node=gw-1&revision=1&wait=50ms", nil), http.StatusNotModified)
	h.want(h.call(RoleNode, http.MethodGet, "/v1/node/config?node=bad%20name", nil), http.StatusBadRequest)
	h.want(h.call(RoleNode, http.MethodGet, "/v1/node/config?node=gw-1&wait=soon", nil), http.StatusBadRequest)
	h.want(h.call(RoleNode, http.MethodPost, "/v1/node/report", map[string]any{"node": "gw-1", "revision": 1, "quay_version": "v1"}), http.StatusNoContent)
	h.want(h.call(RoleNode, http.MethodPost, "/v1/node/report", map[string]any{"node": ""}), http.StatusBadRequest)

	// Edit a resource with its version.
	var item Item
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/resources/route/echo", nil), http.StatusOK).json(t, &item)
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/resources/route/none", nil), http.StatusNotFound)
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/resources/listener/x", nil), http.StatusNotFound)
	spec := item.Spec
	spec["timeout"] = "7s"
	h.want(h.call(RoleEditor, http.MethodPut, "/v1/resources/route/echo", map[string]any{"spec": spec, "version": item.Version + 5}), http.StatusConflict)
	h.want(h.call(RoleEditor, http.MethodPut, "/v1/resources/route/echo", map[string]any{"spec": spec}), http.StatusConflict)
	h.want(h.call(RoleEditor, http.MethodPut, "/v1/resources/route/echo", map[string]any{"version": 1}), http.StatusBadRequest)
	h.want(h.call(RoleEditor, http.MethodPut, "/v1/resources/route/echo", map[string]any{"spec": map[string]any{"name": "echo", "timeout": "x"}, "version": item.Version}), http.StatusUnprocessableEntity)
	h.want(h.call(RoleEditor, http.MethodPut, "/v1/resources/route/echo", map[string]any{"spec": map[string]any{"name": "echo", "x": nil}, "version": item.Version}), http.StatusUnprocessableEntity)
	h.want(h.call(RoleEditor, http.MethodPut, "/v1/resources/provider/p", map[string]any{"spec": map[string]any{"name": "p", "hmac": map[string]any{"keys": []any{map[string]any{"id": "k", "secret": "x", "subject": "s"}}}}}), http.StatusUnprocessableEntity)
	h.want(h.call(RoleEditor, http.MethodPut, "/v1/resources/route/echo", map[string]any{"spec": spec, "version": item.Version}), http.StatusOK).json(t, &item)
	if item.Version != 2 || item.UpdatedBy != "key:editor" {
		t.Errorf("item = %+v", item)
	}
	// A new route that names a missing cluster is a problem of the draft.
	h.want(h.call(RoleEditor, http.MethodPut, "/v1/resources/route/orphan", map[string]any{"spec": map[string]any{
		"name": "orphan", "cluster": "missing", "plugins": map[string]any{"auth": map[string]any{"public": true}},
	}}), http.StatusCreated)
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/draft", nil), http.StatusOK).json(t, &draft)
	if len(draft.Problems) == 0 || draft.Problems[0].Name != "orphan" || len(draft.Changes) != 2 {
		t.Fatalf("draft = %+v", draft)
	}
	rejected, _ := problem.Read(h.want(h.call(RolePublisher, http.MethodPost, "/v1/revisions", map[string]string{"message": "broken"}), http.StatusUnprocessableEntity).body)
	var problems portcontrol.ProblemsDetail
	if !rejected.Decode(portcontrol.ProblemsType, &problems) || len(problems.Problems) == 0 || problems.Problems[0].Name != "orphan" {
		t.Errorf("rejected = %+v", rejected)
	}
	var orphan Item
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/resources/route/orphan", nil), http.StatusOK).json(t, &orphan)
	h.want(h.call(RoleEditor, http.MethodDelete, "/v1/resources/route/orphan", nil), http.StatusBadRequest)
	h.want(h.call(RoleEditor, http.MethodDelete, "/v1/resources/route/orphan?version=9", nil), http.StatusConflict)
	h.want(h.call(RoleEditor, http.MethodDelete, "/v1/resources/route/nothing?version=1", nil), http.StatusNotFound)
	h.want(h.call(RoleEditor, http.MethodDelete, fmt.Sprintf("/v1/resources/route/orphan?version=%d", orphan.Version), nil), http.StatusNoContent)
	h.want(h.call(RoleEditor, http.MethodDelete, "/v1/resources/cluster/echo?version=1", nil), http.StatusNoContent)

	// The list shows the removed cluster with its published spec.
	var list struct {
		Items []ResourceView `json:"items"`
	}
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/resources", nil), http.StatusOK).json(t, &list)
	changes := map[string]Change{}
	for _, it := range list.Items {
		changes[string(it.Kind)+"/"+it.Name] = it.Change
	}
	if changes["cluster/echo"] != Removed || changes["route/echo"] != Modified || changes["provider/keys"] != "" {
		t.Errorf("changes = %v", changes)
	}
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/resources?kind=route", nil), http.StatusOK).json(t, &list)
	if len(list.Items) != 1 {
		t.Errorf("routes = %v", list.Items)
	}
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/resources?kind=nope", nil), http.StatusBadRequest)

	// Discarding returns to the published revision.
	h.want(h.call(RoleEditor, http.MethodPost, "/v1/draft/discard", nil), http.StatusOK).json(t, &draft)
	if len(draft.Changes) != 0 || draft.Base != 1 {
		t.Fatalf("draft = %+v", draft)
	}
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/resources/route/echo", nil), http.StatusOK).json(t, &item)
	if item.Spec["timeout"] != "5s" || item.Version != 3 {
		t.Errorf("after discard: %+v", item)
	}

	// Publish a second revision while a gateway waits for it.
	got := make(chan result, 1)
	go func() { got <- h.call(RoleNode, http.MethodGet, "/v1/node/config?node=gw-1&revision=1", nil) }()
	time.Sleep(100 * time.Millisecond)
	item.Spec["timeout"] = "9s"
	h.want(h.call(RoleEditor, http.MethodPut, "/v1/resources/route/echo", map[string]any{"spec": item.Spec, "version": item.Version}), http.StatusOK)
	h.want(h.call(RolePublisher, http.MethodPost, "/v1/revisions", map[string]string{"message": "Slower"}), http.StatusCreated)
	select {
	case r := <-got:
		if r.status != http.StatusOK || r.header.Get("Quay-Revision") != "2" || !strings.Contains(string(r.body), `timeout = "9s"`) {
			t.Fatalf("long poll = %d %v %s", r.status, r.header, r.body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the waiting gateway did not get revision 2")
	}

	// Revisions, their documents and diffs, and the export.
	var revs struct {
		Items  []Revision `json:"items"`
		Active int64      `json:"active"`
		Next   *int64     `json:"next"`
	}
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/revisions?limit=1", nil), http.StatusOK).json(t, &revs)
	if len(revs.Items) != 1 || revs.Active != 2 || revs.Next == nil || *revs.Next != 2 {
		t.Fatalf("revisions = %+v", revs)
	}
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/revisions?before=2", nil), http.StatusOK).json(t, &revs)
	if len(revs.Items) != 1 || revs.Items[0].Number != 1 || revs.Next != nil {
		t.Fatalf("revisions = %+v", revs)
	}
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/revisions?limit=0", nil), http.StatusBadRequest)
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/revisions?before=x", nil), http.StatusBadRequest)
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/revisions/1", nil), http.StatusOK).json(t, &rev)
	if !strings.Contains(rev.Document, `timeout = "5s"`) || len(rev.Resources) != 3 {
		t.Errorf("revision 1 = %+v", rev)
	}
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/revisions/9", nil), http.StatusNotFound)
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/revisions/x", nil), http.StatusNotFound)
	var diff struct {
		Changes []Changed `json:"changes"`
		Diff    string    `json:"diff"`
	}
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/revisions/2/diff", nil), http.StatusOK).json(t, &diff)
	if len(diff.Changes) != 1 || !strings.Contains(diff.Diff, `+timeout = "9s"`) {
		t.Errorf("diff = %+v", diff)
	}
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/revisions/1/diff", nil), http.StatusOK).json(t, &diff)
	if len(diff.Changes) != 3 {
		t.Errorf("diff of the first = %+v", diff)
	}
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/revisions/2/diff?against=x", nil), http.StatusBadRequest)
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/revisions/2/diff?against=7", nil), http.StatusNotFound)
	r = h.want(h.call(RoleViewer, http.MethodGet, "/v1/export?revision=1", nil), http.StatusOK)
	if r.header.Get("Content-Type") != "application/toml" || !strings.Contains(string(r.body), `timeout = "5s"`) {
		t.Errorf("export = %s", r.body)
	}
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/export?revision=x", nil), http.StatusBadRequest)
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/export?revision=8", nil), http.StatusNotFound)
	r = h.want(h.call(RoleViewer, http.MethodGet, "/v1/export", nil), http.StatusOK)
	if !strings.Contains(string(r.body), `timeout = "9s"`) {
		t.Errorf("export of the draft = %s", r.body)
	}

	// Roll back, which a dirty draft blocks unless forced.
	h.want(h.call(RoleEditor, http.MethodPut, "/v1/resources/cluster/extra", map[string]any{"spec": map[string]any{"name": "extra"}}), http.StatusCreated)
	if r := h.want(h.call(RolePublisher, http.MethodPost, "/v1/revisions/1/rollback", map[string]any{}), http.StatusConflict); !strings.Contains(string(r.body), `"reason":"UNPUBLISHED_CHANGES"`) {
		t.Errorf("dirty rollback = %s", r.body)
	}
	h.want(h.call(RolePublisher, http.MethodPost, "/v1/revisions/2/rollback", map[string]any{"force": true}), http.StatusConflict)
	h.want(h.call(RolePublisher, http.MethodPost, "/v1/revisions/5/rollback", map[string]any{"force": true}), http.StatusNotFound)
	h.want(h.call(RolePublisher, http.MethodPost, "/v1/revisions/1/rollback", map[string]any{"force": true}), http.StatusCreated).json(t, &rev)
	if rev.Number != 3 || rev.RestoredFrom != 1 || rev.Message != "Roll back to revision 1" {
		t.Errorf("rollback = %+v", rev)
	}
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/draft", nil), http.StatusOK).json(t, &draft)
	if len(draft.Changes) != 0 || draft.Base != 3 {
		t.Errorf("draft after rollback = %+v", draft)
	}

	// A rollback that was reviewed against another revision than the active one,
	// and a draft that is not the one to replace, stay as they are.
	for query, status := range map[string]int{"active=2": http.StatusConflict, "active=0": http.StatusBadRequest, "active=x": http.StatusBadRequest} {
		r := h.want(h.call(RolePublisher, http.MethodPost, "/v1/revisions/2/rollback?"+query, map[string]any{}), status)
		if status == http.StatusConflict && !strings.Contains(string(r.body), `"reason":"ACTIVE_CHANGED"`) {
			t.Errorf("rollback with %s = %s", query, r.body)
		}
	}
	seen := draft.SHA256
	h.want(h.call(RoleEditor, http.MethodPut, "/v1/resources/cluster/late", map[string]any{"spec": map[string]any{"name": "late"}}), http.StatusCreated)
	for path, body := range map[string]any{"/v1/draft/discard": nil, "/v1/draft/import": imported} {
		if r := h.want(h.call(RoleEditor, http.MethodPost, path+"?draft_sha256="+seen, body), http.StatusConflict); !strings.Contains(string(r.body), `"reason":"DRAFT_CHANGED"`) {
			t.Errorf("%s of a changed draft = %s", path, r.body)
		}
	}
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/draft", nil), http.StatusOK).json(t, &draft)
	if len(draft.Changes) != 1 || draft.Changes[0].Name != "late" {
		t.Errorf("the draft after refusals = %+v", draft)
	}
	h.want(h.call(RoleEditor, http.MethodPost, "/v1/draft/import?draft_sha256="+draft.SHA256, imported), http.StatusOK).json(t, &draft)
	h.want(h.call(RoleEditor, http.MethodPost, "/v1/draft/discard?draft_sha256="+draft.SHA256, nil), http.StatusOK).json(t, &draft)
	if len(draft.Changes) != 0 || draft.SHA256 != seen {
		t.Errorf("draft after discard = %+v", draft)
	}

	// Gateways and the audit log.
	var nodes struct {
		Items []NodeView `json:"items"`
	}
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/nodes", nil), http.StatusOK).json(t, &nodes)
	if len(nodes.Items) != 1 || nodes.Items[0].State != NodeBehind || nodes.Items[0].Version != "v1" {
		t.Errorf("nodes = %+v", nodes)
	}
	h.want(h.call(RoleNode, http.MethodPost, "/v1/node/report", map[string]any{"node": "gw-1", "revision": 2, "rejected_revision": 3, "error": strings.Repeat("e", 5000)}), http.StatusNoContent)
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/nodes", nil), http.StatusOK).json(t, &nodes)
	if nodes.Items[0].State != NodeFailing || len(nodes.Items[0].Error) != 4096 {
		t.Errorf("nodes = %+v", nodes)
	}
	// A cut that would split a character, and NUL, which PostgreSQL rejects.
	h.want(h.call(RoleNode, http.MethodPost, "/v1/node/report", map[string]any{"node": "gw-1", "revision": 2, "rejected_revision": 3,
		"error": "\x00" + strings.Repeat("e", 4095) + "é", "quay_version": strings.Repeat("v", 200)}), http.StatusNoContent)
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/nodes", nil), http.StatusOK).json(t, &nodes)
	if e := nodes.Items[0].Error; e != strings.Repeat("e", 4095) || len(nodes.Items[0].Version) != 128 {
		t.Errorf("clipped report = %d bytes of error, %q", len(e), nodes.Items[0].Version)
	}
	h.want(h.call(RoleNode, http.MethodPost, "/v1/node/report", map[string]any{"node": "gw-1", "revision": 3}), http.StatusNoContent)
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/overview", nil), http.StatusOK).json(t, &overview)
	if fmt.Sprint(overview["nodes"]) != "map[states:map[behind:0 current:1 failing:0 offline:0] total:1]" {
		t.Errorf("overview = %v", overview)
	}
	h.want(h.call(RoleEditor, http.MethodDelete, "/v1/nodes/gw-1", nil), http.StatusForbidden)
	h.want(h.call(RolePublisher, http.MethodDelete, "/v1/nodes/gw-1", nil), http.StatusNoContent)
	h.want(h.call(RolePublisher, http.MethodDelete, "/v1/nodes/gw-1", nil), http.StatusNotFound)
	var audit struct {
		Items []Entry `json:"items"`
		Next  *int64  `json:"next"`
	}
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/audit?limit=3", nil), http.StatusOK).json(t, &audit)
	if len(audit.Items) != 3 || audit.Items[0].Action != "forget_node" || audit.Next == nil {
		t.Fatalf("audit = %+v", audit)
	}
	actions := map[string]int{}
	for _, e := range audit.Items {
		actions[e.Action]++
	}
	h.want(h.call(RoleViewer, http.MethodGet, fmt.Sprintf("/v1/audit?before=%d&limit=200", *audit.Next), nil), http.StatusOK).json(t, &audit)
	for _, e := range audit.Items {
		actions[e.Action]++
	}
	for _, a := range []string{"import", "publish", "update", "create", "delete", "discard_draft", "rollback", "reset_draft"} {
		if actions[a] == 0 {
			t.Errorf("no %s in the audit log: %v", a, actions)
		}
	}
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/audit?limit=x", nil), http.StatusBadRequest)
}

// The audit log is filtered by who, what, on what and when, and paged under
// the same filters.
// Several who import at once, or add a resource meanwhile, all get through,
// one after the other.
func TestImportAtOnce(t *testing.T) {
	h := newHarness(t, nil)
	h.want(h.call(RoleEditor, http.MethodPost, "/v1/draft/import", imported), http.StatusOK)
	const rounds, at = 5, 4
	for range rounds {
		var wg sync.WaitGroup
		begin := make(chan struct{})
		got := make([]result, at)
		for i := range at {
			wg.Go(func() {
				<-begin
				got[i] = h.call(RoleEditor, http.MethodPost, "/v1/draft/import", imported)
			})
		}
		close(begin)
		wg.Wait()
		for _, r := range got {
			h.want(r, http.StatusOK)
		}
	}
	items, err := h.store.Draft(t.Context())
	if err != nil || len(items) != 3 {
		t.Fatalf("%d resources, %v", len(items), err)
	}
	for _, it := range items {
		if it.Version != 1+rounds*at {
			t.Errorf("%s %s has version %d", it.Kind, it.Name, it.Version)
		}
	}
}

func TestAuditFilters(t *testing.T) {
	h := newHarness(t, nil)
	day := time.Date(2026, 3, 9, 23, 30, 0, 0, time.UTC)
	for i, e := range []Entry{
		{Actor: "ada", Action: "create", Kind: KindRoute, Name: "echo"},
		{Actor: "ada", Action: "create", Kind: KindCluster, Name: "echo"},
		{Actor: "key:ci", Action: "update", Kind: KindRoute, Name: "echo"},
		{Actor: "key:ci", Action: "publish", Revision: 1},
		{Actor: "ada", Action: "update", Kind: KindRoute, Name: "other"},
		{Actor: "ada", Action: "forget_node", Name: "gw-1"},
	} {
		h.store.SetClock(func() time.Time { return day.Add(time.Duration(i) * 20 * time.Minute) })
		if err := h.store.WriteAudit(t.Context(), e); err != nil {
			t.Fatal(err)
		}
	}
	h.store.SetClock(time.Now)
	type listed struct {
		Items []Entry `json:"items"`
		Next  *int64  `json:"next"`
	}
	list := func(query string) (out listed) {
		t.Helper()
		h.want(h.call(RoleViewer, http.MethodGet, "/v1/audit?"+query, nil), http.StatusOK).json(t, &out)
		return out
	}
	for query, want := range map[string][]int64{
		"":                                     {6, 5, 4, 3, 2, 1},
		"actor=&action=&kind=&name=&from=&to=": {6, 5, 4, 3, 2, 1},
		"actor=ada":                            {6, 5, 2, 1},
		"actor=key:ci&action=update":           {3},
		"actor=ad":                             {},
		"action=nothing":                       {},
		"kind=route":                           {5, 3, 1},
		"kind=route&name=echo":                 {3, 1},
		"name=echo":                            {3, 2, 1},
		"name=gw-1":                            {6},
		"from=2026-03-10":                      {6, 5, 4, 3},
		"to=2026-03-10":                        {2, 1},
		"from=2026-03-09T23:50:00Z&to=2026-03-10T00:30:00Z": {3, 2},
		"from=2026-03-10T08:10:00%2B08:00&actor=ada":        {6, 5},
	} {
		got := []int64{}
		for _, e := range list(query).Items {
			got = append(got, e.ID)
		}
		if !slices.Equal(got, want) {
			t.Errorf("audit?%s = %v, want %v", query, got, want)
		}
	}
	first := list("actor=ada&limit=3")
	if len(first.Items) != 3 || first.Next == nil || *first.Next != 2 {
		t.Fatalf("first page = %+v", first)
	}
	if rest := list("actor=ada&limit=3&before=2"); len(rest.Items) != 1 || rest.Items[0].ID != 1 || rest.Next != nil {
		t.Errorf("second page = %+v", rest)
	}
	for _, query := range []string{"kind=x", "from=yesterday", "to=2026-3-1", "actor=%00", "name=%FF"} {
		h.want(h.call(RoleViewer, http.MethodGet, "/v1/audit?"+query, nil), http.StatusBadRequest)
	}
}

// Each filter of the audit log has an index to read by.
func TestAuditIndexes(t *testing.T) {
	store := newStore(t)
	ctx := t.Context()
	if _, err := store.DB().Exec(ctx, `INSERT INTO quay_audit (at, actor, action, kind, name)
		SELECT TIMESTAMPTZ '2026-01-01' + n * INTERVAL '1 minute', 'a' || n % 500, 'x' || n % 500, 'k' || n % 500, 'n' || n % 500
		FROM generate_series(1, 50000) n`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().Exec(ctx, "ANALYZE quay_audit"); err != nil {
		t.Fatal(err)
	}
	from := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	for index, f := range map[string]AuditFilter{
		"quay_audit_actor":  {Actor: "a7"},
		"quay_audit_action": {Action: "x7"},
		"quay_audit_kind":   {Kind: "k7"},
		"quay_audit_name":   {Name: "n7"},
		"quay_audit_at":     {From: from, To: from.Add(time.Hour)},
		"quay_audit_pkey":   {},
	} {
		where, args := persistence.AuditWhere(f, 0)
		type row struct {
			Line string `db:"QUERY PLAN"`
		}
		plan, err := store.DB().List[row](ctx, "EXPLAIN SELECT id FROM quay_audit WHERE "+where+" ORDER BY id DESC LIMIT 50", args)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(fmt.Sprint(plan), index) {
			t.Errorf("%+v does not read by %s: %v", f, index, plan)
		}
	}
}

// Client policies are drafted, checked, published and removed like the other
// resources.
func TestClientPolicies(t *testing.T) {
	h := newHarness(t, nil)
	h.want(h.call(RoleEditor, http.MethodPost, "/v1/draft/import", imported), http.StatusOK)
	policy := func(minimum string) map[string]any {
		return map[string]any{"name": "apps", "platforms": map[string]any{"ios": map[string]any{"minimum": minimum, "upgrade_url": "https://apps.example.com/ios"}}}
	}
	const path = "/v1/resources/client_policy/apps"
	h.want(h.call(RoleEditor, http.MethodPut, path, map[string]any{"spec": map[string]any{"name": "apps", "minimum": "1"}}), http.StatusUnprocessableEntity)
	h.want(h.call(RoleEditor, http.MethodPut, path, map[string]any{"spec": policy("soon")}), http.StatusCreated)

	var route Item
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/resources/route/echo", nil), http.StatusOK).json(t, &route)
	route.Spec["plugins"].(map[string]any)["client_policy"] = "apps"
	h.want(h.call(RoleEditor, http.MethodPut, "/v1/resources/route/echo", map[string]any{"spec": route.Spec, "version": route.Version}), http.StatusOK)

	// A version that cannot be read is a problem of the policy.
	var draft DraftView
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/draft", nil), http.StatusOK).json(t, &draft)
	if len(draft.Problems) != 1 || draft.Problems[0].Kind != KindClientPolicy || draft.Problems[0].Name != "apps" || draft.Problems[0].Field != "platforms.ios.minimum" {
		t.Fatalf("problems = %v", draft.Problems)
	}
	h.want(h.call(RolePublisher, http.MethodPost, "/v1/revisions", map[string]string{"message": "Broken"}), http.StatusUnprocessableEntity)
	h.want(h.call(RoleEditor, http.MethodPut, path, map[string]any{"spec": policy("2.3"), "version": 1}), http.StatusOK)
	h.want(h.call(RolePublisher, http.MethodPost, "/v1/revisions", map[string]string{"message": "Minimum versions"}), http.StatusCreated)
	r := h.want(h.call(RoleNode, http.MethodGet, "/v1/node/config?node=gw-1&revision=0", nil), http.StatusOK)
	if !strings.Contains(string(r.body), "[[client_policies]]\nname = \"apps\"\n") || !strings.Contains(string(r.body), `client_policy = "apps"`) {
		t.Errorf("node config = %s", r.body)
	}

	var overview struct {
		Resources map[string]int `json:"resources"`
	}
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/overview", nil), http.StatusOK).json(t, &overview)
	if overview.Resources["client_policies"] != 1 || overview.Resources["routes"] != 1 {
		t.Errorf("overview = %v", overview)
	}
	var out bytes.Buffer
	cli := CLI{Stdout: &out, Stderr: io.Discard, Lookup: func(k string) (string, bool) {
		return map[string]string{"QUAY_CTL_URL": h.http.URL, "QUAY_CTL_KEY": h.keys[RoleViewer]}[k], true
	}}
	for args, want := range map[string]string{"list client_policy": "client_policy  apps", "status": "1 client policies", "export": "[[client_policies]]"} {
		out.Reset()
		if err := cli.Run(t.Context(), strings.Fields(args)); err != nil || !strings.Contains(out.String(), want) {
			t.Errorf("ctl %s = %v:\n%s", args, err, out.String())
		}
	}

	// A route that still names a removed policy blocks publishing.
	h.want(h.call(RoleEditor, http.MethodDelete, path+"?version=2", nil), http.StatusNoContent)
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/draft", nil), http.StatusOK).json(t, &draft)
	if len(draft.Problems) != 1 || draft.Problems[0].Name != "echo" || draft.Problems[0].Field != "plugins.client_policy" || len(draft.Changes) != 1 {
		t.Errorf("draft = %+v", draft)
	}
	h.want(h.call(RoleEditor, http.MethodPost, "/v1/draft/discard", nil), http.StatusOK).json(t, &draft)
	if len(draft.Changes) != 0 {
		t.Errorf("after discard: %+v", draft)
	}
}

func TestCORSAndLimits(t *testing.T) {
	h := newHarness(t, nil)
	req, _ := http.NewRequest(http.MethodOptions, h.http.URL+"/v1/overview", nil)
	req.Header.Set("Origin", "https://console.example")
	req.Header.Set("Access-Control-Request-Method", "GET")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent || resp.Header.Get("Access-Control-Allow-Origin") != "https://console.example" {
		t.Errorf("preflight = %d %v", resp.StatusCode, resp.Header)
	}
	req, _ = http.NewRequest(http.MethodGet, h.http.URL+"/v1/login", nil)
	req.Header.Set("Origin", "https://evil.example")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Error("another origin was allowed")
	}
	big := "[[routes]]\nname = \"a\"\n# " + strings.Repeat("x", portcontrol.MaxBody) + "\n"
	h.want(h.call(RoleEditor, http.MethodPost, "/v1/draft/import", big), http.StatusRequestEntityTooLarge)
	h.want(h.call(RoleEditor, http.MethodPut, "/v1/resources/route/a", map[string]any{"spec": map[string]any{"name": strings.Repeat("x", portcontrol.MaxBody)}}), http.StatusRequestEntityTooLarge)
}

// fakeConsul is a Consul KV with one entry.
type fakeConsul struct {
	mu    sync.Mutex
	value string
	puts  int
	fail  bool
}

func (f *fakeConsul) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("X-Consul-Token") != "secret" || r.URL.Path != "/v1/kv/quay/config.toml" {
		http.Error(w, "denied", http.StatusForbidden)
		return
	}
	if f.fail {
		http.Error(w, "down", http.StatusInternalServerError)
		return
	}
	switch r.Method {
	case http.MethodGet:
		if f.value == "" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, f.value)
	case http.MethodPut:
		data, _ := io.ReadAll(r.Body)
		f.value = string(data)
		f.puts++
		_, _ = io.WriteString(w, "true")
	}
}

func (f *fakeConsul) get() (string, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.value, f.puts
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("%s did not happen", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestConsulMirror(t *testing.T) {
	consul := &fakeConsul{}
	kv := httptest.NewServer(consul)
	defer kv.Close()
	h := newHarness(t, func(c *Config) {
		c.Consul = &Mirroring{Addr: kv.URL, Key: "quay/config.toml", Token: "secret", Interval: 100 * time.Millisecond}
	})
	h.want(h.call(RoleEditor, http.MethodPost, "/v1/draft/import", imported), http.StatusOK)
	h.want(h.call(RolePublisher, http.MethodPost, "/v1/revisions", map[string]string{"message": "First"}), http.StatusCreated)
	eventually(t, "the copy", func() bool { v, _ := consul.get(); return strings.Contains(v, "[[routes]]") })
	var overview struct {
		Consul Mirror `json:"consul"`
	}
	eventually(t, "the recorded copy", func() bool {
		h.want(h.call(RoleViewer, http.MethodGet, "/v1/overview", nil), http.StatusOK).json(t, &overview)
		return overview.Consul.Revision == 1
	})
	// A hand-edited entry is repaired; an equal one is left alone.
	consul.mu.Lock()
	consul.value = "edited"
	consul.mu.Unlock()
	eventually(t, "the repair", func() bool { v, _ := consul.get(); return strings.Contains(v, "[[routes]]") })
	_, puts := consul.get()
	time.Sleep(300 * time.Millisecond)
	if _, again := consul.get(); again != puts {
		t.Errorf("an equal entry was written again: %d puts, then %d", puts, again)
	}
	// Failures are recorded.
	consul.mu.Lock()
	consul.fail = true
	consul.mu.Unlock()
	eventually(t, "the recorded failure", func() bool {
		h.want(h.call(RoleViewer, http.MethodGet, "/v1/overview", nil), http.StatusOK).json(t, &overview)
		return strings.Contains(overview.Consul.Error, "500")
	})
	kvClient := adapterconsul.NewKV("http://127.0.0.1:1", "k", "")
	if err := kvClient.Put(t.Context(), "x"); err == nil {
		t.Error("put to nowhere succeeded")
	}
	if _, err := kvClient.Get(t.Context()); err == nil {
		t.Error("get from nowhere succeeded")
	}
}

// ward is a fake ward that publishes its access tokens' key.
type ward struct {
	issuer string
	signer *seal.Signer
}

func newWard(t *testing.T) *ward {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ring, err := seal.NewKeyRing(seal.SigningKey{ID: "k1", Algorithm: "EdDSA", Signer: priv})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/jwks.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(ring.JWKS())
	})
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	signer, err := seal.NewSigner(seal.SignerConfig{Issuer: s.URL, Keys: ring, Type: seal.AccessTokenType})
	if err != nil {
		t.Fatal(err)
	}
	return &ward{issuer: s.URL, signer: signer}
}

func (w *ward) token(t *testing.T, app string, extra map[string]any) string {
	tok, err := w.signer.Sign(t.Context(), seal.Token{Subject: "u1", Audience: []string{app}, Extra: extra})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func TestWardSignIn(t *testing.T) {
	w := newWard(t)
	h := newHarness(t, func(c *Config) {
		c.Ward = &Ward{Issuer: w.issuer, App: "console"}
	})
	call := func(token string) result {
		req, _ := http.NewRequest(http.MethodGet, h.http.URL+"/v1/me", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, _ := io.ReadAll(resp.Body)
		return result{resp.StatusCode, resp.Header, data}
	}
	var me Caller
	h.want(call(w.token(t, "console", map[string]any{"roles": []string{"viewer", "publisher"}, "preferred_username": "ada"})), http.StatusOK).json(t, &me)
	if me.Role != RolePublisher || me.Name != "ada" || me.Via != "ward" || me.Subject != "u1" {
		t.Errorf("me = %+v", me)
	}
	h.want(call(w.token(t, "console", map[string]any{"email": "ada@example.com", "roles": []string{"editor"}})), http.StatusOK).json(t, &me)
	if me.Role != RoleEditor || me.Name != "ada@example.com" {
		t.Errorf("me = %+v", me)
	}
	h.want(call(w.token(t, "console", map[string]any{"roles": []string{"mast.viewer", "quay.publisher"}})), http.StatusOK).json(t, &me)
	if me.Role != RolePublisher {
		t.Errorf("me = %+v, want the role by its plain name", me)
	}
	h.want(call(w.token(t, "console", map[string]any{"roles": []string{"admin"}})), http.StatusForbidden)
	h.want(call(w.token(t, "other-app", map[string]any{"roles": []string{"viewer"}})), http.StatusUnauthorized)
	h.want(call("qcp_not_a_key"), http.StatusUnauthorized)
	var login map[string]map[string]string
	h.want(h.call("", http.MethodGet, "/v1/login", nil), http.StatusOK).json(t, &login)
	if login["ward"]["issuer"] != w.issuer || login["ward"]["client_id"] != "console" {
		t.Errorf("login = %v", login)
	}

	// Ward's keys unavailable.
	down := newHarness(t, func(c *Config) {
		c.Keys = nil
		c.Ward = &Ward{Issuer: "http://127.0.0.1:1", App: "console"}
	})
	req, _ := http.NewRequest(http.MethodGet, down.http.URL+"/v1/me", nil)
	req.Header.Set("Authorization", "Bearer "+w.token(t, "console", nil))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("status %d with ward down", resp.StatusCode)
	}
	req.Header.Set("Authorization", "Bearer qcp_a_b")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("a key without keys: status %d", resp.StatusCode)
	}
}

func TestRun(t *testing.T) {
	dir := t.TempDir()
	secret, k := key(t, "admin", RolePublisher)
	config := filepath.Join(dir, "control.toml")
	content := fmt.Sprintf(`[http]
address = "127.0.0.1:0"

[database]
url = %q

[[keys]]
id = %q
sha256 = %q
name = "admin"
role = "publisher"
`, databaseURL(t), k.ID, k.SHA256)
	if err := os.WriteFile(config, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan net.Addr, 1)
	done := make(chan error, 1)
	var log bytes.Buffer
	go func() {
		done <- Run(ctx, []string{"-config", config}, Options{Version: "test", Log: &log, Lookup: func(string) (string, bool) { return "", false },
			Started: func(a net.Addr) { started <- a }})
	}()
	var addr net.Addr
	select {
	case addr = <-started:
	case err := <-done:
		t.Fatalf("Run = %v\n%s", err, log.String())
	case <-time.After(20 * time.Second):
		t.Fatal("not started")
	}
	base := "http://" + addr.String()
	for _, path := range []string{"/livez", "/readyz", "/metrics", "/v1/login"} {
		resp, err := http.Get(base + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("GET %s = %d", path, resp.StatusCode)
		}
	}

	// The command line drives it.
	var out, errOut bytes.Buffer
	file := filepath.Join(dir, "managed.toml")
	if err := os.WriteFile(file, []byte(imported), 0o600); err != nil {
		t.Fatal(err)
	}
	cli := CLI{Stdout: &out, Stderr: &errOut, Stdin: strings.NewReader(imported), Lookup: func(k string) (string, bool) {
		return map[string]string{"QUAY_CTL_URL": base, "QUAY_CTL_KEY": secret}[k], true
	}}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"status"}, "active revision: none published"},
		{[]string{"import", file}, "3 changes from revision 0"},
		{[]string{"import", "-"}, "3 changes from revision 0"},
		{[]string{"diff"}, "+[[routes]]"},
		{[]string{"list"}, "route     echo"},
		{[]string{"list", "cluster"}, "cluster  echo"},
		{[]string{"publish", "-m", "First"}, "published revision 1"},
		{[]string{"export"}, "[[routes]]"},
		{[]string{"export", "-revision", "1"}, "[[routes]]"},
		{[]string{"revisions"}, "First"},
		{[]string{"status"}, "active revision: 1"},
		{[]string{"nodes"}, "GATEWAY"},
	} {
		out.Reset()
		if err := cli.Run(t.Context(), c.args); err != nil || !strings.Contains(out.String(), c.want) {
			t.Errorf("ctl %v = %v:\n%s", c.args, err, out.String())
		}
	}
	// Change the draft with the API, then publish and roll back with the CLI.
	h := &harness{t: t, http: &httptest.Server{URL: base}, keys: map[Role]string{RolePublisher: secret}}
	var item Item
	h.want(h.call(RolePublisher, http.MethodGet, "/v1/resources/route/echo", nil), http.StatusOK).json(t, &item)
	item.Spec["timeout"] = "6s"
	h.want(h.call(RolePublisher, http.MethodPut, "/v1/resources/route/echo", map[string]any{"spec": item.Spec, "version": item.Version}), http.StatusOK)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"publish", "-m", "Second"}, "published revision 2"},
		{[]string{"rollback", "1"}, "published revision 3 with the content of revision 1"},
	} {
		out.Reset()
		if err := cli.Run(t.Context(), c.args); err != nil || !strings.Contains(out.String(), c.want) {
			t.Errorf("ctl %v = %v:\n%s", c.args, err, out.String())
		}
	}
	for _, args := range [][]string{
		{}, {"nope"}, {"publish"}, {"import"}, {"import", "/does/not/exist"}, {"rollback"}, {"rollback", "x"},
		{"rollback", "9"}, {"publish", "-m", "nothing changed"}, {"export", "-revision", "9"}, {"export", "-bad"},
		{"rollback", "1", "-bad"}, {"publish", "-bad"},
	} {
		if err := cli.Run(t.Context(), args); err == nil {
			t.Errorf("ctl %v succeeded", args)
		}
	}
	unset := CLI{Stdout: &out, Stderr: &errOut, Lookup: func(string) (string, bool) { return "", false }}
	if err := unset.Run(t.Context(), []string{"status"}); err == nil {
		t.Error("ctl without a control plane succeeded")
	}
	wrong := CLI{Stdout: &out, Stderr: &errOut, Lookup: func(k string) (string, bool) {
		return map[string]string{"QUAY_CTL_URL": base, "QUAY_CTL_KEY": "qcp_wrong_key"}[k], true
	}}
	if err := wrong.Run(t.Context(), []string{"status"}); err == nil || !strings.Contains(err.Error(), "sign in") {
		t.Errorf("ctl with a wrong key = %v", err)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run = %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("not stopped")
	}
}

func TestRunErrors(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "control.toml")
	for _, c := range []struct{ content, want string }{
		{"[http]\naddress = \"127.0.0.1:0\"\n", "database.url"},
		{"[database]\nurl = \"postgres://x\"\n", "keys"},
		{"[database]\nurl = \"postgres://x\"\n[ward]\nissuer = \"\"\napp = \"\"\n", "ward.issuer"},
		{"[database]\nurl = \"postgres://x\"\n[[keys]]\nid = \"\"\nsha256 = \"x\"\nname = \"\"\nrole = \"root\"\n", "keys[0].role"},
		{"[database]\nurl = \"postgres://x\"\n[http]\nlong_poll = \"-1s\"\n[validation]\nshared_max_window = \"-1s\"\n[consul]\nkey = \"\"\ninterval = \"-1s\"\n[[keys]]\nid = \"a\"\nsha256 = \"00\"\nname = \"a\"\nrole = \"node\"\n", "consul.key"},
		{"[database]\nurl = \"postgres://x\"\n[http.tls]\ncert_file = \"/no\"\nkey_file = \"/no\"\n[[keys]]\nid = \"a\"\nsha256 = \"" + strings.Repeat("0", 64) + "\"\nname = \"a\"\nrole = \"node\"\n", "http.tls"},
	} {
		if err := os.WriteFile(config, []byte(c.content), 0o600); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		err := Run(ctx, []string{"-config", config}, Options{Log: io.Discard, Lookup: func(string) (string, bool) { return "", false }})
		cancel()
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("Run(%q) = %v, want %q", c.content, err, c.want)
		}
	}
}

// Every error of the API is a problem with a reason, whichever endpoint it
// comes from.
func TestReasons(t *testing.T) {
	h := newHarness(t, nil)
	reason := func(r result, status int, want string) {
		t.Helper()
		p, ok := problem.Read(r.body)
		if !ok || r.status != status || p.Reason() != want || r.header.Get("Content-Type") != "application/problem+json" || r.header.Get("Cache-Control") != "no-store" {
			t.Errorf("%d %v %s, want %d %s", r.status, r.header, r.body, status, want)
		}
	}
	get := func(role Role, path string) result { return h.call(role, http.MethodGet, path, nil) }

	reason(get("", "/v1/me"), 401, "UNAUTHENTICATED")
	reason(get(RoleNode, "/v1/me"), 403, "ROLE_REQUIRED")
	reason(get(RolePublisher, "/v1/node/config?node=gw"), 403, "ROLE_REQUIRED")
	reason(get(RoleNode, "/v1/node/config?node=gw&wait=0s"), 404, "NOTHING_PUBLISHED")
	reason(get(RoleNode, "/v1/node/config?node=-"), 400, "INVALID_PARAMETER")
	reason(get(RoleNode, "/v1/node/config?node=gw&wait=soon"), 400, "INVALID_PARAMETER")
	reason(h.call(RoleNode, http.MethodPost, "/v1/node/report", map[string]any{"node": "-"}), 400, "INVALID_PARAMETER")
	reason(h.call(RoleNode, http.MethodPost, "/v1/node/report", map[string]any{"nodes": "gw"}), 400, "INVALID_BODY")

	for _, path := range []string{"/v1/resources?kind=x", "/v1/export?revision=x", "/v1/revisions?before=x", "/v1/revisions?limit=0", "/v1/audit?limit=201"} {
		reason(get(RoleViewer, path), 400, "INVALID_PARAMETER")
	}
	reason(get(RoleViewer, "/v1/resources/x/a"), 404, "UNKNOWN_KIND")
	reason(get(RoleViewer, "/v1/resources/route/a"), 404, "RESOURCE_NOT_FOUND")
	for _, path := range []string{"/v1/revisions/9", "/v1/revisions/x", "/v1/revisions/9/diff", "/v1/export?revision=9"} {
		reason(get(RoleViewer, path), 404, "REVISION_NOT_FOUND")
	}
	reason(h.call(RolePublisher, http.MethodDelete, "/v1/nodes/gone", nil), 404, "GATEWAY_NOT_FOUND")

	cluster := func(version int, spec any) result {
		return h.call(RoleEditor, http.MethodPut, "/v1/resources/cluster/echo", map[string]any{"version": version, "spec": spec})
	}
	spec := map[string]any{"name": "echo", "endpoints": []any{map[string]any{"address": "127.0.0.1:1"}}}
	reason(h.call(RoleViewer, http.MethodPut, "/v1/resources/cluster/echo", map[string]any{}), 403, "ROLE_REQUIRED")
	reason(cluster(0, nil), 400, "SPEC_REQUIRED")
	reason(cluster(0, map[string]any{"name": "echo", "nope": 1}), 422, "CONFIGURATION_REJECTED")
	reason(cluster(3, spec), 404, "RESOURCE_NOT_FOUND")
	h.want(cluster(0, spec), http.StatusCreated)
	reason(cluster(0, spec), 409, "RESOURCE_EXISTS")
	reason(cluster(3, spec), 409, "RESOURCE_STALE")
	reason(h.call(RoleEditor, http.MethodDelete, "/v1/resources/cluster/echo", nil), 400, "VERSION_REQUIRED")
	reason(h.call(RoleEditor, http.MethodDelete, "/v1/resources/cluster/echo?version=9", nil), 409, "RESOURCE_STALE")

	reason(h.call(RoleEditor, http.MethodPost, "/v1/draft/import", "routes = [1]"), 422, "CONFIGURATION_REJECTED")
	reason(h.call(RoleEditor, http.MethodPost, "/v1/draft/import", strings.Repeat("#", portcontrol.MaxBody+1)), 413, "BODY_TOO_LARGE")
	h.want(h.call(RoleEditor, http.MethodPost, "/v1/draft/import", imported), http.StatusOK)

	publish := func(in map[string]any) result { return h.call(RolePublisher, http.MethodPost, "/v1/revisions", in) }
	reason(h.call(RoleEditor, http.MethodPost, "/v1/revisions", map[string]any{"message": "m"}), 403, "ROLE_REQUIRED")
	reason(publish(map[string]any{}), 400, "MESSAGE_REQUIRED")
	reason(publish(map[string]any{"message": "m", "draft_sha256": "old"}), 409, "DRAFT_CHANGED")
	h.want(publish(map[string]any{"message": "m"}), http.StatusCreated)
	reason(publish(map[string]any{"message": "m"}), 409, "NO_CHANGES")

	rollback := func(n int) result {
		return h.call(RolePublisher, http.MethodPost, fmt.Sprintf("/v1/revisions/%d/rollback", n), map[string]any{})
	}
	reason(get(RoleViewer, "/v1/revisions/1/diff?against=x"), 400, "INVALID_PARAMETER")
	reason(rollback(1), 409, "NO_CHANGES")
	reason(rollback(9), 404, "REVISION_NOT_FOUND")
	h.want(h.call(RoleEditor, http.MethodPut, "/v1/resources/cluster/spare", map[string]any{"version": 0,
		"spec": map[string]any{"name": "spare", "endpoints": []any{map[string]any{"address": "127.0.0.1:1"}}}}), http.StatusCreated)
	h.want(publish(map[string]any{"message": "m"}), http.StatusCreated)
	h.want(h.call(RoleEditor, http.MethodDelete, "/v1/resources/cluster/spare?version=1", nil), http.StatusNoContent)
	reason(rollback(1), 409, "UNPUBLISHED_CHANGES")
}

func TestSiteSets(t *testing.T) {
	h := newHarness(t, nil)
	doc := imported + `
[[site_sets]]
name="edge"
max_body_bytes=32
sites=[{action="deny",path="^/private"},{action="gateway"}]
`
	h.want(h.call(RoleEditor, http.MethodPost, "/v1/draft/import", doc), http.StatusOK)
	const path = "/v1/resources/site_set/edge"
	var item Item
	h.want(h.call(RoleViewer, http.MethodGet, path, nil), http.StatusOK).json(t, &item)
	deny := map[string]any{"action": "deny", "path": "^/private", "status": 200}
	item.Spec["sites"] = []any{deny, map[string]any{"action": "gateway", "target": "api.example.com"}}
	put := func(version int) result {
		return h.call(RoleEditor, http.MethodPut, path, map[string]any{"spec": item.Spec, "version": version})
	}
	h.want(put(1), http.StatusOK)
	var draft DraftView
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/draft", nil), http.StatusOK).json(t, &draft)
	if len(draft.Problems) != 1 || draft.Problems[0].Kind != KindSiteSet || draft.Problems[0].Name != "edge" {
		t.Fatalf("problems = %v", draft.Problems)
	}
	h.want(h.call(RolePublisher, http.MethodPost, "/v1/revisions", map[string]string{"message": "Broken"}), http.StatusUnprocessableEntity)
	deny["status"] = 403
	h.want(put(2), http.StatusOK)
	h.want(h.call(RolePublisher, http.MethodPost, "/v1/revisions", map[string]string{"message": "Sites"}), http.StatusCreated)
	r := h.want(h.call(RoleNode, http.MethodGet, "/v1/node/config?node=gw-1&revision=0", nil), http.StatusOK)
	if !strings.Contains(string(r.body), "[[site_sets]]") {
		t.Fatal(string(r.body))
	}
	body := string(r.body)
	if first, second := strings.Index(body, "status = 403"), strings.Index(body, `target = "api.example.com"`); first < 0 || second <= first {
		t.Fatalf("node rules out of order: %s", body)
	}
	var overview struct {
		Resources map[string]int `json:"resources"`
	}
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/overview", nil), http.StatusOK).json(t, &overview)
	if overview.Resources["site_sets"] != 1 {
		t.Errorf("overview = %v", overview)
	}
}
