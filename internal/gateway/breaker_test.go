package gateway

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestStatusWriterFailed(t *testing.T) {
	for name, c := range map[string]struct {
		serve func(w http.ResponseWriter)
		want  bool
	}{
		"ok":     {func(w http.ResponseWriter) { _, _ = w.Write([]byte("x")) }, false},
		"501":    {func(w http.ResponseWriter) { w.WriteHeader(501) }, false},
		"504":    {func(w http.ResponseWriter) { w.WriteHeader(504) }, true},
		"hint":   {func(w http.ResponseWriter) { w.WriteHeader(103); w.WriteHeader(503) }, true},
		"status": {func(w http.ResponseWriter) { w.Header().Set("Grpc-Status", "14") }, true},
		"caller": {func(w http.ResponseWriter) { w.Header().Set("Grpc-Status", "5") }, false},
		"trailer": {func(w http.ResponseWriter) {
			w.WriteHeader(200)
			w.Header().Set(http.TrailerPrefix+"Grpc-Status", "13")
		}, true},
	} {
		w := &statusWriter{ResponseWriter: httptest.NewRecorder()}
		c.serve(w)
		if got := w.failed(); got != c.want {
			t.Errorf("%s: failed = %v", name, got)
		}
	}
}
