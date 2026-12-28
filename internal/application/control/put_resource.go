package control

import (
	"context"

	domain "github.com/luminyra/quay/internal/domain/control"
)

// PutResource creates a resource of the draft, with Version 0, or replaces
// it if Version, the version the editor read, is still its version.
type PutResource struct {
	Acting
	Resource domain.Resource
	Version  int64
}

// Validate refuses secrets written out and verifies resource metadata and
// TOML renderability before any I/O.
func (c PutResource) Validate() error {
	r := c.Resource
	// Secrets first: the decoder's errors repeat a value of the wrong type.
	if problems := domain.Secrets(r); len(problems) > 0 {
		return domain.Problems(problems)
	}
	_, err := domain.CheckResourceMeta(r.Kind, r.Name, r.Spec)
	return err
}

type putResource struct{ store Store }

func (h putResource) Handle(ctx context.Context, c PutResource) (domain.Item, error) {
	r := domain.LoadDraftResource(c.Resource, c.Version)
	r.Put(c.By.Name)
	return h.store.SaveResource(ctx, r)
}
