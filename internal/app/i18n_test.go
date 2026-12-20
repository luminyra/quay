package app_test

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/luminyra/quay/internal/testbackend"
	"google.golang.org/grpc"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// said returns the parts of an HTTP error that a client reads.
func said(t *testing.T, res response) string {
	t.Helper()
	var p struct {
		Detail  string `json:"detail"`
		Details []struct {
			FieldViolations []struct {
				Field string `json:"field"`
			} `json:"fieldViolations"`
		} `json:"details"`
	}
	if err := json.Unmarshal([]byte(res.body), &p); err != nil {
		t.Fatalf("%d %q: %v", res.status, res.body, err)
	}
	out := strconv.Itoa(res.status) + " " + p.Detail
	for _, d := range p.Details {
		for _, v := range d.FieldViolations {
			out += " [field " + v.Field + "]"
		}
	}
	return out
}

func TestLocalizedErrors(t *testing.T) {
	a := backend(t, "a")
	c := newCredentials(t)
	slow := httptestServer(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(time.Second):
		}
	}))
	set, err := proto.Marshal(testbackend.DescriptorSet())
	if err != nil {
		t.Fatal(err)
	}
	descriptors := filepath.Join(t.TempDir(), "echo.binpb")
	write(t, descriptors, string(set))
	messages := t.TempDir()
	write(t, filepath.Join(messages, "zh-CN.yaml"), "field/count: 数量\n")

	config := base + c.config + clusters(a) + `
  - name: dead
    protocol: h2c
    endpoints:
      - address: 127.0.0.1:1
  - name: slow
    endpoints:
      - address: ` + strings.TrimPrefix(slow, "http://") + `
i18n:
  directory: ` + messages + `
routes:
  - name: private
    match: {prefix: /private}
    cluster: echo
    plugins: {auth: {providers: [jwt, keys], scopes: ["echo:read"]}}
  - name: limited
    match: {prefix: /limited}
    cluster: echo
    plugins: {auth: {public: true}, rate_limit: {global: {rate: 1, per: 1h, burst: 1}}}
  - name: narrow
    match: {prefix: /test.v1.Echo}
    cluster: echo
    timeout: 100ms
    plugins: {auth: {public: true}}
  - name: slow
    match: {prefix: /slow}
    cluster: slow
    timeout: 100ms
    plugins: {auth: {public: true}}
  - name: dead
    match: {prefix: /dead}
    cluster: dead
    plugins: {auth: {public: true}}
  - name: api
    match: {prefix: /v1}
    cluster: echo
    timeout: 100ms
    transcode: {services: [test.v1.Echo], descriptor_set: ` + descriptors + `, grpc_web: true}
    plugins:
      auth: {public: true}
      cors: {allowed_origins: ["https://app.example.com"], allowed_methods: [GET, POST], allowed_headers: [content-type]}
  - name: single
    match: {prefix: /grpc.health.v1.Health}
    cluster: echo
    stream_timeout: 1m
    plugins: {auth: {public: true}, max_concurrency: 1}
`
	q := start(t, config)
	conn := dial(t, q.addrs["public"].String(), nil)

	// Fill the rate limit.
	q.get("/limited/x")

	rows := func(lang string) map[string]string {
		h := func(more ...string) []string { return append([]string{"Accept-Language", lang}, more...) }
		out := map[string]string{}
		call := func(name, method, path, body string, header ...string) {
			res := do(t, client, method, q.url(path), body, h(header...)...)
			if res.header.Get("Vary") == "" || !strings.Contains(strings.Join(res.header.Values("Vary"), ","), "Accept-Language") {
				t.Errorf("%s: Vary %q", name, res.header.Values("Vary"))
			}
			out[name] = said(t, res)
		}
		call("unauthenticated", "GET", "/private", "")
		call("missing scope", "GET", "/private", "", "Authorization", "Bearer "+c.jwtOtherScope)
		call("rate limit", "GET", "/limited/x", "")
		call("no route", "GET", "/nowhere", "")
		call("upstream down", "GET", "/dead", "")
		call("upstream timeout", "GET", "/slow", "")
		call("cors", "OPTIONS", "/v1/echo", "", "Origin", "https://evil.example", "Access-Control-Request-Method", "POST")
		call("transcode: wrong type", "POST", "/v1/echo", `{"text":1}`, "Content-Type", "application/json")
		call("transcode: bad parameter", "GET", "/v1/count/abc", "")
		call("transcode: duplicate", "GET", "/v1/echo/x?"+url.Values{"count": {"1", "2"}}.Encode(), "")
		call("transcode: broken JSON", "POST", "/v1/echo", `{`, "Content-Type", "application/json")
		call("transcode: no binding", "GET", "/v1/none", "")
		call("transcode: backend error", "GET", "/v1/echo/fail", "")

		invoke := func(name, method string) {
			ctx, cancel := contextWithTimeout()
			defer cancel()
			ctx = metadata.AppendToOutgoingContext(ctx, "accept-language", lang)
			st := status.Convert(conn.Invoke(ctx, method, testbackend.Request("x"), testbackend.Message("Reply")))
			out[name] = st.Code().String() + " " + st.Message()
		}
		invoke("native: unauthenticated", "/private/x")
		invoke("native: rate limit", "/limited/x")
		invoke("native: no route", "/nowhere/x")
		invoke("native: upstream down", "/dead/x")
		web := func(name, path string, header ...string) {
			res := do(t, client, "POST", q.url(path), webFrame(t, testbackend.Request("x")),
				h(append(header, "Content-Type", "application/grpc-web")...)...)
			message, _ := url.PathUnescape(res.header.Get("Grpc-Message"))
			if message == "" {
				_, trailer, _ := strings.Cut(res.body, "grpc-message: ")
				trailer, _, _ = strings.Cut(trailer, "\r\n")
				message, _ = url.PathUnescape(trailer)
			}
			out[name] = message
		}
		web("gRPC: unauthenticated", "/private/x")
		web("gRPC: missing scope", "/private/x", "Authorization", "Bearer "+c.jwtOtherScope)
		web("gRPC: rate limit", "/limited/x")
		web("gRPC: no route", "/nowhere/x")
		web("gRPC: upstream down", "/dead/x")

		// The one slot of the health route is held by a watch.
		ctx, cancel := contextWithTimeout()
		defer cancel()
		watch := watchHealth(t, ctx, conn)
		call("concurrency cap", "GET", "/grpc.health.v1.Health/Check", "")
		web("gRPC: concurrency cap", "/grpc.health.v1.Health/Check")
		cancel()
		_, _ = watch.Recv()
		// The slot is free once a check goes through again.
		waitFor(t, func() bool {
			ctx, cancel := contextWithTimeout()
			defer cancel()
			_, err := healthpb.NewHealthClient(conn).Check(ctx, &healthpb.HealthCheckRequest{})
			return err == nil
		})
		return out
	}

	en, zh := rows("en"), rows("zh-CN")
	for name, want := range map[string][2]string{
		"unauthenticated":          {"401 authentication required", "401 需要身份认证"},
		"missing scope":            {"403 missing scope", "403 缺少所需的权限范围"},
		"rate limit":               {"429 Too many requests, try again later", "429 请求过于频繁，请稍后再试"},
		"concurrency cap":          {"503 The service is unavailable, try again later", "503 服务暂时不可用，请稍后再试"},
		"no route":                 {"404 no route matches the request", "404 没有匹配该请求的路由"},
		"upstream down":            {"502 could not connect to the upstream", "502 无法连接到上游服务"},
		"upstream timeout":         {"504 the upstream did not answer in time", "504 上游服务响应超时"},
		"cors":                     {"403 Permission denied", "403 没有权限执行此操作"},
		"transcode: wrong type":    {"400 text must be a string [field text]", "400 text 必须是字符串 [field text]"},
		"transcode: bad parameter": {"400 count must be a number [field count]", "400 数量必须是数字 [field count]"},
		"transcode: duplicate":     {"400 count is given more than once [field count]", "400 数量只能提供一次 [field count]"},
		"transcode: broken JSON":   {"400 the request body is not valid JSON", "400 请求体不是合法的 JSON"},
		"transcode: no binding":    {"404 Not found", "404 请求的资源不存在"},
		"transcode: backend error": {"503 The service is unavailable, try again later", "503 服务暂时不可用，请稍后再试"},
		"native: unauthenticated":  {"Unauthenticated authentication required", "Unauthenticated 需要身份认证"},
		"native: rate limit":       {"ResourceExhausted Too many requests, try again later", "ResourceExhausted 请求过于频繁，请稍后再试"},
		"native: no route":         {"Unimplemented no route matches the request", "Unimplemented 没有匹配该请求的路由"},
		"native: upstream down":    {"Unavailable could not connect to the upstream", "Unavailable 无法连接到上游服务"},
		"gRPC: unauthenticated":    {"authentication required", "需要身份认证"},
		"gRPC: missing scope":      {"missing scope", "缺少所需的权限范围"},
		"gRPC: rate limit":         {"Too many requests, try again later", "请求过于频繁，请稍后再试"},
		"gRPC: concurrency cap":    {"The service is unavailable, try again later", "服务暂时不可用，请稍后再试"},
		"gRPC: no route":           {"no route matches the request", "没有匹配该请求的路由"},
		"gRPC: upstream down":      {"could not connect to the upstream", "无法连接到上游服务"},
	} {
		t.Logf("%-26s | %s | %s", name, en[name], zh[name])
		if want[0] != "" && (en[name] != want[0] || zh[name] != want[1]) {
			t.Errorf("%s: %q, %q; want %q", name, en[name], zh[name], want)
		}
	}

	// What an upstream answers passes through untouched, with the client's
	// Accept-Language, which also reaches backends through a transcoder.
	_, headers, err := say(t, conn, "hi", "accept-language", "zh-CN")
	if err != nil || !strings.Contains(headers, "accept-language=zh-CN") {
		t.Error("native:", headers, err)
	}
	res := q.get("/v1/echo/hi", "Accept-Language", "zh-CN")
	if !strings.Contains(res.body, "accept-language=zh-CN") || len(res.header.Values("Vary")) > 1 ||
		strings.Contains(res.header.Get("Vary"), "Accept-Language") {
		t.Error("transcoded:", res.header, res.body)
	}
	_, _, err = say(t, conn, "fail", "accept-language", "zh-CN")
	if status.Convert(err).Message() != "asked to fail" {
		t.Error("the backend's status was rewritten:", err)
	}

	// The default language and the files reload; a broken file keeps the old.
	write(t, filepath.Join(messages, "zh-CN.yaml"), "lane/NO_ROUTE: 找不到路由\n")
	if res := q.admin("POST", "/reload"); res.status != http.StatusOK {
		t.Fatal(res.status, res.body)
	}
	if got := said(t, q.get("/nowhere", "Accept-Language", "zh-CN")); got != "404 找不到路由" {
		t.Error(got)
	}
	write(t, filepath.Join(messages, "zh-CN.yaml"), "lane/NO_ROUTE: [\n")
	if res := q.admin("POST", "/reload"); res.status != http.StatusUnprocessableEntity {
		t.Fatal(res.status, res.body)
	}
	if got := said(t, q.get("/nowhere", "Accept-Language", "zh-CN")); got != "404 找不到路由" {
		t.Error(got)
	}
	if err := os.Remove(filepath.Join(messages, "zh-CN.yaml")); err != nil {
		t.Fatal(err)
	}
	if res := q.reload(strings.Replace(config, "i18n:\n", "i18n:\n  default_language: zh-CN\n", 1)); res.status != http.StatusOK {
		t.Fatal(res.status, res.body)
	}
	if got := said(t, q.get("/nowhere")); got != "404 没有匹配该请求的路由" {
		t.Error("default language:", got)
	}
	for _, bad := range []string{"default_language: fr", "default_language: \"!\""} {
		if res := q.reload(strings.Replace(config, "i18n:\n", "i18n:\n  "+bad+"\n", 1)); res.status != http.StatusUnprocessableEntity {
			t.Error(bad, res.status, res.body)
		}
	}
	if res := q.reload(strings.Replace(config, messages, messages+"/absent", 1)); res.status != http.StatusUnprocessableEntity {
		t.Error("absent directory", res.status, res.body)
	}
}

func contextWithTimeout() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 5*time.Second)
}

// watchHealth starts a stream and waits for its first message.
func watchHealth(t *testing.T, ctx context.Context, conn *grpc.ClientConn) healthpb.Health_WatchClient {
	t.Helper()
	watch, err := healthpb.NewHealthClient(conn).Watch(ctx, &healthpb.HealthCheckRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := watch.Recv(); err != nil {
		t.Fatal(err)
	}
	return watch
}
