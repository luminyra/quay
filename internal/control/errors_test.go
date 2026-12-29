package control

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	appcontrol "github.com/luminyra/quay/internal/application/control"
	domain "github.com/luminyra/quay/internal/domain/control"
	portcontrol "github.com/luminyra/quay/internal/port/control"
	"github.com/luminyra/quay/internal/problem"
	"github.com/luminyra/seal"
)

// answered is what fail writes for err, checked for what every error of the
// API has.
func answered(t *testing.T, w *httptest.ResponseRecorder, status int, code, reason string) problem.Answer {
	t.Helper()
	var head struct {
		Status            int
		Title, Type, Code string
	}
	if err := json.Unmarshal(w.Body.Bytes(), &head); err != nil {
		t.Fatalf("%s: %v", w.Body, err)
	}
	p, ok := problem.Read(w.Body.Bytes())
	if !ok || w.Code != status || head.Status != status || head.Code != code || p.Reason() != reason || head.Title == "" {
		t.Errorf("%d %s, want %d %s %s", w.Code, w.Body, status, code, reason)
	}
	if want := "https://quay.luminyra.dev/problems/" + strings.ReplaceAll(strings.ToLower(reason), "_", "-"); reason != "" && head.Type != want {
		t.Errorf("type %q, want %q", head.Type, want)
	}
	if h := w.Header(); h.Get("Content-Type") != "application/problem+json" || h.Get("Cache-Control") != "no-store" {
		t.Errorf("header %v", h)
	}
	return p
}

// Every refusal is answered with its status, code and reason, and
// the README documents it. In a workspace, check Deck's catalogs as well.
func TestRefusals(t *testing.T) {
	read := func(path string) string {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	readme := read("../../README.md")
	// The documented wire contract is independent of the port's mapping.
	type contract struct {
		status int
		code   string
	}
	documented := map[string]contract{}
	rows := regexp.MustCompile("(?m)^\\| `([A-Z_]+)` \\| ([45][0-9]{2}) \\| `([A-Z_]+)` \\|")
	for _, row := range rows.FindAllStringSubmatch(readme, -1) {
		if _, ok := documented[row[1]]; ok {
			t.Errorf("README.md repeats %s", row[1])
		}
		status, _ := strconv.Atoi(row[2])
		documented[row[1]] = contract{status, row[3]}
	}
	if domain.ErrNothingPublished.Reason != problem.NothingPublished {
		t.Error("gateway will not recognize the absence of a published revision")
	}
	if _, ok := any(domain.ErrRejected).(interface{ HTTPStatus() int }); ok {
		t.Error("domain errors must leave HTTP status to the port")
	}
	catalogs := map[string]map[string]string{}
	if _, err := os.Stat("../../../deck"); !os.IsNotExist(err) {
		for _, lang := range []string{"en", "zh"} {
			var c struct{ Errors map[string]string }
			if err := json.Unmarshal([]byte(read("../../../deck/modules/quay/src/locales/"+lang+".json")), &c); err != nil {
				t.Fatal(err)
			}
			catalogs[lang] = c.Errors
		}
	}
	seen := map[string]bool{}
	for _, e := range domain.Refusals() {
		if seen[e.Reason] {
			t.Errorf("%s is used twice", e.Reason)
		}
		seen[e.Reason] = true
		want, ok := documented[e.Reason]
		if !ok {
			t.Errorf("README.md lacks %s", e.Reason)
			continue
		}
		delete(documented, e.Reason)
		with := e.With("with context", "name", "a")
		api := portcontrol.WrapError(with)
		if got := api.HTTPStatus(); got != want.status {
			t.Errorf("%s HTTPStatus = %d, want %d", e.Reason, got, want.status)
		}
		if got, ok := errors.AsType[*domain.Error](api); !ok || got != with || !errors.Is(api, e) || !errors.Is(e, api) {
			t.Errorf("%s lost domain identity", e.Reason)
		}
		if domain.IsRefused(api) != (want.status < 500) {
			t.Errorf("%s refusal classification disagrees with %d", e.Reason, want.status)
		}
		w := httptest.NewRecorder()
		portcontrol.Fail(w, httptest.NewRequest(http.MethodGet, "/v1/x", nil), e)
		if p := answered(t, w, want.status, want.code, e.Reason); p.Detail != e.Message {
			t.Errorf("%s says %q", e.Reason, p.Detail)
		}
		for lang, words := range catalogs {
			if words[e.Reason] == "" {
				t.Errorf("%s.json has no errors.%s", lang, e.Reason)
			}
		}
	}
	for reason := range documented {
		t.Errorf("README.md documents unknown refusal %s", reason)
	}
}

// Errors that are no refusals tell the caller nothing about themselves.
func TestFailure(t *testing.T) {
	var log strings.Builder
	s, err := portcontrol.NewServer(portcontrol.ServerConfig{}, nil, appcontrol.Commands{}, nil, nil, slog.New(slog.NewTextHandler(&log, nil)))
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodGet, "/v1/draft", nil)
	w := httptest.NewRecorder()
	s.Failure(w, r, errors.New("dial tcp 10.0.0.9:5432: password=hunter2"))
	answered(t, w, http.StatusInternalServerError, "INTERNAL", "")
	if strings.Contains(w.Body.String(), "10.0.0.9") || strings.Contains(w.Body.String(), "hunter2") || !strings.Contains(log.String(), "10.0.0.9") {
		t.Errorf("answered %s, logged %s", w.Body, &log)
	}
	// A deadline within the control plane is its failure, not the caller's.
	w = httptest.NewRecorder()
	s.Failure(w, r, context.DeadlineExceeded)
	answered(t, w, http.StatusInternalServerError, "INTERNAL", "")

	w = httptest.NewRecorder()
	s.Failure(w, r, &http.MaxBytesError{Limit: 5})
	answered(t, w, http.StatusRequestEntityTooLarge, "RESOURCE_EXHAUSTED", "BODY_TOO_LARGE")

	w = httptest.NewRecorder()
	s.Failure(w, r, Problems{{Kind: KindRoute, Name: "a", Field: "match", Message: "bad \xff"}, {Message: "whole"}})
	p := answered(t, w, http.StatusUnprocessableEntity, "INVALID_ARGUMENT", "CONFIGURATION_REJECTED")
	var d portcontrol.ProblemsDetail
	if !p.Decode(portcontrol.ProblemsType, &d) || len(d.Problems) != 2 || d.Problems[0] != (Problem{Kind: KindRoute, Name: "a", Field: "match", Message: "bad \uFFFD"}) {
		t.Errorf("problems %+v in %s", d, w.Body)
	}

	// Nobody is left to answer.
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	w = httptest.NewRecorder()
	s.Failure(w, r.WithContext(gone), errors.New("x"))
	if w.Body.Len() != 0 {
		t.Errorf("answered a caller that left: %s", w.Body)
	}
}

