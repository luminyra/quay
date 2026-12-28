//go:build integration

package control

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"testing"

	"github.com/luminyra/obs/telemetry"
	"github.com/luminyra/writ"
)

// actions returns the actions of the audit log, oldest first.
func actions(t *testing.T, s *Store) []string {
	t.Helper()
	entries, err := s.Audit(t.Context(), AuditFilter{}, 0, 200)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range slices.Backward(entries) {
		out = append(out, e.Action)
	}
	return out
}

func TestCommands(t *testing.T) {
	store := newStore(t)
	var announced []Revision
	ins, err := telemetry.Setup(t.Context(), telemetry.Config{})
	if err != nil {
		t.Fatal(err)
	}
	cmd := NewCommands(store, func([]Resource) Problems { return nil },
		func(_ context.Context, rev Revision) { announced = append(announced, rev) }, slog.New(slog.DiscardHandler), ins)
	ctx := t.Context()
	editor := Acting{By: Caller{Name: "ed", Role: RoleEditor}}
	publisher := Acting{By: Caller{Name: "pat", Role: RolePublisher}}
	cluster := Resource{Kind: KindCluster, Name: "echo", Spec: Spec{"name": "echo", "endpoints": []any{Spec{"address": "127.0.0.1:1"}}}}

	// A viewer changes nothing, and opens no transaction.
	if _, err := cmd.PutResource.Handle(ctx, PutResource{By: Caller{Role: RoleViewer}, Resource: cluster}); !errors.Is(err, writ.ErrForbidden) {
		t.Fatalf("viewer: %v", err)
	}

	it, err := cmd.PutResource.Handle(ctx, PutResource{Acting: editor, Resource: cluster})
	if err != nil || it.Version != 1 || it.UpdatedBy != "ed" {
		t.Fatalf("create: %+v %v", it, err)
	}
	if _, err := cmd.PutResource.Handle(ctx, PutResource{Acting: editor, Resource: cluster}); !errors.Is(err, ErrExists) {
		t.Fatalf("create again: %v", err)
	}
	if it, err = cmd.PutResource.Handle(ctx, PutResource{Acting: editor, Resource: cluster, Version: 1}); err != nil || it.Version != 2 {
		t.Fatalf("update: %+v %v", it, err)
	}
	// A lost update is both the API's stale and writ's conflict.
	_, err = cmd.PutResource.Handle(ctx, PutResource{Acting: editor, Resource: cluster, Version: 1})
	if !errors.Is(err, ErrStale) || !errors.Is(err, writ.ErrConflict) {
		t.Fatalf("stale update: %v", err)
	}
	if _, err := cmd.DeleteResource.Handle(ctx, DeleteResource{Acting: editor, Kind: KindCluster, Name: "echo", Version: 1}); !errors.Is(err, writ.ErrConflict) {
		t.Fatalf("stale delete: %v", err)
	}
	if _, err := cmd.DeleteResource.Handle(ctx, DeleteResource{Acting: editor, Kind: KindCluster, Name: "nope", Version: 1}); !errors.Is(err, ErrResourceNotFound) {
		t.Fatalf("delete missing: %v", err)
	}

	// An audit entry that cannot be written rolls the change back.
	if _, err := store.DB().Exec(ctx, "ALTER TABLE quay_audit ADD CONSTRAINT no_updates CHECK (action <> 'update') NOT VALID"); err != nil {
		t.Fatal(err)
	}
	if _, err := cmd.PutResource.Handle(ctx, PutResource{Acting: editor, Resource: cluster, Version: 2}); err == nil {
		t.Fatal("update without its audit entry")
	}
	if it, err := store.Item(ctx, KindCluster, "echo"); err != nil || it.Version != 2 {
		t.Fatalf("after the failed update: %+v %v", it, err)
	}
	if _, err := store.DB().Exec(ctx, "ALTER TABLE quay_audit DROP CONSTRAINT no_updates"); err != nil {
		t.Fatal(err)
	}

	// A publication is announced once it has committed, and only then.
	if _, err := cmd.Publish.Handle(ctx, Publish{Acting: editor, Message: "m"}); !errors.Is(err, writ.ErrForbidden) {
		t.Fatalf("editor publishes: %v", err)
	}
	rev, err := cmd.Publish.Handle(ctx, Publish{Acting: publisher, Message: " first "})
	if err != nil || rev.Number != 1 || rev.Message != "first" || len(announced) != 1 || announced[0].Number != 1 {
		t.Fatalf("publish: %+v %v, announced %v", rev, err, announced)
	}
	if _, err := cmd.Publish.Handle(ctx, Publish{Acting: publisher, Message: "again"}); !errors.Is(err, ErrNoChanges) || len(announced) != 1 {
		t.Fatalf("publish again: %v, announced %d", err, len(announced))
	}
	if _, err := cmd.DeleteResource.Handle(ctx, DeleteResource{Acting: editor, Kind: KindCluster, Name: "echo", Version: 2}); err != nil {
		t.Fatal(err)
	}
	if _, err := cmd.Publish.Handle(ctx, Publish{Acting: publisher, Message: "empty"}); err != nil || len(announced) != 2 {
		t.Fatalf("publish the removal: %v", err)
	}
	if _, err := cmd.ImportDraft.Handle(ctx, ImportDraft{Acting: editor, Resources: []Resource{cluster}}); err != nil {
		t.Fatal(err)
	}
	if _, err := cmd.Rollback.Handle(ctx, Rollback{Acting: publisher, Number: 1}); !errors.Is(err, ErrDirty) {
		t.Fatalf("rollback over changes: %v", err)
	}
	if _, err := cmd.DiscardDraft.Handle(ctx, DiscardDraft{Acting: editor}); err != nil {
		t.Fatal(err)
	}
	rev, err = cmd.Rollback.Handle(ctx, Rollback{Acting: publisher, Number: 1})
	if err != nil || rev.Number != 3 || rev.RestoredFrom != 1 || rev.Message != "Roll back to revision 1" || len(announced) != 3 {
		t.Fatalf("rollback: %+v %v", rev, err)
	}
	if items, err := store.Draft(ctx); err != nil || len(items) != 1 || items[0].UpdatedBy != "pat" {
		t.Fatalf("draft after the rollback: %+v %v", items, err)
	}
	if _, err := cmd.ForgetNode.Handle(ctx, ForgetNode{Acting: publisher, Name: "gw"}); !errors.Is(err, ErrGatewayNotFound) {
		t.Fatalf("forget a stranger: %v", err)
	}
	if err := store.Seen(ctx, "gw", "10.0.0.1"); err != nil {
		t.Fatal(err)
	}
	if _, err := cmd.ForgetNode.Handle(ctx, ForgetNode{Acting: publisher, Name: "gw"}); err != nil {
		t.Fatal(err)
	}

	want := []string{"create", "update", "publish", "delete", "publish", "import", "discard_draft", "rollback", "reset_draft", "forget_node"}
	if got := actions(t, store); !slices.Equal(got, want) {
		t.Errorf("audit log %v, want %v", got, want)
	}
}
