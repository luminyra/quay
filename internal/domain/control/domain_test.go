package control

import (
	"errors"
	"testing"
	"time"

	"github.com/luminyra/quay/internal/release"
)

func TestDraftResourceAggregate(t *testing.T) {
	r := Resource{Kind: KindRoute, Name: "echo", Spec: Spec{"name": "echo"}}

	created := LoadDraftResource(r, 0)
	created.Put("alice")
	if created.Actor() != "alice" || created.ID() != "route/echo" || created.Version() != 0 {
		t.Fatalf("created = %+v", created)
	}
	events := created.PullEvents()
	if len(events) != 1 {
		t.Fatalf("created events = %d, want 1", len(events))
	}
	a, ok := events[0].(*Audited)
	if !ok || a.Name != "control.create" || a.Entry.Action != "create" || a.Entry.Actor != "alice" || a.Entry.Kind != KindRoute || a.Entry.Name != "echo" {
		t.Fatalf("created event = %+v", events[0])
	}

	updated := LoadDraftResource(r, 2)
	updated.Put("bob")
	if a := updated.PullEvents()[0].(*Audited); a.Name != "control.update" || a.Entry.Action != "update" {
		t.Fatalf("updated event = %+v", a)
	}

	removed := LoadDraftResource(r, 3)
	removed.Remove("carol")
	if a := removed.PullEvents()[0].(*Audited); a.Name != "control.delete" || a.Entry.Action != "delete" || a.Entry.Actor != "carol" {
		t.Fatalf("removed event = %+v", a)
	}
}

func TestClassifyNodeAndClipText(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	cutoff := now.Add(-time.Minute)

	const epoch = 7
	cases := []struct {
		name   string
		node   Node
		active int64
		want   NodeState
	}{
		{"offline", Node{SeenAt: cutoff.Add(-time.Second), Revision: 3}, 3, NodeOffline},
		{"current in this epoch", Node{SeenAt: now, Revision: 3, Epoch: epoch}, 3, NodeCurrent},
		{"behind an epoch", Node{SeenAt: now, Revision: 3, Epoch: epoch - 1}, 3, NodeBehind},
		{"current", Node{SeenAt: now, Revision: 3}, 3, NodeCurrent},
		{"failing", Node{SeenAt: now, Revision: 2, RejectedRevision: 3}, 3, NodeFailing},
		{"behind", Node{SeenAt: now, Revision: 2}, 3, NodeBehind},
		{"zero active not failing", Node{SeenAt: now, Revision: 1, RejectedRevision: 0}, 0, NodeBehind},
	}
	for _, tc := range cases {
		if got := ClassifyNode(tc.node, release.Position{Epoch: epoch, Revision: tc.active}, cutoff); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}

	if got := ClipText("\x00abcé", 4); got != "abc" {
		t.Errorf("ClipText = %q, want %q", got, "abc")
	}
	if !ValidNodeName("gw-1.prod:01") || ValidNodeName("-bad") {
		t.Error("ValidNodeName mismatch")
	}
}

func TestErrorMatchingAndIsRefused(t *testing.T) {
	wrapped := AboutResource(ErrStale, KindRoute, "echo")
	if !errors.Is(wrapped, ErrStale) || errors.Is(wrapped, ErrExists) {
		t.Fatalf("errors.Is failed for %v", wrapped)
	}
	if !IsRefused(wrapped) || !IsRefused(Problems{{Message: "bad"}}) {
		t.Error("a stale resource and Problems must be classified as refused")
	}
	if IsRefused(ErrKeysUnavailable) || IsRefused(errors.New("db down")) || IsRefused(&Error{Reason: "UNKNOWN"}) {
		t.Error("key retrieval failures and unknown errors must not be classified as refused")
	}
}
