package control

import (
	"context"
	"strings"

	domain "github.com/luminyra/quay/internal/domain/control"
	"github.com/luminyra/writ"
)

// Publish makes the draft a new revision and the one gateways run.
type Publish struct {
	Acting
	// Message says what the revision changes.
	Message string
	// Reviewed, when set, is the digest of the draft document the publisher
	// reviewed; a draft that changed since is refused.
	Reviewed string
}

// Validate requires a message.
func (c Publish) Validate() error {
	if strings.TrimSpace(c.Message) == "" {
		return domain.ErrMessageRequired
	}
	return nil
}

type publish struct {
	store   Store
	checker Checker
}

func (h publish) Handle(ctx context.Context, c Publish) (domain.Revision, error) {
	// The lock on the state row makes publications and rollbacks take turns.
	active, err := h.store.LockState(ctx)
	if err != nil {
		return domain.Revision{}, err
	}
	items, err := h.store.Draft(ctx)
	if err != nil {
		return domain.Revision{}, err
	}
	rs := domain.Resources(items)
	document, err := domain.Render(rs)
	if err != nil {
		return domain.Revision{}, err
	}
	if c.Reviewed != "" && c.Reviewed != domain.Digest(document) {
		return domain.Revision{}, domain.ErrDraftChanged
	}
	if active != 0 {
		current, err := h.store.Revision(ctx, active)
		if err != nil {
			return domain.Revision{}, err
		}
		if len(domain.Changes(current.Resources, rs)) == 0 {
			return domain.Revision{}, domain.ErrNoChanges
		}
	}
	if h.checker != nil {
		if problems := h.checker.CheckDraft(rs); len(problems) > 0 {
			return domain.Revision{}, problems
		}
	}
	message := strings.TrimSpace(c.Message)
	rev, err := h.store.InsertRevision(ctx, c.By.Name, message, rs, document, 0)
	if err != nil {
		return domain.Revision{}, err
	}
	writ.Raise(ctx, domain.NewAudited(domain.Entry{Actor: c.By.Name, Action: "publish", Revision: rev.Number, Detail: map[string]any{"message": message}}))
	return rev, nil
}
