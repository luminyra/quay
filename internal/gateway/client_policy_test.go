package gateway_test

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/luminyra/obs/telemetry"
	"github.com/luminyra/quay/internal/gateway"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/protobuf/proto"
)

const clientPolicies = `
client_policies:
  - name: lenient
    platforms:
      ios: {minimum: "2.3", recommended: "2.6", upgrade_url: "https://apps.example.com/ios"}
      android: {minimum: "2.4.0-beta.2"}
      web: {minimum: "0", recommended: "7"}
  - name: strict
    unversioned: refuse
    unknown_platform: refuse
    upgrade_url: https://example.com/get
    platform_header: x-app
    version_header: x-app-build
    platform_query: app
    version_query: v
    platforms:
      ios: {minimum: "2.3", recommended: "2.6"}
      web: {minimum: "5"}
`

// problem is what a client reads of a refusal.
type problem struct {
	Type, Title, Detail, Code string
	Status                    int
	Details                   []struct {
		Type     string `json:"@type"`
		Reason   string
		Domain   string
		Metadata map[string]string
	}
}

func problemOf(t *testing.T, w *httptest.ResponseRecorder) problem {
	t.Helper()
	var p problem
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil || len(p.Details) != 1 {
		t.Fatalf("%d %s: %v", w.Code, w.Body, err)
	}
	return p
}

