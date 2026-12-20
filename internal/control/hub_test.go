package control

import (
	"log/slog"
	"testing"
)

// A poll that read the active revision before a publication must not undo
// the publication's announcement.
func TestHubIgnoresStaleRevision(t *testing.T) {
	h := newHub(nil, slog.New(slog.DiscardHandler))
	h.set(1)
	_, before, _ := h.current(t.Context())
	h.set(2) // announced by a publication
	select {
	case <-before:
	default:
		t.Fatal("waiters were not told of revision 2")
	}
	_, after, _ := h.current(t.Context())
	h.set(1) // the poll that started before the publication
	if n, _, _ := h.current(t.Context()); n != 2 {
		t.Fatalf("active = %d, want 2", n)
	}
	select {
	case <-after:
		t.Fatal("waiters were woken by a stale revision")
	default:
	}
}
