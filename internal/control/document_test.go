package control

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/luminyra/codec/toml"
	domain "github.com/luminyra/quay/internal/domain/control"
)

const sample = `[[auth.providers]]
name = "keys"
api_key.prefix = "demo"
api_key.keys = [{ id = "tZ6Du78cemnD", sha256 = "14dce2c37cfecbc5200357c373acef5ad02df05d431f40f3f7f935f46be7fd8a", subject = "demo-client", expires_at = 2030-01-01T00:00:00Z }]

[[auth.providers]]
name = "partners"
hmac.keys = [{ id = "p1", secret = "${PARTNER_SECRET}", subject = "partner" }]

[[client_policies]]
name = "apps"
unknown_platform = "refuse"
platforms.ios = { minimum = "2.3.0", recommended = "2.6.0", upgrade_url = "https://apps.example.com/ios" }
platforms.web = { minimum = "0" }

[[clusters]]
name = "echo"
protocol = "h2c"
endpoints = [{ address = "127.0.0.1:50051" }, { address = "127.0.0.1:50052", weight = 3 }]
health_check = { type = "grpc", interval = "2s" }

[[routes]]
name = "echo-rest"
match.prefix = "/v1"
cluster = "echo"
timeout = "5s"
transcode.services = ["test.v1.Echo"]
plugins.auth.public = true
plugins.client_policy = "apps"
plugins.rate_limit.per_ip = { rate = 5, burst = 10 }
plugins.cors.allowed_origins = ["http://localhost:3000"]
request_headers.set = { "X-Env" = "${STAGE}" }

[[routes]]
name = "echo-grpc"
match.prefix = "/test.v1.Echo"
cluster = "echo"
plugins.auth.providers = ["keys", "partners"]
plugins.max_concurrency = 1000
plugins.cache = { ttl = "30s" }
`

func parse(t *testing.T, doc string) []Resource {
	t.Helper()
	rs, err := Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	return rs
}

func TestParseRenderRoundTrip(t *testing.T) {
	rs := parse(t, sample)
	if len(rs) != 6 {
		t.Fatalf("got %d resources", len(rs))
	}
	Sort(rs)
	data, err := Render(rs)
	if err != nil {
		t.Fatal(err)
	}
	again := parse(t, string(data))
	Sort(again)
	if changes := Changes(rs, again); len(changes) != 0 {
		t.Errorf("a round trip changed %v:\n%s", changes, data)
	}
	// The rendering reads like a hand-written file.
	for _, want := range []string{"[[routes]]\nname = \"echo-grpc\"", "\n[routes.plugins]\n", "cache = {ttl = \"30s\"}", "X-Env = \"${STAGE}\"", "\n[routes.plugins.rate_limit]\n",
		"[[client_policies]]\nname = \"apps\"\nunknown_platform = \"refuse\"\n\n[client_policies.platforms]\n"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("rendering lacks %q:\n%s", want, data)
		}
	}
	if v := Validate(rs, Validation{}); len(v) != 0 {
		t.Errorf("Validate = %v", v)
	}
	// Long lists take a line per item, and empty tables stay.
	long := Spec{"name": "c", "endpoints": []any{
		map[string]any{"address": "orders-1.internal.example.com:9090"},
		map[string]any{"address": "orders-2.internal.example.com:9090"},
	}, "connection": map[string]any{}}
	data, err = Render([]Resource{{Kind: KindCluster, Name: "c", Spec: long}})
	if err != nil {
		t.Fatal(err)
	}
	want := "[[clusters]]\nname = \"c\"\nconnection = {}\nendpoints = [\n  {address = \"orders-1.internal.example.com:9090\"},\n  {address = \"orders-2.internal.example.com:9090\"},\n]\n"
	if string(data) != want {
		t.Errorf("Render =\n%s\nwant\n%s", data, want)
	}
}

