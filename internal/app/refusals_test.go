package app

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/luminyra/sl"
)

func TestRefusals(t *testing.T) {
	var out bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: slog.LevelDebug}))
	now := time.Unix(1e9, 0)
	l := newRefusals(2, logger)
	l.now = func() time.Time { return now }
	status := 0
	h := sl.HTTPMiddleware(logger, sl.HTTPConfig{Level: l.level})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
	ask := func(code, times int) (lines int) {
		t.Helper()
		out.Reset()
		for status = code; times > 0; times-- {
			h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))
		}
		return strings.Count(out.String(), "http request")
	}
	if n := ask(401, 1000); n != 20 || strings.Count(out.String(), "left out") != 1 {
		t.Errorf("%d lines at first\n%s", n, out.String())
	}
	if a, b, c := ask(200, 100), ask(500, 100), ask(503, 100); a != 100 || b != 100 || c != 0 {
		t.Errorf("200, 500 and 503: %d %d %d lines", a, b, c)
	}
	now = now.Add(3 * time.Second)
	if n := ask(429, 100); n != 6 || strings.Contains(out.String(), "left out") {
		t.Errorf("%d lines after 3 seconds", n)
	}
	now = now.Add(time.Minute)
	// Of the first 1000, 980 less the one that was told of, 100 of 503, and 94.
	if n := ask(404, 21); n != 20 || !strings.Contains(out.String(), "count=1173") {
		t.Errorf("%d lines after a minute\n%s", n, out.String())
	}
	l.rate = 0
	if n := ask(404, 100); n != 100 {
		t.Errorf("%d lines without a limit", n)
	}
}
