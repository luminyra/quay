package app_test

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"
)

func httptestServer(t *testing.T, h http.Handler) string {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s.URL
}

// sighup sends SIGHUP and waits until q has reloaded: a reload applies the
// configuration again even when it has not changed.
func sighup(t *testing.T, q *quay) {
	t.Helper()
	applied := func() int { return strings.Count(q.log.String(), "configuration applied") }
	before := applied()
	if err := syscall.Kill(syscall.Getpid(), syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return applied() > before })
}

// internalHost mirrors the host of the gateway's internal route.
func internalHost(route string) string {
	sum := sha256.Sum256([]byte(`[]interface {}{"` + route + `"}`))
	return "r" + hex.EncodeToString(sum[:8]) + ".quay.internal"
}
