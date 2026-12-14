package gateway_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/luminyra/quay/internal/gateway"
	"github.com/luminyra/quay/internal/testbackend"
)

// BenchmarkTranscode runs a unary HTTP/JSON request through the gateway to a
// local gRPC backend.
func BenchmarkTranscode(b *testing.B) {
	backend, err := testbackend.Start("bench")
	if err != nil {
		b.Fatal(err)
	}
	defer backend.Close()
	g := gateway.New(gateway.Options{Logger: quiet()})
	defer g.Close()
	err = g.Apply(decode(b, `
clusters: [{name: echo, protocol: h2c, endpoints: [{address: "`+backend.Address+`"}]}]
routes:
  - name: echo
    match: {prefix: /v1}
    cluster: echo
    transcode: {services: [test.v1.Echo]}
    plugins: {auth: {public: true}}
`))
	if err != nil {
		b.Fatal(err)
	}
	ctx := g.Context(context.Background())
	for _, c := range []struct {
		name     string
		parallel int
	}{{"serial", 0}, {"parallel", 8}} {
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			one := func() {
				w := httptest.NewRecorder()
				g.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", "/v1/echo/x", nil))
				if w.Code != 200 {
					b.Error(w.Code, w.Body)
				}
			}
			if c.parallel == 0 {
				for b.Loop() {
					one()
				}
				return
			}
			b.SetParallelism(c.parallel)
			b.RunParallel(func(pb *testing.PB) {
				for pb.Next() {
					one()
				}
			})
		})
	}
}
