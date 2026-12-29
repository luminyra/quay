package control

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"testing"

	"github.com/luminyra/obs/telemetry"
	appcontrol "github.com/luminyra/quay/internal/application/control"
	domain "github.com/luminyra/quay/internal/domain/control"
	"github.com/luminyra/writ"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestRequires(t *testing.T) {
	ran := 0
	h := writ.Func[ForgetNode, struct{}](func(context.Context, ForgetNode) (struct{}, error) {
		ran++
		return struct{}{}, nil
	})
	cmd := writ.NewCommand("test.Forget", h, appcontrol.Requires(RolePublisher))
	for _, role := range []Role{"", RoleViewer, RoleEditor, RoleNode} {
		_, err := cmd.Handle(t.Context(), ForgetNode{By: Caller{Name: "x", Role: role}})
		if !errors.Is(err, writ.ErrForbidden) || !errors.Is(err, ErrRoleRequired) {
			t.Errorf("%q: %v", role, err)
		}
	}
	if _, err := cmd.Handle(t.Context(), ForgetNode{By: Caller{Role: RolePublisher}}); err != nil || ran != 1 {
		t.Errorf("publisher: %v, ran %d", err, ran)
	}
	// An input that names no caller is refused too.
	other := writ.NewCommand("test.Other", writ.Func[string, int](func(context.Context, string) (int, error) { return 1, nil }),
		appcontrol.Requires(RoleViewer))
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
		if err := (DeleteResource{Version: v}).Validate(); !errors.Is(err, ErrVersionRequired) {
			t.Errorf("version %d: %v", v, err)
		}
	}
	if err := (Publish{Message: " \n"}).Validate(); !errors.Is(err, ErrMessageRequired) {
		t.Errorf("blank message: %v", err)
	}
	if err := (Publish{Message: "m"}).Validate(); err != nil {
		t.Error(err)
	}
}

func TestRefused(t *testing.T) {
	if !domain.IsRefused(fmt.Errorf("x: %w", Problems{{Message: "bad"}})) {
		t.Error("a rejected configuration is a failure")
	}
	if domain.IsRefused(errors.New("down")) {
		t.Error("a failure is refused")
	}
	// writ.Log logs refusals, an Error's 4xx included, at info level.
	var levels []slog.Level
	logger := slog.New(levelRecorder{&levels})
	cmd := writ.NewCommand("test.Log", writ.Func[error, int](func(_ context.Context, err error) (int, error) { return 0, err }),
		writ.Log(logger, writ.RefusedWhen(domain.IsRefused)))
	for _, err := range []error{ErrDirty, domain.RefusedAs{Refusal: domain.ErrStale, Cause: writ.Conflict("route", "a", 1)}, ErrKeysUnavailable, errors.New("down")} {
		_, _ = cmd.Handle(t.Context(), err)
	}
	want := []slog.Level{slog.LevelInfo, slog.LevelInfo, slog.LevelError, slog.LevelError}
	if fmt.Sprint(levels) != fmt.Sprint(want) {
		t.Errorf("levels %v, want %v", levels, want)
	}
}

func TestRefusedAs(t *testing.T) {
	err := error(domain.RefusedAs{Refusal: domain.AboutResource(domain.ErrStale, KindRoute, "a"), Cause: writ.Conflict("route", "a", 3)})
	if !errors.Is(err, ErrStale) || errors.Is(err, ErrExists) || !errors.Is(err, writ.ErrConflict) || err.Error() != "route a: "+ErrStale.Error() {
		t.Errorf("%v", err)
	}
}

type failedTransaction struct{ err error }

func (tx failedTransaction) Tx(context.Context, func(context.Context) error) error { return tx.err }

// Exercise both command chains with an authorized caller so that a writ
// authorization error cannot mask a missing domain refusal classifier.
func TestCommandRefusalTelemetry(t *testing.T) {
	spans := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
	ins := telemetry.New(telemetry.WithTracerProvider(provider))
	var levels []slog.Level
	tx := failedTransaction{domain.ErrKeysUnavailable.With("keys unavailable")}
	sink := func(context.Context, []writ.Event) error { return nil }
	cmd := appcontrol.NewCommands(nil, tx, sink, nil, nil, slog.New(levelRecorder{&levels}), ins)
	editor := appcontrol.Acting{By: Caller{Role: RoleEditor}}
	_, err := cmd.PutResource.Handle(t.Context(), appcontrol.PutResource{Acting: editor})
	if _, ok := errors.AsType[Problems](err); !ok {
		t.Fatalf("PutResource: %v", err)
	}
	_, err = cmd.DeleteResource.Handle(t.Context(), appcontrol.DeleteResource{Acting: editor})
	if !errors.Is(err, ErrVersionRequired) {
		t.Fatalf("DeleteResource missing version: %v", err)
	}
	_, err = cmd.DeleteResource.Handle(t.Context(), appcontrol.DeleteResource{Acting: editor, Version: 1})
	if !errors.Is(err, ErrKeysUnavailable) {
		t.Fatalf("DeleteResource transaction: %v", err)
	}
	if want := []slog.Level{slog.LevelInfo, slog.LevelInfo, slog.LevelError}; !slices.Equal(levels, want) {
		t.Errorf("levels %v, want %v", levels, want)
	}
	ended := spans.Ended()
	if len(ended) != 3 {
		t.Fatalf("got %d spans, want 3", len(ended))
	}
	for _, span := range ended[:2] {
		if span.Status().Code != codes.Unset || len(span.Events()) != 0 {
			t.Errorf("%s recorded a refusal as a failure: %v, %v", span.Name(), span.Status(), span.Events())
		}
	}
	if span := ended[2]; span.Status().Code != codes.Error || len(span.Events()) == 0 {
		t.Errorf("%s did not record failure: %v, %v", span.Name(), span.Status(), span.Events())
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
