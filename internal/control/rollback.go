package control

import (
	"context"
	"fmt"
	"strings"

	"github.com/luminyra/writ"
)

// Rollback publishes the content of revision Number anew and makes the
// draft that content. Unless Force is set, it refuses to discard a draft
// with unpublished changes.
type Rollback struct {
	Acting
	Number int64
	// Message describes the new revision; empty says which it restores.
	Message string
	Force   bool
}

type rollback struct {
	store    *Store
	announce func(context.Context, Revision)
}

func (h rollback) Handle(ctx context.Context, c Rollback) (Revision, error) {
	active, err := h.store.lockState(ctx)
	if err != nil {
		return Revision{}, err
	}
	target, err := h.store.Revision(ctx, c.Number)
	if err != nil {
		return Revision{}, err
	}
	if active == c.Number {
		return Revision{}, fmt.Errorf("revision %d: %w", c.Number, ErrNoChanges)
	}
	if !c.Force {
		items, err := h.store.Draft(ctx)
		if err != nil {
			return Revision{}, err
		}
		var published []Resource
		if active != 0 {
			current, err := h.store.Revision(ctx, active)
			if err != nil {
				return Revision{}, err
			}
			published = current.Resources
		}
		if len(Changes(published, Resources(items))) > 0 {
			return Revision{}, ErrDirty
		}
	}
	message := strings.TrimSpace(c.Message)
	if message == "" {
		message = fmt.Sprintf("Roll back to revision %d", c.Number)
	}
	rev, err := h.store.insertRevision(ctx, c.By.Name, message, target.Resources, []byte(target.Document), c.Number)
	if err != nil {
		return Revision{}, err
	}
	if err := h.store.replaceDraft(ctx, c.By.Name, target.Resources); err != nil {
		return Revision{}, err
	}
	writ.Raise(ctx,
		change(Entry{Actor: c.By.Name, Action: "rollback", Revision: rev.Number,
			Detail: map[string]any{"message": message, "restored_from": c.Number}}),
		change(Entry{Actor: c.By.Name, Action: "reset_draft", Detail: map[string]any{"revision": rev.Number}}))
	h.store.afterCommit(ctx, func(ctx context.Context) { h.announce(ctx, rev) })
	return rev, nil
}
