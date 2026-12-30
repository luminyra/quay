package quay_test

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/luminyra/quay/sdk/go"
)

func control(t *testing.T, handler http.HandlerFunc) *quay.Client {
	t.Helper()
	s := httptest.NewServer(handler)
	t.Cleanup(s.Close)
	c, err := quay.New(s.URL, "test", s.Client())
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestCollections(t *testing.T) {
	// Explicit false and zero, int64 values beyond JS precision, duration
	// strings and nested arrays must survive a read/modify/write cycle.
	forward := false
	roundTrip(t, "provider", (*quay.Client).Providers, quay.ProviderSpec{
		Name: "edge", ForwardCredential: &forward,
		HMAC: &quay.HMAC{Keys: []quay.HMACRecord{{ID: "p1", Secret: "${PARTNER_SECRET}", Subject: "partner"}}},
	}, `{"name":"edge","forward_credential":false,"hmac":{"keys":[{"id":"p1","secret":"${PARTNER_SECRET}","subject":"partner"}]}}`)
	roundTrip(t, "client_policy", (*quay.Client).ClientPolicies, quay.ClientPolicySpec{
		Name: "edge", Platforms: map[string]quay.ClientPlatform{"ios": {Minimum: "2.3.0"}},
	}, `{"name":"edge","platforms":{"ios":{"minimum":"2.3.0"}}}`)
	roundTrip(t, "cluster", (*quay.Client).Clusters, quay.ClusterSpec{
		Name: "edge", Protocol: "h2c", Endpoints: []quay.Endpoint{{Address: "127.0.0.1:50051"}},
		HealthCheck: &quay.HealthCheck{Type: "grpc", Interval: "2s"},
	}, `{"name":"edge","protocol":"h2c","endpoints":[{"address":"127.0.0.1:50051"}],"health_check":{"type":"grpc","interval":"2s"}}`)
	roundTrip(t, "route", (*quay.Client).Routes, quay.RouteSpec{
		Name: "edge", Match: quay.Match{Prefix: "/v1"},
		Split:   []quay.WeightedCluster{{Cluster: "old", Weight: 0}, {Cluster: "echo", Weight: 100}},
		Plugins: quay.Plugins{Auth: &quay.RouteAuth{Providers: []string{"keys"}}, ClientPolicy: "apps"},
	}, `{"name":"edge","match":{"prefix":"/v1"},"split":[{"cluster":"old","weight":0},{"cluster":"echo","weight":100}],"plugins":{"auth":{"providers":["keys"]},"client_policy":"apps"}}`)
	roundTrip(t, "site_set", (*quay.Client).SiteSets, quay.SiteSetSpec{
		Name: "edge", Sites: []quay.Site{{Status: 403, Action: "deny"}}, MaxBodyBytes: 9007199254740993,
	}, `{"name":"edge","sites":[{"status":403,"action":"deny"}],"max_body_bytes":9007199254740993}`)
}

func roundTrip[S quay.Spec](
	t *testing.T, kind string, selectKind func(*quay.Client) quay.Collection[S], spec S, wire string,
) {
	t.Helper()
	t.Run(kind, func(t *testing.T) {
		path := "/v1/resources/" + kind + "/edge"
		row := fmt.Sprintf(`{"kind":%q,"name":"edge","spec":%s,"version":7,"updated_by":"editor","updated_at":"2026-01-01T00:00:00Z"}`, kind, wire)
		type step struct{ request, body, response string }
		steps := []step{
			{"PUT " + path, `{"spec":` + wire + `,"version":0}`, row},
			{"GET " + path, "", row},
			{"PUT " + path, `{"spec":` + wire + `,"version":7}`, strings.Replace(row, `"version":7`, `"version":8`, 1)},
			{"DELETE " + path + "?version=8", "", ""},
			{"GET /v1/resources?kind=" + kind, "", fmt.Sprintf(`{"items":[{"kind":%q,"name":"edge","spec":%s,"version":0,"change":"removed"}]}`, kind, wire)},
		}
		queue := make(chan step, len(steps))
		for _, step := range steps {
			queue <- step
		}
		close(queue)
		c := selectKind(control(t, func(w http.ResponseWriter, r *http.Request) {
			got, _ := io.ReadAll(r.Body)
			want, ok := <-queue
			if !ok || r.Method+" "+r.RequestURI != want.request || r.Header.Get("Authorization") != "Bearer test" || string(got) != want.body {
				t.Errorf("unexpected %s %s %s", r.Method, r.RequestURI, got)
			}
			if want.response == "" {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			io.WriteString(w, want.response)
		}))
		ctx := t.Context()
		created, err := c.Create(ctx, spec)
		if err != nil || created.Version != 7 || !reflect.DeepEqual(created.Spec, spec) {
			t.Fatalf("create: %+v %v", created, err)
		}
		got, err := c.Get(ctx, "edge")
		if err != nil || got.UpdatedBy != "editor" || got.UpdatedAt.IsZero() || !reflect.DeepEqual(got, created) {
			t.Fatalf("get: %+v %v", got, err)
		}
		next, err := c.Update(ctx, got)
		if err != nil || next.Version != 8 {
			t.Fatalf("update: %+v %v", next, err)
		}
		if err := c.Delete(ctx, next.Name, next.Version); err != nil {
			t.Fatal(err)
		}
		items, err := c.List(ctx)
		if err != nil || len(items) != 1 || items[0].Change != quay.Removed || !reflect.DeepEqual(items[0].Spec, spec) || len(queue) != 0 {
			t.Fatalf("list: %+v %v", items, err)
		}
		if _, err := c.Update(ctx, items[0]); err == nil {
			t.Fatal("updated a removed resource")
		}
	})
}

func TestDraftGuards(t *testing.T) {
	ctx := t.Context()
	c := control(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected %s %s", r.Method, r.RequestURI)
		w.WriteHeader(500)
	})
	for _, spec := range []quay.ProviderSpec{
		{Name: "keys", HMAC: &quay.HMAC{Keys: []quay.HMACRecord{{SecretFile: "file"}, {Secret: "literal"}}}},
		{Name: "keys", APIKey: &quay.APIKey{Store: &quay.APIKeyStore{Token: "${literal-secret}"}}},
	} {
		if _, err := c.Providers().Create(ctx, spec); err == nil || strings.Contains(err.Error(), "literal") {
			t.Fatalf("missing protection: %v", err)
		}
	}
	for _, name := range []string{"", "../escape", "A", "end-", strings.Repeat("a", 129)} {
		if _, err := c.Routes().Create(ctx, quay.RouteSpec{Name: name}); err == nil {
			t.Fatalf("accepted name %q", name)
		}
	}
	if err := c.Clusters().Delete(ctx, "edge", 0); err == nil {
		t.Fatal("accepted delete without version")
	}
	item := quay.DraftItem[quay.RouteSpec]{Kind: quay.KindRoute, Name: "edge", Version: 1, Spec: quay.RouteSpec{Name: "renamed"}}
	if _, err := c.Routes().Update(ctx, item); err == nil {
		t.Fatal("accepted rename")
	}
}

func TestUnknownSettingsAndConflict(t *testing.T) {
	ctx := t.Context()
	c := control(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "GET":
			io.WriteString(w, `{"kind":"route","name":"echo","spec":{"name":"echo","plugins":{"new_policy":{}}},"version":5}`)
		case "PUT":
			got, _ := io.ReadAll(r.Body)
			if string(got) != `{"spec":{"name":"echo","timeout":"7s"},"version":4}` {
				t.Errorf("bad update: %s", got)
			}
			w.WriteHeader(http.StatusConflict)
			io.WriteString(w, `{"code":"CONFLICT","detail":"stale"}`)
		}
	})
	if _, err := c.Routes().Get(ctx, "echo"); err == nil || !strings.Contains(err.Error(), "new_policy") {
		t.Fatalf("unknown field: %v", err)
	}
	raw, err := c.Resource(ctx, quay.KindRoute, "echo")
	if err != nil || raw.Spec["plugins"] == nil {
		t.Fatalf("raw fallback: %+v %v", raw, err)
	}
	if _, err := c.Clusters().Decode(raw.Resource); err == nil {
		t.Fatal("accepted wrong kind")
	}
	r := quay.Resource{Kind: quay.KindRoute, Name: "echo", Spec: map[string]any{"name": "echo", "timeout": "5s"}}
	spec, err := c.Routes().Decode(r)
	if err != nil || spec.Timeout != "5s" {
		t.Fatalf("decode: %+v %v", spec, err)
	}
	spec.Timeout = "7s"
	_, err = c.Routes().Update(ctx, quay.DraftItem[quay.RouteSpec]{Kind: r.Kind, Name: r.Name, Spec: spec, Version: 4})
	var api *quay.Error
	if !errors.As(err, &api) || api.Status != 409 || api.Detail != "stale" {
		t.Fatalf("conflict: %v", err)
	}
}
