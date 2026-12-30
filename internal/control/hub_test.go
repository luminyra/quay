package control

import (
	"log/slog"
	"testing"

	appcontrol "github.com/luminyra/quay/internal/application/control"
	"github.com/luminyra/quay/internal/release"
)

// A poll that read the active revision before a publication must not undo
// the publication's announcement.
func TestHubIgnoresStaleRevision(t *testing.T) {
	h := appcontrol.NewHub(nil, slog.New(slog.DiscardHandler))
	h.Set(release.Position{Revision: 1})
	_, before, _ := h.Current(t.Context())
	h.Set(release.Position{Revision: 2}) // announced by a publication
	select {
	case <-before:
	default:
		t.Fatal("waiters were not told of revision 2")
	}
	_, after, _ := h.Current(t.Context())
	h.Set(release.Position{Revision: 1}) // the poll that started before the publication
	if p, _, _ := h.Current(t.Context()); p.Revision != 2 {
		t.Fatalf("active = %d, want 2", p.Revision)
	}
	select {
	case <-after:
		t.Fatal("waiters were woken by a stale revision")
	default:
	}
}
