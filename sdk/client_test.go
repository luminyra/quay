package quay

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestControl(t *testing.T) {
	ctx := t.Context()
	type exchange struct{ route, body, response string }
	steps := []exchange{
		{"GET /login", "", `{"ward":{"issuer":"test","client_id":"quay"}}`},
		{"GET /me", "", `{"role":"viewer"}`},
		{"GET /overview", "", `{"nodes":{"total":2}}`},
		{"GET /resources?kind=route", "", `{"items":[{"name":"api"}]}`},
		{"GET /resources/route/api", "", `{"spec":{"id":9007199254740993},"version":2}`},
		{"PUT /resources/route/api", `{"spec":{"id":9007199254740993},"version":2}`, `{"version":3}`},
		{"DELETE /resources/route/api?version=3", "", ""},
		{"POST /draft/discard", "", `{}`},
		{"POST /draft/import", "name='api'", `{}`},
		{"GET /draft", "", `{"sha256":"reviewed"}`},
		{"GET /export?revision=1", "", "name='api'"},
		{"POST /revisions", `{"draft_sha256":"reviewed","message":"start"}`, `{"number":2}`},
		{"GET /revisions?before=3&limit=1", "", `{"next":2}`},
		{"GET /revisions/2", "", `{"number":2}`},
		{"GET /revisions/2/diff?against=1", "", `{"against":1}`},
		{"POST /revisions/1/rollback", `{"force":false,"message":"back"}`, `{"restored_from":1,"kept_out":[{"provider":"keys","type":"api_key","id":"leaked","subject":"s"}]}`},
		{"POST /history", `{"message":"restored"}`, `{"epoch":7,"revision":2}`},
		{"GET /audit?actor=a%2Bb&from=1970-01-01T00%3A00%3A00Z&kind=route", "", `{"items":[{"id":42}]}`},
		{"GET /nodes", "", `{"active":3}`},
		{"DELETE /nodes/edge", "", ""},
		{"GET /node/config?node=edge&revision=0&wait=1s", "", "name='api'"},
		{"GET /node/config?node=edge&revision=3&wait=0s", "", ""},
		{"POST /node/report", `{"node":"edge","quay_version":"v1","revision":3,"rejected_revision":0,"error":"","started_at":null}`, ""},
	}
	pending := make(chan exchange, len(steps))
	for _, st := range steps {
		pending <- st
	}
	close(pending)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		st, ok := <-pending
		if !ok {
			t.Error("unexpected request")
			w.WriteHeader(500)
			return
		}
		auth := "Bearer test"
		if st.route == "GET /login" {
			auth = ""
		}
		body, _ := io.ReadAll(r.Body)
		if r.Method+" "+strings.TrimPrefix(r.RequestURI, "/prefix/v1") != st.route || !strings.HasPrefix(r.RequestURI, "/prefix/v1/") || r.Header.Get("Authorization") != auth || string(body) != st.body {
			t.Errorf("want %+v, got %s %s %q", st, r.Method, r.RequestURI, body)
		}
		if st.route == "POST /draft/import" && r.Header.Get("Content-Type") != "application/toml" {
			t.Error("expected TOML")
		}
		if r.URL.Path == "/prefix/v1/node/config" {
			w.Header().Set("Quay-Revision", "3")
			if st.response == "" {
				w.WriteHeader(304)
				return
			}
		}
		if st.response == "" {
			w.WriteHeader(204)
			return
		}
		io.WriteString(w, st.response)
	}))
	defer s.Close()
	check := func(err error, ok bool) {
		t.Helper()
		if err != nil || !ok {
			t.Fatalf("unexpected response, error %v", err)
		}
	}
	c, err := New(s.URL+"/prefix/", "test", s.Client())
	check(err, c != nil)
	login, err := c.Login(ctx)
	check(err, login.Ward != nil && login.Ward.ClientID == "quay")
	me, err := c.Me(ctx)
	check(err, me.Role == RoleViewer)
	ov, err := c.Overview(ctx)
	check(err, ov.Nodes.Total == 2)
	rs, err := c.Resources(ctx, KindRoute)
	check(err, len(rs) == 1 && rs[0].Name == "api")
	item, err := c.Resource(ctx, KindRoute, "api")
	check(err, item.Spec["id"] == json.Number("9007199254740993"))
	put, err := c.PutResource(ctx, Resource{KindRoute, "api", item.Spec}, item.Version)
	check(err, put.Version == 3)
	check(c.DeleteResource(ctx, KindRoute, "api", put.Version), true)
	_, err = c.DiscardDraft(ctx)
	check(err, true)
	_, err = c.ImportDraft(ctx, []byte("name='api'"))
	check(err, true)
	draft, err := c.Draft(ctx)
	check(err, draft.SHA256 == "reviewed")
	doc, err := c.Export(ctx, 1)
	check(err, string(doc) == "name='api'")
	rev, err := c.Publish(ctx, "start", draft.SHA256)
	check(err, rev.Number == 2)
	page, err := c.Revisions(ctx, Page{Before: 3, Limit: 1})
	check(err, page.Next != nil && *page.Next == 2)
	rev, err = c.Revision(ctx, 2)
	check(err, rev.Number == 2)
	diff, err := c.Diff(ctx, 2, new(int64(1)))
	check(err, diff.Against == 1)
	rev, err = c.Rollback(ctx, 1, "back", false)
	check(err, rev.RestoredFrom == 1)
	check(nil, len(rev.KeptOut) == 1 && rev.KeptOut[0].ID == "leaked")
	history, err := c.NewHistory(ctx, "restored")
	check(err, history == History{Epoch: 7, Revision: 2})
	audit, err := c.Audit(ctx, Page{}, AuditFilter{Actor: "a+b", Kind: KindRoute, From: time.Unix(0, 0).UTC()})
	check(err, len(audit.Items) == 1 && audit.Items[0].ID == 42)
	nodes, err := c.Nodes(ctx)
	check(err, nodes.Active == 3)
	check(c.ForgetNode(ctx, "edge"), true)
	cfg, err := c.PollConfig(ctx, "edge", 0, time.Second)
	check(err, cfg.Revision == 3 && string(cfg.Document) == string(doc))
	cfg, err = c.PollConfig(ctx, "edge", 3, 0)
	check(err, cfg.NotModified && cfg.Document == nil)
	check(c.ReportNode(ctx, NodeReport{Node: "edge", Version: "v1", Revision: 3}), true)
	if len(pending) > 0 {
		t.Fatal("missing requests")
	}
}

