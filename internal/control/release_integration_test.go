//go:build integration

package control

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/luminyra/quay/internal/problem"
)

// A database that was restored to an earlier state hands out numbers that
// gateways have seen already. They keep what they run until an operator
// begins a new history.
func TestNewHistory(t *testing.T) {
	h := newHarness(t, nil)
	h.want(h.call(RoleEditor, http.MethodPost, "/v1/draft/import", imported), http.StatusOK)
	h.want(h.call(RolePublisher, http.MethodPost, "/v1/revisions", map[string]string{"message": "First"}), http.StatusCreated)
	r := h.want(h.call(RoleNode, http.MethodGet, "/v1/node/config?node=gw-1&revision=0&epoch=0", nil), http.StatusOK)
	epoch := r.header.Get("Quay-Epoch")
	if epoch == "" || epoch == "0" {
		t.Fatalf("epoch = %q", epoch)
	}
	h.want(h.call(RoleNode, http.MethodPost, "/v1/node/report?epoch="+epoch, map[string]any{"node": "gw-1", "revision": 1}), http.StatusNoContent)
	state := func() NodeState {
		t.Helper()
		var nodes struct {
			Items []NodeView `json:"items"`
		}
		h.want(h.call(RoleViewer, http.MethodGet, "/v1/nodes", nil), http.StatusOK).json(t, &nodes)
		return nodes.Items[0].State
	}
	if got := state(); got != NodeCurrent {
		t.Errorf("state = %s", got)
	}

	// The gateway ran revision 4 before the restore. Neither it nor one from
	// before epochs goes back.
	ahead := "/v1/node/config?node=gw-1&revision=4&wait=50ms"
	h.want(h.call(RoleNode, http.MethodGet, ahead+"&epoch="+epoch, nil), http.StatusNotModified)
	h.want(h.call(RoleNode, http.MethodGet, ahead, nil), http.StatusNotModified)
	h.want(h.call(RoleNode, http.MethodGet, ahead+"&epoch=x", nil), http.StatusBadRequest)

	h.want(h.call(RoleEditor, http.MethodPost, "/v1/history", map[string]string{}), http.StatusForbidden)
	got := make(chan result, 2)
	for _, path := range []string{ahead + "&epoch=" + epoch, ahead} { // both wait
		path = strings.Replace(path, "wait=50ms", "wait=2s", 1)
		go func() { got <- h.call(RoleNode, http.MethodGet, path, nil) }()
	}
	time.Sleep(200 * time.Millisecond)
	var out bytes.Buffer
	cli := CLI{Stdout: &out, Stderr: io.Discard, Lookup: func(k string) (string, bool) {
		return map[string]string{"QUAY_CTL_URL": h.http.URL, "QUAY_CTL_KEY": h.keys[RolePublisher]}[k], true
	}}
	if err := cli.Run(t.Context(), []string{"new-history", "-m", "restored"}); err != nil || !strings.Contains(out.String(), "take revision 1") {
		t.Fatalf("new-history = %v: %s", err, out.String())
	}
	for range 2 {
		r := h.want(<-got, http.StatusOK)
		if r.header.Get("Quay-Revision") != "1" || r.header.Get("Quay-Epoch") <= epoch {
			t.Errorf("headers = %v, want revision 1 of a later epoch than %s", r.header, epoch)
		}
	}
	if got := state(); got != NodeBehind {
		t.Errorf("state in the epoch before = %s", got)
	}
	var audit struct {
		Items []Entry `json:"items"`
	}
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/audit?action=new_history", nil), http.StatusOK).json(t, &audit)
	if len(audit.Items) != 1 || audit.Items[0].Actor != "key:publisher" || audit.Items[0].Detail["message"] != "restored" {
		t.Errorf("audit = %+v", audit)
	}
}