func TestDecodeKeepsValuesOut(t *testing.T) {
	for body, want := range map[string]string{
		`{"node":987654}`:       "node has the wrong type",
		`{"node":"a","x":"s"}`:  `unknown field "x"`,
		`hunter2`:               "not valid JSON",
		`["hunter2"]`:           "not an object",
		`{"node":"hunter2"} {}`: "more follows",
		``:                      "not valid JSON",
	} {
		var v NodeReport
		err := portcontrol.Decode(httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)), &v)
		if !errors.Is(err, ErrInvalidBody) || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "hunter2") || strings.Contains(err.Error(), "987654") {
			t.Errorf("%s: %v, want %q", body, err, want)
		}
	}
}

// A secret that cannot be read is not repeated either, whatever is wrong
// with it.
func TestSecretsStayOut(t *testing.T) {
	provider := "[[auth.providers]]\nname = \"p\"\n"
	for _, doc := range []string{
		"hmac.keys = [{ id = \"a\", secret = hunter2 }]",
		"hmac.keys = [{ id = \"a\", secret = 987654 }]", "hmac.keys = [{ id = \"a\", secret = 98765498765498765432100 }]",
		"hmac.keys = [{ id = \"a\", secret = [\"hunter2\"] }]", "api_key.store.token = 987654", "api_key.store = { token = \"hunter2\", nope = 1 }",
	} {
		_, err := Parse([]byte(provider + doc + "\n"))
		if _, ok := errors.AsType[Problems](err); !ok || strings.Contains(err.Error(), "hunter2") || strings.Contains(err.Error(), "987654") {
			t.Errorf("%s: %v", doc, err)
		}
	}
	for _, secret := range []any{"hunter2", int64(987654), []any{"hunter2"}} {
		err := PutResource{Resource: Resource{Kind: KindProvider, Name: "p", Spec: Spec{"name": "p", "hmac": Spec{"keys": []any{Spec{"id": "a", "secret": secret}}}}}}.Validate()
		if err == nil || strings.Contains(err.Error(), "hunter2") || strings.Contains(err.Error(), "987654") {
			t.Errorf("%v: %v", secret, err)
		}
	}
}

