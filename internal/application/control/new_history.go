package control

import (
	"context"

	domain "github.com/luminyra/quay/internal/domain/control"
	"github.com/luminyra/quay/internal/release"
	"github.com/luminyra/writ"
)

// NewHistory begins a new epoch at the active revision. After a database was
// restored to an earlier state, it has the gateways take the active revision
// although its number is lower than, or the same as, that of the one they run.
// Every replica's [Hub] finds the epoch in the store and tells them.
type NewHistory struct {
	Acting
	// Message says why.
	Message string
}

type newHistory struct{ store Store }

func (h newHistory) Handle(ctx context.Context, c NewHistory) (release.Position, error) {
	// Take turns with publications, whose revisions are of one epoch.
	if _, err := h.store.LockState(ctx); err != nil {
		return release.Position{}, err
	}
	p, err := h.store.NewEpoch(ctx)
	if err != nil {
		return release.Position{}, err
	}
	writ.Raise(ctx, domain.NewAudited(domain.Entry{Actor: c.By.Name, Action: "new_history", Revision: p.Revision,
		Detail: map[string]any{"message": c.Message, "epoch": p.Epoch}}))
	return p, nil
}
