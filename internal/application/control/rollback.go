package control

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	domain "github.com/luminyra/quay/internal/domain/control"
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

type rollback struct{ store Store }

func (h rollback) Handle(ctx context.Context, c Rollback) (domain.Revision, error) {
	active, err := h.store.LockState(ctx)
	if err != nil {
		return domain.Revision{}, err
	}
	target, err := h.store.Revision(ctx, c.Number)
	if err != nil {
		return domain.Revision{}, err
	}
	if active == c.Number {
		return domain.Revision{}, domain.ErrNoChanges.With(fmt.Sprintf("revision %d is the active one", c.Number), "revision", strconv.FormatInt(c.Number, 10))
	}
	if !c.Force {
		items, err := h.store.Draft(ctx)
		if err != nil {
			return domain.Revision{}, err
		}
		var published []domain.Resource
		if active != 0 {
			current, err := h.store.Revision(ctx, active)
			if err != nil {
				return domain.Revision{}, err
			}
			published = current.Resources
		}
		if len(domain.Changes(published, domain.Resources(items))) > 0 {
			return domain.Revision{}, domain.ErrDirty
		}
	}
	message := strings.TrimSpace(c.Message)
	if message == "" {
		message = fmt.Sprintf("Roll back to revision %d", c.Number)
	}
	rev, err := h.store.InsertRevision(ctx, c.By.Name, message, target.Resources, []byte(target.Document), c.Number)
	if err != nil {
		return domain.Revision{}, err
	}
	if err := h.store.ReplaceDraft(ctx, c.By.Name, target.Resources); err != nil {
		return domain.Revision{}, err
	}
	writ.Raise(ctx,
		domain.NewAudited(domain.Entry{Actor: c.By.Name, Action: "rollback", Revision: rev.Number,
			Detail: map[string]any{"message": message, "restored_from": c.Number}}),
		domain.NewAudited(domain.Entry{Actor: c.By.Name, Action: "reset_draft", Detail: map[string]any{"revision": rev.Number}}))
	return rev, nil
}
