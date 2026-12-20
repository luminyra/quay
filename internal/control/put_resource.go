package control

import "context"

// PutResource creates a resource of the draft, with Version 0, or replaces
// it if Version, the version the editor read, is still its version.
type PutResource struct {
	Acting
	Resource Resource
	Version  int64
}

// Validate decodes the spec as a gateway would, and refuses secrets
// written out.
func (c PutResource) Validate() error {
	r := c.Resource
	if err := CheckSpec(r.Kind, r.Name, r.Spec); err != nil {
		return err
	}
	if problems := secrets(r); len(problems) > 0 {
		return Problems(problems)
	}
	return nil
}

type putResource struct{ store *Store }

func (h putResource) Handle(ctx context.Context, c PutResource) (Item, error) {
	r := loadResource(c.Resource, c.Version)
	r.put(c.By.Name)
	return h.store.saveResource(ctx, r)
}
