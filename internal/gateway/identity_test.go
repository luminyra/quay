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