func TestClientPolicy(t *testing.T) {
	addr, calls := counting(t)
	g := apply(t, gateway.Options{}, clientPolicies+`
clusters: [{name: web, endpoints: [{address: "`+addr+`"}]}]
routes:
  - name: lenient
    match: {prefix: /lenient}
    cluster: web
    plugins: {auth: {public: true}, client_policy: lenient}
  - name: strict
    match: {prefix: /strict}
    cluster: web
    plugins: {auth: {public: true}, client_policy: strict}
  - name: open
    match: {prefix: /open}
    cluster: web
    plugins: {auth: {public: true}}
`)
	const passes, updates = "", "update"
	for name, c := range map[string]struct {
		target string
		header []string
		want   string // passes, updates or the reason
	}{
		"below the minimum":           {"/lenient", []string{"X-Client-Platform", "ios", "X-Client-Version", "2.2.9"}, "CLIENT_OUTDATED"},
		"platform in another case":    {"/lenient", []string{"X-Client-Platform", "iOS", "X-Client-Version", "2.2.9"}, "CLIENT_OUTDATED"},
		"prerelease of the minimum":   {"/lenient", []string{"X-Client-Platform", "ios", "X-Client-Version", "2.3.0-rc.1"}, "CLIENT_OUTDATED"},
		"build number":                {"/lenient", []string{"X-Client-Platform", "ios", "X-Client-Version", "2.2.9 (99999)"}, "CLIENT_OUTDATED"},
		"the minimum":                 {"/lenient", []string{"X-Client-Platform", "ios", "X-Client-Version", "2.3.0.17"}, updates},
		"below the recommended":       {"/lenient", []string{"X-Client-Platform", "ios", "X-Client-Version", "2.5.99"}, updates},
		"the recommended":             {"/lenient", []string{"X-Client-Platform", "ios", "X-Client-Version", "2.6"}, passes},
		"newer":                       {"/lenient", []string{"X-Client-Platform", "ios", "X-Client-Version", "10.0"}, passes},
		"minimum prerelease":          {"/lenient", []string{"X-Client-Platform", "android", "X-Client-Version", "2.4.0-beta.2"}, passes},
		"earlier prerelease":          {"/lenient", []string{"X-Client-Platform", "android", "X-Client-Version", "2.4.0-beta.1"}, "CLIENT_OUTDATED"},
		"nothing named":               {"/lenient", nil, passes},
		"no platform":                 {"/lenient", []string{"X-Client-Version", "1.0"}, passes},
		"no version":                  {"/lenient", []string{"X-Client-Platform", "ios"}, passes},
		"unreadable version":          {"/lenient", []string{"X-Client-Platform", "ios", "X-Client-Version", "one"}, passes},
		"unknown platform":            {"/lenient", []string{"X-Client-Platform", "tv", "X-Client-Version", "0.1"}, passes},
		"a query is not enough":       {"/lenient?client_platform=ios&client_version=1", nil, passes},
		"event stream":                {"/lenient?client_platform=ios&client_version=1", []string{"Accept", "text/event-stream"}, "CLIENT_OUTDATED"},
		"WebSocket":                   {"/lenient?client_platform=ios&client_version=1", []string{"Connection", "Upgrade", "Upgrade", "websocket"}, "CLIENT_OUTDATED"},
		"headers before the query":    {"/lenient?client_platform=ios&client_version=1", []string{"Accept", "text/event-stream", "X-Client-Platform", "ios", "X-Client-Version", "3"}, passes},
		"strict: nothing named":       {"/strict", nil, "CLIENT_VERSION_REQUIRED"},
		"strict: default headers":     {"/strict", []string{"X-Client-Platform", "ios", "X-Client-Version", "3"}, "CLIENT_VERSION_REQUIRED"},
		"strict: no version":          {"/strict", []string{"X-App", "ios"}, "CLIENT_VERSION_REQUIRED"},
		"strict: unreadable version":  {"/strict", []string{"X-App", "ios", "X-App-Build", "2.x"}, "CLIENT_VERSION_REQUIRED"},
		"strict: unknown platform":    {"/strict", []string{"X-App", "tv", "X-App-Build", "9"}, "CLIENT_PLATFORM_UNSUPPORTED"},
		"strict: below the minimum":   {"/strict", []string{"X-App", "web", "X-App-Build", "4"}, "CLIENT_OUTDATED"},
		"strict: named by the query":  {"/strict?app=web&v=5", []string{"Accept", "text/event-stream"}, passes},
		"strict: own names, outdated": {"/strict?app=web&v=4", []string{"Accept", "text/event-stream"}, "CLIENT_OUTDATED"},
		"strict: preflight":           {"/strict", []string{"method", "OPTIONS", "Origin", "https://a.test", "Access-Control-Request-Method", "PUT"}, passes},
		"strict: plain OPTIONS":       {"/strict", []string{"method", "OPTIONS"}, "CLIENT_VERSION_REQUIRED"},
		"without the plugin":          {"/open", []string{"X-Client-Platform", "ios", "X-Client-Version", "0.1"}, passes},
	} {
		t.Run(name, func(t *testing.T) {
			method, header := "GET", c.header
			if len(header) > 0 && header[0] == "method" {
				method, header = header[1], header[2:]
			}
			before := calls.Load()
			w := serve(g, method, c.target, header...)
			update := w.Header().Get("X-Client-Update-Available")
			if c.want == passes || c.want == updates {
				if w.Code != http.StatusOK || calls.Load() != before+1 || (update != "") != (c.want == updates) {
					t.Fatalf("%d %v %s", w.Code, w.Header(), w.Body)
				}
				if c.want == updates && (update != "2.6" || w.Header().Get("X-Client-Upgrade-Url") != "https://apps.example.com/ios") {
					t.Errorf("header = %v", w.Header())
				}
				return
			}
			if w.Code != http.StatusUpgradeRequired || calls.Load() != before {
				t.Fatalf("%d %s, %d calls", w.Code, w.Body, calls.Load()-before)
			}
			p := problemOf(t, w)
			if p.Status != 426 || p.Code != "FAILED_PRECONDITION" || p.Details[0].Reason != c.want || p.Details[0].Domain != "quay.luminyra.dev" ||
				p.Type != "https://quay.luminyra.dev/problems/"+strings.ReplaceAll(strings.ToLower(c.want), "_", "-") {
				t.Errorf("problem = %+v", p)
			}
			if h := w.Header(); h.Get("Content-Type") != "application/problem+json" || h.Get("Upgrade") != "HTTP/1.1" || h.Get("Connection") != "Upgrade" || update != "" {
				t.Errorf("header = %v", h)
			}
		})
	}

	// What a refusal says, by its platform, and in the client's language.
	p := problemOf(t, serve(g, "GET", "/lenient", "X-Client-Platform", "ios", "X-Client-Version", "1", "Accept-Language", "zh-CN"))
	want := map[string]string{"platform": "ios", "minimumVersion": "2.3", "recommendedVersion": "2.6", "upgradeUrl": "https://apps.example.com/ios"}
	if got := p.Details[0].Metadata; !equalMaps(got, want) || p.Detail != "当前版本已停止支持，请更新后继续使用" {
		t.Errorf("problem = %+v", p)
	}
	p = problemOf(t, serve(g, "GET", "/strict", "X-App", "<script>"))
	if got := p.Details[0].Metadata; !equalMaps(got, map[string]string{"upgradeUrl": "https://example.com/get"}) {
		t.Errorf("unknown platform: %v", got)
	}
	p = problemOf(t, serve(g, "GET", "/strict", "X-App", "web", "X-App-Build", "4"))
	if got := p.Details[0].Metadata; !equalMaps(got, map[string]string{"platform": "web", "minimumVersion": "5", "upgradeUrl": "https://example.com/get"}) {
		t.Errorf("the policy's upgrade URL: %v", got)
	}

	// HTTP/2 forbids the Upgrade header.
	r := httptest.NewRequest("GET", "/strict", nil)
	r.ProtoMajor, r.ProtoMinor = 2, 0
	w := httptest.NewRecorder()
	g.ServeHTTP(w, r)
	if w.Code != http.StatusUpgradeRequired || w.Header().Get("Upgrade") != "" || w.Header().Get("Connection") != "" {
		t.Errorf("HTTP/2: %d %v", w.Code, w.Header())
	}
}