func TestParseRejects(t *testing.T) {
	for _, c := range []struct{ doc, want string }{
		{"[[listeners]]\nname = \"x\"\n", "holds auth.providers, client_policies, clusters, routes and site_sets alone"},
		{"routes = [1]\n", "must be a table"},
		{"[[routes]]\nname = \"a\"\n[[routes]]\nname = \"a\"\n", "is used twice"},
		{"[[routes]]\nname = \"Bad Name\"\n", "lower-case"},
		{"[[routes]]\nname = \"a\"\nnope = 1\n", "nope"},
		{"[[clusters]]\nname = \"a\"\nprotocol = 3\n", "protocol"},
		{"[[client_policies]]\nname = \"a\"\nminimum = \"1\"\n", "minimum"},
		{"not toml", "holds auth.providers"},
	} {
		_, err := Parse([]byte(c.doc))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("Parse(%q) = %v, want %q", c.doc, err, c.want)
		}
	}
}

func TestCheckSpec(t *testing.T) {
	ok := Spec{"name": "a", "cluster": "c"}
	if err := CheckSpec(KindRoute, "a", ok); err != nil {
		t.Error(err)
	}
	for _, c := range []struct {
		kind Kind
		name string
		spec Spec
		want string
	}{
		{"listener", "a", ok, "unknown kind"},
		{KindRoute, "b", ok, "must match"},
		{KindRoute, strings.Repeat("a", 129), Spec{"name": strings.Repeat("a", 129)}, "at most 128"},
		{KindRoute, "a", Spec{"name": "a", "timeout": "soon"}, "timeout"},
	} {
		err := CheckSpec(c.kind, c.name, c.spec)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("CheckSpec(%s, %s) = %v, want %q", c.kind, c.name, err, c.want)
		}
	}
}

func TestValidate(t *testing.T) {
	rs := parse(t, sample)
	problem := func(ps Problems, kind Kind, name, field string) bool {
		for _, p := range ps {
			if p.Kind == kind && p.Name == name && strings.Contains(p.Field, field) {
				return true
			}
		}
		return false
	}
	// A route that names a missing cluster is located by name.
	broken := append(rs, Resource{Kind: KindRoute, Name: "zz", Spec: Spec{"name": "zz", "cluster": "missing", "plugins": map[string]any{"auth": map[string]any{"public": true}}}})
	if ps := Validate(broken, Validation{}); !problem(ps, KindRoute, "zz", "cluster") {
		t.Errorf("Validate = %v", ps)
	}
	// So is a client policy, and a route that names a missing one.
	broken = parse(t, strings.NewReplacer(`minimum = "2.3.0"`, `minimum = "soon"`, `client_policy = "apps"`, `client_policy = "gone"`).Replace(sample))
	if ps := Validate(broken, Validation{}); !problem(ps, KindClientPolicy, "apps", "platforms.ios.minimum") || !problem(ps, KindRoute, "echo-rest", "plugins.client_policy") {
		t.Errorf("Validate = %v", ps)
	}
	// Secrets must be references.
	literal := parse(t, `[[auth.providers]]
name = "p"
hmac.keys = [{ id = "k", secret = "plain", subject = "s" }]
[[auth.providers]]
name = "s"
api_key.prefix = "x"
api_key.store = { url = "http://keys/{id}", token = "plain" }
`)
	ps := Validate(literal, Validation{})
	if !problem(ps, KindProvider, "p", "hmac.keys[0].secret") || !problem(ps, KindProvider, "s", "api_key.store.token") {
		t.Errorf("Validate = %v", ps)
	}
	if !strings.Contains(ps.Error(), "provider p: hmac.keys[0].secret is a secret") {
		t.Errorf("Error() = %s", ps.Error())
	}
	// Clusters may name the gateways' discovery entries.
	discovered := parse(t, `[[clusters]]
name = "orders"
discovery = { discoverer = "consul", service = "orders" }
[[routes]]
name = "orders"
cluster = "orders"
plugins.auth.public = true
plugins.rate_limit.global = { rate = 10, per = "1m", shared = true }
`)
	ps = Validate(discovered, Validation{})
	if !problem(ps, KindCluster, "orders", "discovery.discoverer") || !problem(ps, KindRoute, "orders", "shared") {
		t.Errorf("Validate = %v", ps)
	}
	if ps := Validate(discovered, Validation{Discovery: []string{"consul"}, SharedStore: true}); len(ps) != 0 {
		t.Errorf("Validate = %v", ps)
	}
	// Gateways need at least one route.
	if ps := Validate(nil, Validation{}); len(ps) == 0 || ps[0].Field != "routes" {
		t.Errorf("Validate(nil) = %v", ps)
	}
}

