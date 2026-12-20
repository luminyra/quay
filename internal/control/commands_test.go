package control

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/luminyra/writ"
)

func TestRequires(t *testing.T) {
	ran := 0
	h := writ.Func[ForgetNode, struct{}](func(context.Context, ForgetNode) (struct{}, error) {
		ran++
		return struct{}{}, nil
	})
	cmd := writ.NewCommand("test.Forget", h, requires(RolePublisher))
	for _, role := range []Role{"", RoleViewer, RoleEditor, RoleNode} {
		_, err := cmd.Handle(t.Context(), ForgetNode{By: Caller{Name: "x", Role: role}})
		if !errors.Is(err, writ.ErrForbidden) || err.Error() != "this needs the publisher role: writ: forbidden" {
			t.Errorf("%q: %v", role, err)
		}
	}
	if _, err := cmd.Handle(t.Context(), ForgetNode{By: Caller{Role: RolePublisher}}); err != nil || ran != 1 {
		t.Errorf("publisher: %v, ran %d", err, ran)
	}
	// An input that names no caller is refused too.
	other := writ.NewCommand("test.Other", writ.Func[string, int](func(context.Context, string) (int, error) { return 1, nil }),
		requires(RoleViewer))
	if _, err := other.Handle(t.Context(), "x"); !errors.Is(err, writ.ErrForbidden) {
		t.Error(err)
	}
}

func TestValidateInputs(t *testing.T) {
	route := Resource{Kind: KindRoute, Name: "echo", Spec: Spec{"name": "echo", "match": Spec{"prefix": "/"}, "cluster": "echo"}}
	if err := (PutResource{Resource: route}).Validate(); err != nil {
		t.Errorf("route: %v", err)
	}
	route.Spec = Spec{"name": "other"}
	if _, ok := errors.AsType[Problems]((PutResource{Resource: route}).Validate()); !ok {
		t.Error("a misnamed route passes")
	}
	secret := Resource{Kind: KindProvider, Name: "keys", Spec: Spec{"name": "keys", "hmac": Spec{"keys": []any{Spec{"id": "k1", "secret": "plain"}}}}}
	if _, ok := errors.AsType[Problems]((PutResource{Resource: secret}).Validate()); !ok {
		t.Error("a secret passes PutResource")
	}
	if _, ok := errors.AsType[Problems]((ImportDraft{Resources: []Resource{route, secret}}).Validate()); !ok {
		t.Error("a secret passes ImportDraft")
	}
	if err := (ImportDraft{}).Validate(); err != nil {
		t.Error(err)
	}
	for _, v := range []int64{0, -1} {
		if err := (DeleteResource{Version: v}).Validate(); !errors.As(err, new(apiError)) {
			t.Errorf("version %d: %v", v, err)
		}
	}
	if err := (Publish{Message: " \n"}).Validate(); !errors.As(err, new(apiError)) {
		t.Errorf("blank message: %v", err)
	}
	if err := (Publish{Message: "m"}).Validate(); err != nil {
		t.Error(err)
	}
}

func TestRefused(t *testing.T) {
	for _, err := range []error{
		Problems{{Message: "bad"}}, fmt.Errorf("x: %w", ErrNotFound), ErrExists, ErrNoChanges, ErrDraftChanged, ErrDirty,
		staleError{fmt.Errorf("route a: %w", ErrStale), writ.Conflict("route", "a", 1)},
	} {
		if !refused(err) {
			t.Errorf("%v is not refused", err)
		}
	}
	if refused(errors.New("down")) {
		t.Error("a failure is refused")
	}
	// writ.Log logs refusals, apiError's 4xx included, at info level.
	var levels []slog.Level
	logger := slog.New(levelRecorder{&levels})
	cmd := writ.NewCommand("test.Log", writ.Func[error, int](func(_ context.Context, err error) (int, error) { return 0, err }),
		writ.Log(logger, writ.RefusedWhen(refused)))
	for _, err := range []error{ErrDirty, badRequest("no"), apiError{http.StatusInternalServerError, "x"}, errors.New("down")} {
		_, _ = cmd.Handle(t.Context(), err)
	}
	want := []slog.Level{slog.LevelInfo, slog.LevelInfo, slog.LevelError, slog.LevelError}
	if fmt.Sprint(levels) != fmt.Sprint(want) {
		t.Errorf("levels %v, want %v", levels, want)
	}
}

func TestStaleError(t *testing.T) {
	err := error(staleError{fmt.Errorf("route a: %w", ErrStale), writ.Conflict("route", "a", 3)})
	if !errors.Is(err, ErrStale) || !errors.Is(err, writ.ErrConflict) || err.Error() != "route a: "+ErrStale.Error() {
		t.Errorf("%v", err)
	}
}

func TestFailureForbidden(t *testing.T) {
	s := &Server{logger: slog.New(slog.DiscardHandler)}
	w := httptest.NewRecorder()
	s.failure(w, httptest.NewRequest(http.MethodGet, "/", nil), fmt.Errorf("this needs the editor role: %w", writ.ErrForbidden))
	if w.Code != http.StatusForbidden {
		t.Errorf("status %d: %s", w.Code, w.Body)
	}
}

// levelRecorder is a slog handler that keeps the level of each record.
type levelRecorder struct{ levels *[]slog.Level }

func (r levelRecorder) Enabled(context.Context, slog.Level) bool { return true }
func (r levelRecorder) Handle(_ context.Context, rec slog.Record) error {
	*r.levels = append(*r.levels, rec.Level)
	return nil
}
func (r levelRecorder) WithAttrs([]slog.Attr) slog.Handler { return r }
func (r levelRecorder) WithGroup(string) slog.Handler      { return r }