func equalMaps(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// gRPC and gRPC-Web callers get a status with the same details.
func TestClientPolicyGRPC(t *testing.T) {
	addr, calls := counting(t)
	g := apply(t, gateway.Options{}, clientPolicies+`
clusters: [{name: web, endpoints: [{address: "`+addr+`"}]}]
routes: [{name: r, cluster: web, plugins: {auth: {public: true}, client_policy: lenient}}]
`)
	for _, ct := range []string{"application/grpc", "application/grpc-web+proto"} {
		w := serve(g, "POST", "/a.B/C", "Content-Type", ct, "X-Client-Platform", "ios", "X-Client-Version", "2.0", "Accept-Language", "zh")
		h := w.Header()
		message, _ := url.PathUnescape(h.Get("Grpc-Message"))
		if w.Code != 200 || h.Get("Grpc-Status") != "9" || h.Get("Content-Type") != ct || message != "当前版本已停止支持，请更新后继续使用" ||
			h.Get("Upgrade") != "" || w.Body.Len() != 0 {
			t.Errorf("%s: %d %v %q", ct, w.Code, h, w.Body)
		}
		data, err := base64.RawStdEncoding.DecodeString(h.Get("Grpc-Status-Details-Bin"))
		if err != nil {
			t.Fatal(err)
		}
		var st statuspb.Status
		var info errdetails.ErrorInfo
		if err := proto.Unmarshal(data, &st); err != nil || st.Code != 9 || st.Message != message || len(st.Details) != 1 {
			t.Fatalf("%s: status = %v, %v", ct, &st, err)
		}
		if err := st.Details[0].UnmarshalTo(&info); err != nil || info.Reason != "CLIENT_OUTDATED" || info.Domain != "quay.luminyra.dev" ||
			info.Metadata["minimumVersion"] != "2.3" || info.Metadata["recommendedVersion"] != "2.6" || info.Metadata["upgradeUrl"] != "https://apps.example.com/ios" {
			t.Errorf("%s: details = %v, %v", ct, &info, err)
		}
	}
	if calls.Load() != 0 {
		t.Error("a refused call reached the backend")
	}
	// Other rejections keep their codes, without details.
	if w := serve(g, "POST", "/a.B/C", "Content-Type", "application/grpc-web"); w.Header().Get("Grpc-Status-Details-Bin") != "" {
		t.Errorf("header = %v", w.Header())
	}
}

// The policy comes after CORS, and before limits and authentication.
func TestClientPolicyOrder(t *testing.T) {
	addr, _ := counting(t)
	g := apply(t, gateway.Options{}, clientPolicies+`
auth: {providers: [{name: keys, api_key: {prefix: k, keys: [{id: a, sha256: "`+strings.Repeat("a", 64)+`", subject: s}]}}]}
clusters: [{name: web, endpoints: [{address: "`+addr+`"}]}]
routes:
  - name: r
    cluster: web
    plugins:
      auth: {providers: [keys]}
      client_policy: strict
      rate_limit: {global: {rate: 1, per: 1h, burst: 1}}
      cors:
        allowed_origins: ["https://a.test"]
        allowed_headers: [X-App, X-App-Build]
        exposed_headers: [X-Client-Update-Available]
`)
	w := serve(g, "OPTIONS", "/", "Origin", "https://a.test", "Access-Control-Request-Method", "GET", "Access-Control-Request-Headers", "x-app,x-app-build")
	if w.Code != http.StatusNoContent || w.Header().Get("Access-Control-Allow-Headers") != "x-app,x-app-build" {
		t.Errorf("preflight = %d %v", w.Code, w.Header())
	}
	for range 3 { // which take nothing from the limit
		w = serve(g, "GET", "/", "Origin", "https://a.test", "X-App", "web", "X-App-Build", "1")
		if w.Code != http.StatusUpgradeRequired || w.Header().Get("Access-Control-Allow-Origin") != "https://a.test" {
			t.Errorf("outdated = %d %v", w.Code, w.Header())
		}
	}
	vary := strings.Join(w.Header().Values("Vary"), ", ")
	for _, name := range []string{"Origin", "X-App", "X-App-Build", "Accept-Language"} {
		if !strings.Contains(vary, name) {
			t.Errorf("Vary %q lacks %s", vary, name)
		}
	}
	if w := serve(g, "GET", "/", "X-App", "web", "X-App-Build", "5"); w.Code != http.StatusUnauthorized {
		t.Errorf("a current client without credentials = %d", w.Code)
	}
}

// The response cache keeps neither a refusal nor the news of an update.
func TestClientPolicyCache(t *testing.T) {
	addr, calls := counting(t)
	g := apply(t, gateway.Options{}, clientPolicies+`
clusters: [{name: web, endpoints: [{address: "`+addr+`"}]}]
routes:
  - name: r
    cluster: web
    plugins:
      auth: {public: true}
      client_policy: lenient
      cache: {ttl: 1m}
      cors: {allowed_origins: ["https://a.test"]}
`)
	get := func(target, version string) *httptest.ResponseRecorder {
		return serve(g, "GET", target, "X-Client-Platform", "ios", "X-Client-Version", version)
	}
	const target = "/x?Cache-Control=public"
	if w := get(target, "1"); w.Code != http.StatusUpgradeRequired {
		t.Fatal(w.Code)
	}
	// The first answer that is stored went to a client with an update to get.
	if w := get(target, "2.5"); w.Code != 200 || w.Header().Get("X-Client-Update-Available") != "2.6" || w.Header().Get("X-Quay-Cache") != "" {
		t.Fatalf("%d %v", w.Code, w.Header())
	}
	for version, update := range map[string]string{"2.6": "", "2.5": "2.6", "3": ""} {
		w := get(target, version)
		h := w.Header()
		if w.Code != 200 || h.Get("X-Quay-Cache") != "hit" || h.Get("X-Client-Update-Available") != update || len(h.Values("X-Client-Update-Available")) > 1 {
			t.Errorf("%s: %d %v", version, w.Code, h)
		}
		if vary := strings.Join(h.Values("Vary"), ", "); vary != "Origin, X-Client-Platform, X-Client-Version" {
			t.Errorf("%s: Vary %q", version, vary)
		}
	}
	if w := get(target, "1"); w.Code != http.StatusUpgradeRequired {
		t.Errorf("an outdated client was answered from the cache: %d", w.Code)
	}
	if calls.Load() != 1 {
		t.Errorf("%d calls reached the backend", calls.Load())
	}
	// A backend that answers by version itself is not cached under a key that
	// lacks it.
	const varies = "/y?Cache-Control=public&Vary=X-Client-Version"
	if a, b := get(varies, "2.6").Body.String(), get(varies, "2.7").Body.String(); a == b {
		t.Error("two versions share an answer that varies on them")
	}
}

// Refusals are counted by the platforms of the configuration alone, and a
// reload changes the policy.
func TestClientPolicyMetricsAndReload(t *testing.T) {
	addr, _ := counting(t)
	reader := sdkmetric.NewManualReader()
	ins := telemetry.New(telemetry.WithMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))))
	doc := clientPolicies + `
clusters: [{name: web, endpoints: [{address: "` + addr + `"}]}]
routes: [{name: r, cluster: web, plugins: {auth: {public: true}, client_policy: strict}}]
`
	g := apply(t, gateway.Options{Telemetry: ins}, doc)
	serve(g, "GET", "/")
	for i := range 20 {
		serve(g, "GET", "/", "X-App", "tv-"+strconv.Itoa(i), "X-App-Build", "1."+strconv.Itoa(i))
		serve(g, "GET", "/", "X-App", "web", "X-App-Build", "4."+strconv.Itoa(i))
	}
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &rm); err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name == "quay.client.refusals" {
				for _, p := range m.Data.(metricdata.Sum[int64]).DataPoints {
					got[p.Attributes.Encoded(attribute.DefaultEncoder())] = p.Value
				}
			}
		}
	}
	want := map[string]int64{
		"http.route=r,quay.client.platform=none,quay.client.refusal=unversioned":         1,
		"http.route=r,quay.client.platform=unknown,quay.client.refusal=unknown_platform": 20,
		"http.route=r,quay.client.platform=web,quay.client.refusal=outdated":             20,
	}
	if len(got) != len(want) {
		t.Errorf("counts = %v", got)
	}
	for k, n := range want {
		if got[k] != n {
			t.Errorf("%s = %d, want %d", k, got[k], n)
		}
	}

	if err := g.Apply(decode(t, strings.Replace(doc, `web: {minimum: "5"}`, `web: {minimum: "4"}`, 1))); err != nil {
		t.Fatal(err)
	}
	if w := serve(g, "GET", "/", "X-App", "web", "X-App-Build", "4.1"); w.Code != 200 {
		t.Errorf("after the minimum was lowered: %d", w.Code)
	}
}
