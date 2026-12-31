package control

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	domain "github.com/luminyra/quay/internal/domain/control"
	"github.com/luminyra/writ"
)

// Rollback publishes the content of revision Number anew, without the static
// keys that were revoked since, and makes the draft that content. Unless Force is set, it refuses to discard a draft
// with unpublished changes.
type Rollback struct {
	Acting
	Number int64
	// Message describes the new revision; empty says which it restores.
	Message string
	Force   bool
	// Active, when set, is the active revision that the caller compared
	// Number with; when another is active by now, the rollback is refused.
	Active int64
}

type rollback struct {
	store   Store
	checker Checker
}

func (h rollback) Handle(ctx context.Context, c Rollback) (domain.Revision, error) {
	active, err := h.store.LockState(ctx)
	if err != nil {
		return domain.Revision{}, err
	}
	if c.Active != 0 && c.Active != active {
		return domain.Revision{}, domain.ErrActiveChanged.With(fmt.Sprintf("revision %d is the active one, not %d; review the rollback again", active, c.Active), "active", strconv.FormatInt(active, 10))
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
	restored, document, kept, err := h.restore(ctx, target, active)
	if err != nil {
		return domain.Revision{}, err
	}
	message := strings.TrimSpace(c.Message)
	if message == "" {
		message = fmt.Sprintf("Roll back to revision %d", c.Number)
	}
	rev, err := h.store.InsertRevision(ctx, c.By.Name, message, restored, document, c.Number)
	if err != nil {
		return domain.Revision{}, err
	}
	if err := h.store.ReplaceDraft(ctx, c.By.Name, restored); err != nil {
		return domain.Revision{}, err
	}
	detail := map[string]any{"message": message, "restored_from": c.Number}
	if len(kept) > 0 {
		rev.KeptOut = kept
		detail["kept_out"] = kept
	}
	writ.Raise(ctx,
		domain.NewAudited(domain.Entry{Actor: c.By.Name, Action: "rollback", Revision: rev.Number, Detail: detail}),
		domain.NewAudited(domain.Entry{Actor: c.By.Name, Action: "reset_draft", Detail: map[string]any{"revision": rev.Number}}))
	return rev, nil
}

// restore returns what going back to target publishes, and the credentials
// that it keeps out because they were revoked since. Without any, that is
// target's document to the byte.
func (h rollback) restore(ctx context.Context, target domain.Revision, active int64) ([]domain.Resource, []byte, []domain.Credential, error) {
	history, err := h.store.CredentialHistory(ctx, target.Number, active)
	if err != nil {
		return nil, nil, nil, err
	}
	if len(history) == 0 {
		return target.Resources, []byte(target.Document), nil, nil
	}
	history[0] = target
	restored, kept, problems := domain.WithoutRevoked(history)
	if len(problems) > 0 {
		return nil, nil, nil, problems
	}
	if len(kept) == 0 {
		return target.Resources, []byte(target.Document), nil, nil
	}
	current, err := h.store.Revision(ctx, active)
	if err != nil {
		return nil, nil, nil, err
	}
	if len(domain.Changes(current.Resources, restored)) == 0 {
		return nil, nil, nil, domain.ErrNoChanges.With(
			fmt.Sprintf("revision %d differs from the active one only in keys that were revoked since", target.Number),
			"revision", strconv.FormatInt(target.Number, 10))
	}
	document, err := domain.Render(restored)
	if err != nil {
		return nil, nil, nil, err
	}
	if h.checker != nil {
		if problems := h.checker.CheckDraft(restored); len(problems) > 0 {
			return nil, nil, nil, problems
		}
	}
	return restored, document, kept, nil
}
