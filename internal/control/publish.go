package control

import (
	"context"
	"strings"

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
		return badRequest("message is required: say what the revision changes")
	}
	return nil
}

type publish struct {
	store    *Store
	check    func([]Resource) Problems
	announce func(context.Context, Revision)
}

func (h publish) Handle(ctx context.Context, c Publish) (Revision, error) {
	// The lock on the state row makes publications and rollbacks take turns.
	active, err := h.store.lockState(ctx)
	if err != nil {
		return Revision{}, err
	}
	items, err := h.store.Draft(ctx)
	if err != nil {
		return Revision{}, err
	}
	rs := Resources(items)
	document, err := Render(rs)
	if err != nil {
		return Revision{}, err
	}
	if c.Reviewed != "" && c.Reviewed != Digest(document) {
		return Revision{}, ErrDraftChanged
	}
	if active != 0 {
		current, err := h.store.Revision(ctx, active)
		if err != nil {
			return Revision{}, err
		}
		if len(Changes(current.Resources, rs)) == 0 {
			return Revision{}, ErrNoChanges
		}
	}
	if problems := h.check(rs); len(problems) > 0 {
		return Revision{}, problems
	}
	message := strings.TrimSpace(c.Message)
	rev, err := h.store.insertRevision(ctx, c.By.Name, message, rs, document, 0)
	if err != nil {
		return Revision{}, err
	}
	writ.Raise(ctx, change(Entry{Actor: c.By.Name, Action: "publish", Revision: rev.Number, Detail: map[string]any{"message": message}}))
	h.store.afterCommit(ctx, func(ctx context.Context) { h.announce(ctx, rev) })
	return rev, nil
}
