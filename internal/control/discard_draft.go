package control

import (
	"context"

	"github.com/luminyra/writ"
)

// DiscardDraft makes the draft the active revision again, or empty before
// the first.
type DiscardDraft struct{ Acting }

type discardDraft struct{ store *Store }

func (h discardDraft) Handle(ctx context.Context, c DiscardDraft) (struct{}, error) {
	// Hold the state row, so that no publication takes the draft meanwhile.
	active, err := h.store.lockState(ctx)
	if err != nil {
		return struct{}{}, err
	}
	var rs []Resource
	if active != 0 {
		rev, err := h.store.Revision(ctx, active)
		if err != nil {
			return struct{}{}, err
		}
		rs = rev.Resources
	}
	if err := h.store.replaceDraft(ctx, c.By.Name, rs); err != nil {
		return struct{}{}, err
	}
	writ.Raise(ctx, change(Entry{Actor: c.By.Name, Action: "discard_draft"}))
	return struct{}{}, nil
}
