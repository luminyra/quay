package control

import "context"

// DeleteResource removes a resource from the draft if Version, the version
// the editor read, is still its version.
type DeleteResource struct {
	Acting
	Kind    Kind
	Name    string
	Version int64
}

// Validate requires the version.
func (c DeleteResource) Validate() error {
	if c.Version <= 0 {
		return badRequest("version is required: the version of the resource you read")
	}
	return nil
}

type deleteResource struct{ store *Store }

func (h deleteResource) Handle(ctx context.Context, c DeleteResource) (struct{}, error) {
	r := loadResource(Resource{Kind: c.Kind, Name: c.Name}, c.Version)
	r.remove(c.By.Name)
	return struct{}{}, h.store.removeResource(ctx, r)
}
