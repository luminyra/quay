package app_test

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/luminyra/quay/internal/app"
	"github.com/luminyra/quay/internal/testbackend"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// Every kind of client meets the policy over real connections: HTTP/JSON on
// a transcoded route, gRPC, gRPC-Web and WebSocket.
func TestClientPolicy(t *testing.T) {
	a := backend(t, "a")
	sockets := httptestServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, buf, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = buf.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
		_ = buf.Flush()
		line, _ := buf.ReadString('\n')
		_, _ = buf.WriteString("echo " + line)
		_ = buf.Flush()
	}))
	config := base + clusters(a) + `
  - name: sockets
    endpoints: [{address: "` + strings.TrimPrefix(sockets, "http://") + `"}]
client_policies:
  - name: apps
    platforms:
      ios: {minimum: "2.3.0", recommended: "2.6.0", upgrade_url: "https://apps.example.com/ios"}
      web: {minimum: "7"}
routes:
  - name: sockets
    match: {prefix: /ws}
    cluster: sockets
    plugins: {auth: {public: true}, client_policy: apps}
  - name: api
    match: {prefix: /}
    cluster: echo
    timeout: 5s
    transcode: {services: [test.v1.Echo], grpc_web: true, grpc: true}
    plugins:
      auth: {public: true}
      client_policy: apps
      cors:
        allowed_origins: ["https://app.example.com"]
        allowed_methods: [GET, POST]
        allowed_headers: [content-type, x-client-platform, x-client-version]
        exposed_headers: [x-client-update-available, x-client-upgrade-url]
`
	q := start(t, config)
	ios := func(version string, more ...string) []string {
		return append([]string{"X-Client-Platform", "ios", "X-Client-Version", version}, more...)
	}

	// HTTP/JSON.
	res := q.get("/v1/echo/hi", ios("2.2.0", "Origin", "https://app.example.com")...)
	if res.status != http.StatusUpgradeRequired || res.header.Get("Upgrade") != "HTTP/1.1" ||
		res.header.Get("Access-Control-Allow-Origin") != "https://app.example.com" || !strings.Contains(res.body, `"minimumVersion":"2.3.0"`) {
		t.Errorf("outdated = %d %v %s", res.status, res.header, res.body)
	}
	res = q.get("/v1/echo/hi", ios("2.5.0", "Origin", "https://app.example.com")...)
	if res.status != 200 || res.header.Get("X-Client-Update-Available") != "2.6.0" || res.header.Get("X-Client-Upgrade-Url") != "https://apps.example.com/ios" ||
		!strings.Contains(strings.ToLower(res.header.Get("Access-Control-Expose-Headers")), "x-client-update-available") {
		t.Errorf("below the recommended = %d %v", res.status, res.header)
	}
	if res = q.get("/v1/echo/hi", ios("2.6.0")...); res.status != 200 || res.header.Get("X-Client-Update-Available") != "" {
		t.Errorf("current = %d %v", res.status, res.header)
	}
	res = do(t, client, "OPTIONS", q.url("/v1/echo"), "", "Origin", "https://app.example.com",
		"Access-Control-Request-Method", "POST", "Access-Control-Request-Headers", "content-type,x-client-platform,x-client-version")
	if res.status != http.StatusNoContent {
		t.Errorf("preflight = %d", res.status)
	}

	// gRPC.
	conn := dial(t, q.addrs["public"].String(), nil)
	_, _, err := say(t, conn, "hi", "x-client-platform", "ios", "x-client-version", "2.2.0")
	st := status.Convert(err)
	if st.Code() != codes.FailedPrecondition || len(st.Details()) != 1 {
		t.Fatalf("outdated gRPC = %v %v", err, st.Details())
	}
	if info, ok := st.Details()[0].(*errdetails.ErrorInfo); !ok || info.Reason != "CLIENT_OUTDATED" || info.Metadata["upgradeUrl"] != "https://apps.example.com/ios" {
		t.Errorf("details = %v", st.Details())
	}
	var header metadata.MD
	ctx, cancel := contextWithTimeout()
	defer cancel()
	ctx = metadata.AppendToOutgoingContext(ctx, "x-client-platform", "ios", "x-client-version", "2.5.0")
	if err := conn.Invoke(ctx, "/"+testbackend.Service+"/Say", testbackend.Request("hi"), testbackend.Message("Reply"), grpc.Header(&header)); err != nil ||
		strings.Join(header.Get("x-client-update-available"), ",") != "2.6.0" {
		t.Errorf("gRPC below the recommended = %v %v", err, header)
	}

	// gRPC-Web.
	res = do(t, client, "POST", q.url("/test.v1.Echo/Say"), webFrame(t, testbackend.Request("web")), ios("1", "Content-Type", "application/grpc-web+proto")...)
	if res.status != 200 || res.header.Get("Grpc-Status") != "9" || res.header.Get("Grpc-Status-Details-Bin") == "" || res.header.Get("Upgrade") != "" {
		t.Errorf("outdated gRPC-Web = %d %v", res.status, res.header)
	}

	// WebSocket, which names the client in the query.
	upgrade := func(version string) (*http.Response, net.Conn, *bufio.Reader) {
		t.Helper()
		conn, err := net.Dial("tcp", q.addrs["public"].String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		fmt.Fprintf(conn, "GET /ws?client_platform=web&client_version=%s HTTP/1.1\r\nHost: x\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n", version)
		br := bufio.NewReader(conn)
		up, err := http.ReadResponse(br, nil)
		if err != nil {
			t.Fatal(err)
		}
		return up, conn, br
	}
	if up, _, _ := upgrade("6.9"); up.StatusCode != http.StatusUpgradeRequired {
		t.Errorf("outdated WebSocket = %d", up.StatusCode)
	} else if body, _ := io.ReadAll(up.Body); !strings.Contains(string(body), "CLIENT_OUTDATED") || up.Header.Get("Connection") != "Upgrade" {
		t.Errorf("outdated WebSocket = %v %s", up.Header, body)
	}
	// On a connection about to close, too, Connection names Upgrade.
	raw, err := net.Dial("tcp", q.addrs["public"].String())
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	fmt.Fprint(raw, "GET /v1/echo/hi HTTP/1.1\r\nHost: x\r\nConnection: close\r\nX-Client-Platform: ios\r\nX-Client-Version: 1\r\n\r\n")
	if answer, err := io.ReadAll(raw); err != nil || !strings.Contains(string(answer), "\r\nConnection: close, Upgrade\r\n") {
		t.Errorf("closing connection = %q %v", answer, err)
	}
	up, socket, br := upgrade("7.0")
	if up.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("WebSocket = %d", up.StatusCode)
	}
	fmt.Fprint(socket, "ping\n")
	if line, err := br.ReadString('\n'); err != nil || line != "echo ping\n" {
		t.Errorf("echo = %q %v", line, err)
	}

	// Operators see the refusals, by platform and never by what was sent.
	metrics := q.admin("GET", "/metrics").body
	if !strings.Contains(metrics, "quay_client_refusals_total{") || !strings.Contains(metrics, `quay_client_platform="ios"`) || strings.Contains(metrics, "2.2.0") {
		t.Errorf("metrics:\n%s", metrics)
	}
	waitFor(t, func() bool { return strings.Contains(q.log.String(), `"client.refused":"outdated"`) })

	// A reload changes what is asked; one that is broken does not.
	if res := q.reload(strings.Replace(config, `minimum: "2.3.0"`, `minimum: "2.2"`, 1)); res.status != 200 {
		t.Fatal(res.status, res.body)
	}
	if res := q.get("/v1/echo/hi", ios("2.2.0")...); res.status != 200 {
		t.Errorf("after the minimum was lowered = %d", res.status)
	}
	if res := q.reload(strings.Replace(config, `minimum: "2.3.0"`, `minimum: "2.7"`, 1)); res.status != http.StatusUnprocessableEntity ||
		!strings.Contains(res.body, "client_policies[0].platforms.ios.recommended") {
		t.Errorf("a minimum above the recommended = %d %s", res.status, res.body)
	}
	if res := q.get("/v1/echo/hi", ios("2.2.0")...); res.status != 200 {
		t.Errorf("after a rejected reload = %d", res.status)
	}
}