// Going back to a revision does not bring back the keys revoked since.
func TestRollbackKeepsRevocations(t *testing.T) {
	h := newHarness(t, nil)
	key := func(id string) string {
		return fmt.Sprintf(`{ id = %q, sha256 = "%064s", subject = "%s-client" }`, id, strings.ToLower(fmt.Sprintf("%x", id)), id)
	}
	publish := func(timeout string, keys ...string) {
		t.Helper()
		doc := strings.Replace(imported, imported[strings.Index(imported, "api_key.keys"):strings.Index(imported, "\n\n")], "api_key.keys = ["+strings.Join(keys, ", ")+"]", 1)
		h.want(h.call(RoleEditor, http.MethodPost, "/v1/draft/import", strings.Replace(doc, "5s", timeout, 1)), http.StatusOK)
		h.want(h.call(RolePublisher, http.MethodPost, "/v1/revisions", map[string]string{"message": timeout}), http.StatusCreated)
	}
	document := func() string {
		t.Helper()
		return string(h.want(h.call(RoleNode, http.MethodGet, "/v1/node/config?node=gw-1&revision=0", nil), http.StatusOK).body)
	}
	publish("1s", key("good"), key("leaked"))
	publish("2s", key("good"))
	publish("3s", key("good"))

	var rev Revision
	h.want(h.call(RolePublisher, http.MethodPost, "/v1/revisions/1/rollback", map[string]any{}), http.StatusCreated).json(t, &rev)
	if len(rev.KeptOut) != 1 || rev.KeptOut[0] != (Credential{Provider: "keys", Type: "api_key", ID: "leaked", Subject: "leaked-client"}) {
		t.Errorf("kept out %+v", rev.KeptOut)
	}
	if doc := document(); !strings.Contains(doc, `"1s"`) || !strings.Contains(doc, "good") || strings.Contains(doc, "leaked") {
		t.Errorf("published %s", doc)
	}
	var draft DraftView
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/draft", nil), http.StatusOK).json(t, &draft)
	if len(draft.Changes) != 0 {
		t.Errorf("the draft differs: %+v", draft.Changes)
	}
	var audit struct {
		Items []Entry `json:"items"`
	}
	h.want(h.call(RoleViewer, http.MethodGet, "/v1/audit?action=rollback", nil), http.StatusOK).json(t, &audit)
	if len(audit.Items) != 1 || !strings.Contains(fmt.Sprint(audit.Items[0].Detail["kept_out"]), "leaked") {
		t.Errorf("audit = %+v", audit.Items)
	}

	// The same revision again, from its cleaned self, changes nothing.
	r := h.call(RolePublisher, http.MethodPost, "/v1/revisions/1/rollback", map[string]any{})
	if p, _ := problem.Read(r.body); r.status != http.StatusConflict || p.Reason() != "NO_CHANGES" {
		t.Errorf("rollback to the same = %d %s", r.status, r.body)
	}
	// A rollback without revocations publishes the document to the byte, and
	// the command says what was kept out.
	h.want(h.call(RolePublisher, http.MethodPost, "/v1/revisions/2/rollback", map[string]any{}), http.StatusCreated)
	second := string(h.want(h.call(RoleViewer, http.MethodGet, "/v1/export?revision=2", nil), http.StatusOK).body)
	if document() != second {
		t.Errorf("published %s, want %s", document(), second)
	}
	var out bytes.Buffer
	cli := CLI{Stdout: &out, Stderr: io.Discard, Lookup: func(k string) (string, bool) {
		return map[string]string{"QUAY_CTL_URL": h.http.URL, "QUAY_CTL_KEY": h.keys[RolePublisher]}[k], true
	}}
	if err := cli.Run(t.Context(), []string{"rollback", "1"}); err != nil || !strings.Contains(out.String(), "kept out: api_key key leaked of provider keys (leaked-client)") {
		t.Errorf("rollback = %v: %s", err, out.String())
	}

	// A provider whose keys were all revoked stays, with keys that have ended.
	publish("4s", key("other"))
	h.want(h.call(RolePublisher, http.MethodPost, "/v1/revisions/3/rollback", map[string]any{}), http.StatusCreated).json(t, &rev)
	if doc := document(); len(rev.KeptOut) != 1 || !strings.Contains(doc, "1970-01-01T00:00:00Z") || strings.Contains(doc, "other") {
		t.Errorf("kept out %+v, published %s", rev.KeptOut, doc)
	}
}

// A published document may not read quay's own settings, which the draft
// says before it is published.
func TestOwnVariablesRefused(t *testing.T) {
	h := newHarness(t, nil)
	doc := strings.Replace(imported, `timeout = "5s"`, "timeout = \"5s\"\nrequest_headers.set = { X-Leak = \"${QUAY_CONTROL_KEY}\", X-Fine = \"${GREETING}\" }", 1)
	var draft DraftView
	h.want(h.call(RoleEditor, http.MethodPost, "/v1/draft/import", doc), http.StatusOK).json(t, &draft)
	if len(draft.Problems) != 1 || draft.Problems[0].Name != "echo" || !strings.Contains(draft.Problems[0].Message, "QUAY_CONTROL_KEY") {
		t.Errorf("problems = %v", draft.Problems)
	}
	h.want(h.call(RolePublisher, http.MethodPost, "/v1/revisions", map[string]string{"message": "leak"}), http.StatusUnprocessableEntity)
}
