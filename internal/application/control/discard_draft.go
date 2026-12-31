package control

import (
	"context"

	domain "github.com/luminyra/quay/internal/domain/control"
	"github.com/luminyra/writ"
)

// DiscardDraft makes the draft the active revision again, or empty before
// the first.
type DiscardDraft struct {
	Acting
	// Reviewed, when set, is the digest of the draft document that the caller
	// means to discard; a draft that changed since is refused.
	Reviewed string
}

type discardDraft struct{ store Store }

func (h discardDraft) Handle(ctx context.Context, c DiscardDraft) (struct{}, error) {
	// Hold the state row, so that no publication takes the draft meanwhile.
	active, err := h.store.LockState(ctx)
	if err != nil {
		return struct{}{}, err
	}
	if err := checkReviewed(ctx, h.store, c.Reviewed); err != nil {
		return struct{}{}, err
	}
	var rs []domain.Resource
	if active != 0 {
		rev, err := h.store.Revision(ctx, active)
		if err != nil {
			return struct{}{}, err
		}
		rs = rev.Resources
	}
	if err := h.store.ReplaceDraft(ctx, c.By.Name, rs); err != nil {
		return struct{}{}, err
	}
	writ.Raise(ctx, domain.NewAudited(domain.Entry{Actor: c.By.Name, Action: "discard_draft"}))
	return struct{}{}, nil
}

// checkReviewed refuses to go on when the draft is no longer the one whose
// document has the digest reviewed, and keeps it as it is until the
// transaction ends. Without a digest there is nothing to check.
func checkReviewed(ctx context.Context, store Store, reviewed string) error {
	if reviewed == "" {
		return nil
	}
	if err := store.LockDraft(ctx); err != nil {
		return err
	}
	items, err := store.Draft(ctx)
	if err != nil {
		return err
	}
	document, err := domain.Render(domain.Resources(items))
	if err != nil {
		return err
	}
	if domain.Digest(document) != reviewed {
		return domain.ErrDraftChanged
	}
	return nil
}
