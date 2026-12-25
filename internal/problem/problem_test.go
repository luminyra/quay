package problem

import "testing"

func TestAnswer(t *testing.T) {
	body := `{"title":"Conflict","status":409,"detail":"the draft changed","code":"ABORTED","details":[7,
		{"@type":"example.com/Other","n":1},` + string(ErrorInfo("DRAFT_CHANGED", map[string]string{"k": "v"})) + `]}`
	a, ok := Read([]byte(body))
	if !ok || a.Detail != "the draft changed" || a.Reason() != "DRAFT_CHANGED" {
		t.Errorf("%+v %v %q", a, ok, a.Reason())
	}
	var other struct{ N int }
	if !a.Decode("example.com/Other", &other) || a.Decode("example.com/None", &other) {
		t.Errorf("details: %+v", other)
	}
	for _, body := range []string{"", "upstream down", `{"error":"no"}`, `[]`} {
		if a, ok := Read([]byte(body)); ok || a.Reason() != "" {
			t.Errorf("%q is a problem: %+v", body, a)
		}
	}
	// A reason of somebody else's, such as a proxy in between, is not quay's.
	if a, _ := Read([]byte(`{"detail":"x","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"DRAFT_CHANGED","domain":"example.com"}]}`)); a.Reason() != "" {
		t.Error("took another domain's reason")
	}
}