func TestChanges(t *testing.T) {
	a := parse(t, sample)
	b := parse(t, strings.Replace(sample, `timeout = "5s"`, `timeout = "6s"`, 1)+"\n[[clusters]]\nname = \"more\"\n")
	b = b[1:] // drop the provider keys
	got := Changes(a, b)
	want := []Changed{
		{Kind: KindProvider, Name: "keys", Change: Removed},
		{Kind: KindCluster, Name: "more", Change: Added},
		{Kind: KindRoute, Name: "echo-rest", Change: Modified},
	}
	if len(got) != len(want) {
		t.Fatalf("Changes = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("Changes[%d] = %v, want %v", i, got[i], want[i])
		}
	}
}

func TestFromJSON(t *testing.T) {
	d := json.NewDecoder(strings.NewReader(`{"name":"a","weight":3,"ratio":0.5,"list":[1,{"x":2}],"on":true}`))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		t.Fatal(err)
	}
	got, err := FromJSON(v)
	if err != nil {
		t.Fatal(err)
	}
	data, err := toml.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte("weight = 3\n")) || !bytes.Contains(data, []byte("ratio = 0.5")) || !bytes.Contains(data, []byte("x = 2")) {
		t.Errorf("FromJSON gave %s", data)
	}
	if _, err := FromJSON(map[string]any{"a": nil}); err == nil {
		t.Error("null passed")
	}
	if _, err := FromJSON([]any{json.Number("1e999")}); err == nil {
		t.Error("an overflowing number passed")
	}
	if _, err := FromJSON(map[string]any{"a": []any{nil}}); err == nil {
		t.Error("a nested null passed")
	}
}

func TestRenderErrors(t *testing.T) {
	_, err := Render([]Resource{{Kind: KindRoute, Name: "a", Spec: Spec{"name": "a", "bad": []any{nil}}}})
	if err == nil {
		t.Error("an unrenderable spec passed")
	}
	if _, err := Render([]Resource{{Kind: KindRoute, Name: "a", Spec: Spec{"name": "a", "t": map[string]any{"x": map[string]any{"y": []any{nil}}}}}}); err == nil {
		t.Error("an unrenderable table passed")
	}
	if err := CheckSpec(KindRoute, "a", Spec{"name": "a", "bad": []any{nil}}); err == nil {
		t.Error("CheckSpec passed an unrenderable spec")
	}
}

func TestProblems(t *testing.T) {
	err := error(Problems{{Field: "routes", Message: "is required"}, {Kind: KindRoute, Name: "a", Message: "bad"}})
	if got := err.Error(); got != "routes is required; route a: bad" {
		t.Errorf("Error() = %q", got)
	}
	got := domain.AsProblems(errors.New("plain"), Problem{Field: "x"})
	if len(got) != 1 || got[0].Field != "x" {
		t.Errorf("asProblems = %v", got)
	}
	got = domain.AsProblems(Problems{{Field: "y", Message: "m"}}, Problem{Field: "x"})
	if got[0].Field != "x.y" {
		t.Errorf("asProblems = %v", got)
	}
}

func TestRoles(t *testing.T) {
	for _, c := range []struct {
		have, need Role
		ok         bool
	}{
		{RolePublisher, RoleViewer, true}, {RoleEditor, RoleEditor, true}, {RoleViewer, RoleEditor, false},
		{RoleNode, RoleViewer, false}, {RolePublisher, RoleNode, false}, {RoleNode, RoleNode, true},
	} {
		if got := c.have.Allows(c.need); got != c.ok {
			t.Errorf("%s.Allows(%s) = %v", c.have, c.need, got)
		}
	}
}

func TestValidateCountsWhatItOmits(t *testing.T) {
	var rs []Resource
	for i := range 120 {
		rs = append(rs, Resource{Kind: KindRoute, Name: fmt.Sprintf("r%d", i), Spec: Spec{"name": fmt.Sprintf("r%d", i), "cluster": "missing",
			"plugins": map[string]any{"auth": map[string]any{"public": true}}}})
	}
	if ps := Validate(rs, Validation{}); len(ps) != 101 || !strings.Contains(ps[100].Message, "more problems are not listed") {
		t.Errorf("%d problems, the last %v", len(ps), ps[len(ps)-1])
	}
}
