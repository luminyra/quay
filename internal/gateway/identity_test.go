package gateway

import (
	"net/http"
	"testing"

	"github.com/luminyra/seal/pass"
)

func TestSignSubjectlessMTLS(t *testing.T) {
	signer, err := pass.NewSigner(pass.SignerConfig{Secret: make([]byte, 32)})
	if err != nil {
		t.Fatal(err)
	}
	w := identityWriter{signer: signer}
	h := make(http.Header)
	if err := w.write(h, pass.Identity{AuthMethod: "mtls", ClientIP: "192.0.2.1"}); err != nil || h.Get(pass.HeaderSignature) == "" {
		t.Fatal(h, err)
	}
}

func TestIdentityRejectsControlCharacters(t *testing.T) {
	var w identityWriter
	for _, id := range []pass.Identity{
		{Subject: "alice\nInjected: yes"},
		{Subject: "alice", Roles: []string{"admin\x7f"}},
		{Subject: "ålice"},
	} {
		h := http.Header{pass.HeaderSubject: {"stale"}}
		if err := w.write(h, id); err != errNotASCII || h.Get(pass.HeaderSubject) != "" {
			t.Errorf("write(%q) = %v, headers %v", id.Subject, err, h)
		}
	}
	h := make(http.Header)
	if err := w.write(h, pass.Identity{Subject: "alice ~"}); err != nil || h.Get(pass.HeaderSubject) != "alice ~" {
		t.Errorf("printable identity: %v %v", err, h)
	}
}