func TestRefusals(t *testing.T) {
	ctx := t.Context()
	for _, addr := range []string{"http://example.com", "https://u@example.org", "https://example.org?q=1", "/relative"} {
		if _, err := New(addr, "test", nil); err == nil {
			t.Error(addr)
		}
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/me":
			http.Redirect(w, r, "/other", 302)
		case "/v1/draft":
			w.WriteHeader(409)
			io.WriteString(w, `{"code":"ABORTED","details":[{"reason":"CONFLICT"}]}`)
		case "/v1/nodes":
			io.WriteString(w, "null")
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	}))
	defer s.Close()
	if _, err := New(s.URL, "Bearer test", nil); err == nil {
		t.Fatal("accepted double bearer")
	}
	anon, _ := New(s.URL, "", nil)
	if _, err := anon.Me(ctx); err == nil {
		t.Error("missing token")
	}
	c, _ := New(s.URL, "test", nil)
	_, err := c.Me(ctx)
	var e *Error
	if !errors.As(err, &e) || e.Status != 302 {
		t.Fatal(err)
	}
	_, err = c.Draft(ctx)
	if !errors.As(err, &e) || e.Status != 409 || e.Code != "ABORTED" || len(e.Details) != 1 || e.Details[0].Reason != "CONFLICT" {
		t.Fatal(err)
	}
	if _, err = c.Nodes(ctx); err == nil {
		t.Error("accepted null")
	}
	if _, err = c.Publish(ctx, "", " "); err == nil {
		t.Error("missing digest")
	}
	if err = c.DeleteResource(ctx, KindRoute, "api", 0); err == nil {
		t.Error("missing version")
	}
	for _, v := range []string{"", ".", "..", "a/b", "a\\b"} {
		if err := c.ForgetNode(ctx, v); err == nil {
			t.Error(v)
		}
	}
}
