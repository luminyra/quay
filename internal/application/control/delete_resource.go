package control

import (
	"context"

	domain "github.com/luminyra/quay/internal/domain/control"
)

// DeleteResource removes a resource from the draft if Version, the version
// the editor read, is still its version.
type DeleteResource struct {
	Acting
	Kind    domain.Kind
	Name    string
	Version int64
}

// Validate requires the version.
func (c DeleteResource) Validate() error {
	if c.Version <= 0 {
		return domain.ErrVersionRequired
	}
	return nil
}

type deleteResource struct{ store Store }

func (h deleteResource) Handle(ctx context.Context, c DeleteResource) (struct{}, error) {
	r := domain.LoadDraftResource(domain.Resource{Kind: c.Kind, Name: c.Name}, c.Version)
	r.Remove(c.By.Name)
	return struct{}{}, h.store.RemoveResource(ctx, r)
}
