package app_test

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"syscall"
	"testing"
	"time"
)

func httptestServer(t *testing.T, h http.Handler) string {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s.URL
}

func sighup(t *testing.T) {
	t.Helper()
	if err := syscall.Kill(syscall.Getpid(), syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
}

// internalHost mirrors the host of the gateway's internal route.
func internalHost(route string) string {
	sum := sha256.Sum256([]byte(`[]interface {}{"` + route + `"}`))
	return "r" + hex.EncodeToString(sum[:8]) + ".quay.internal"
}
