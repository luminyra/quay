package control

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDecodeRejectsTrailingData(t *testing.T) {
	for body, ok := range map[string]bool{
		`{"node":"gw-1"}`:          true,
		"{\"node\":\"gw-1\"}\n \t": true,
		`{"node":"gw-1"} junk`:     false,
		`{"node":"gw-1"}{}`:        false,
		`{"node":"gw-1"}]`:         false,
	} {
		var v NodeReport
		err := decode(httptest.NewRequest("POST", "/", strings.NewReader(body)), &v)
		if (err == nil) != ok {
			t.Errorf("decode(%q) = %v", body, err)
		}
	}
}