// Requests that reach no handler are answered in the same form.
func TestUnrouted(t *testing.T) {
	secret, record := key(t, "k", RoleViewer)
	s, err := NewServer(Config{Keys: []Key{record}, HTTP: HTTP{CORSOrigins: []string{"https://console.example"}}}, NewStore(nil), slog.New(slog.DiscardHandler), nil)
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	call := func(method, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, path, nil)
		r.Header.Set("Origin", "https://console.example")
		h.ServeHTTP(w, r)
		if w.Header().Get("Access-Control-Allow-Origin") == "" {
			t.Errorf("%s %s: the console cannot read the answer", method, path)
		}
		return w
	}
	answered(t, call(http.MethodGet, "/v1/nope"), http.StatusNotFound, "NOT_FOUND", "ENDPOINT_NOT_FOUND")
	w := call(http.MethodPatch, "/v1/draft")
	answered(t, w, http.StatusMethodNotAllowed, "UNIMPLEMENTED", "METHOD_NOT_ALLOWED")
	if w.Header().Get("Allow") != "GET, HEAD" {
		t.Errorf("Allow %q", w.Header().Get("Allow"))
	}
	w = call(http.MethodGet, "/v1/draft")
	answered(t, w, http.StatusUnauthorized, "UNAUTHENTICATED", "UNAUTHENTICATED")
	if w.Header().Get("WWW-Authenticate") != "Bearer" {
		t.Error("401 without WWW-Authenticate")
	}
	// A handler that panics, here for want of a database, is a failure too.
	w = httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/v1/draft", nil)
	r.Header.Set("Authorization", "Bearer "+secret)
	h.ServeHTTP(w, r)
	if w.Code != http.StatusInternalServerError || w.Header().Get("Content-Type") != "application/problem+json" || !strings.Contains(w.Body.String(), `"code":"INTERNAL"`) {
		t.Errorf("a panic answers %d %s", w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodGet, "/v1/revisions/%ff", nil)
	r.Header.Set("Authorization", "Bearer "+secret)
	h.ServeHTTP(w, r)
	answered(t, w, http.StatusNotFound, "NOT_FOUND", "REVISION_NOT_FOUND")
	if w := call(http.MethodGet, "/v1/login"); w.Code != http.StatusOK {
		t.Errorf("login %d", w.Code)
	}
}

// Whatever a role lacks, the answer names it.
func TestRoleRequired(t *testing.T) {
	w := httptest.NewRecorder()
	portcontrol.Fail(w, httptest.NewRequest(http.MethodGet, "/", nil), domain.RoleRequired(RolePublisher, RoleEditor))
	p := answered(t, w, http.StatusForbidden, "PERMISSION_DENIED", "ROLE_REQUIRED")
	if p.Detail != "this needs the publisher role; you have editor" || !strings.Contains(w.Body.String(), `"metadata":{"required":"publisher","role":"editor"}`) {
		t.Errorf("%s", w.Body)
	}
}

// The command line prints the reason and each problem.
func TestCLIErrors(t *testing.T) {
	var err error
	status, body := 0, ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err != nil {
			portcontrol.Fail(w, r, err)
			return
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	defer server.Close()
	run := func() string {
		got := CLI{Stdout: io.Discard, Stderr: io.Discard}.Run(t.Context(), []string{"-url", server.URL, "-key", "qcp_x", "diff"})
		if got == nil {
			t.Fatal("no error")
		}
		return got.Error()
	}
	err = ErrDraftChanged
	if got := run(); got != ErrDraftChanged.Message+" (DRAFT_CHANGED)" {
		t.Error(got)
	}
	err = Problems{{Kind: KindRoute, Name: "a", Field: "cluster", Message: "is unknown; add it"}, {Message: "whole"}}
	if got := run(); got != "the configuration is rejected (CONFIGURATION_REJECTED)\n  route a: cluster is unknown; add it\n  whole" {
		t.Error(got)
	}
	err, status, body = nil, http.StatusBadGateway, "<html>"
	if got := run(); got != "GET /v1/draft: 502 Bad Gateway" {
		t.Error(got)
	}
}

// key makes a control plane key of role.
func key(t testing.TB, name string, role Role) (string, Key) {
	t.Helper()
	secret, record, err := seal.GenerateAPIKey(KeyPrefix)
	if err != nil {
		t.Fatal(err)
	}
	return secret, Key{ID: record.ID, SHA256: hex.EncodeToString(record.Hash[:]), Name: name, Role: role}
}