// Client policies come with the routes from a control plane.
func TestClientPolicyFromControlPlane(t *testing.T) {
	backend := echoBackend(t)
	cp := newControlPlane(t)
	doc := func(minimum string) string {
		return "[[client_policies]]\nname = \"apps\"\nplatforms.ios.minimum = \"" + minimum + "\"\n\n" +
			strings.Replace(managedDoc(backend.URL, "/x"), "plugins = {", `plugins = {client_policy = "apps", `, 1)
	}
	cp.publish(doc("2"))
	file := nodeFile(cp.server.URL, filepath.Join(t.TempDir(), "revision.toml"))
	q := startTOML(t, file, map[string]string{"GREETING": "hello"})
	waitBody(t, q.url("/x"), "/x hello")
	ask := func() int { return q.get("/x", "X-Client-Platform", "ios", "X-Client-Version", "1.9").status }
	if got := ask(); got != http.StatusUpgradeRequired {
		t.Errorf("revision 1: %d", got)
	}
	cp.publish(doc("1.5"))
	cp.waitReport(revisionIs(2))
	if got := ask(); got != http.StatusOK {
		t.Errorf("revision 2: %d", got)
	}
	// The gateway's own file may then not have any.
	path := filepath.Join(t.TempDir(), "quay.toml")
	write(t, path, file+"\n[[client_policies]]\nname = \"x\"\n")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := app.Run(ctx, []string{"-config", path}, app.Options{Log: io.Discard, Lookup: env(nil)}); err == nil || !strings.Contains(err.Error(), "client_policies comes from the control plane") {
		t.Errorf("Run = %v", err)
	}
}
