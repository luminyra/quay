package control

import (
	"context"

	domain "github.com/luminyra/quay/internal/domain/control"
	"github.com/luminyra/writ"
)

// ImportDraft makes Resources, read from a document with Parse, the whole
// draft.
type ImportDraft struct {
	Acting
	Resources []domain.Resource
}

// Validate refuses secrets written out. Parse has checked each resource.
func (c ImportDraft) Validate() error {
	var problems domain.Problems
	for _, r := range c.Resources {
		problems = append(problems, domain.Secrets(r)...)
	}
	if len(problems) > 0 {
		return problems
	}
	return nil
}

type importDraft struct{ store Store }

func (h importDraft) Handle(ctx context.Context, c ImportDraft) (struct{}, error) {
	if err := h.store.ReplaceDraft(ctx, c.By.Name, c.Resources); err != nil {
		return struct{}{}, err
	}
	writ.Raise(ctx, domain.NewAudited(domain.Entry{Actor: c.By.Name, Action: "import", Detail: map[string]any{"resources": len(c.Resources)}}))
	return struct{}{}, nil
}
