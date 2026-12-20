package control

import "github.com/luminyra/writ"

// draftResource is a resource of the draft as writ's versioned aggregate.
// Its version is the one the editor read, and the store writes it only
// where the row still has that version, so that two editors cannot
// overwrite each other unawares. The draft as a whole, which publishing
// and rolling back read and replace, is guarded by the lock on the state
// row instead.
type draftResource struct {
	writ.Root
	Resource
	actor string
}

// loadResource returns r as the editor read it, at version; version 0 is a
// resource that does not exist yet.
func loadResource(r Resource, version int64) *draftResource {
	return &draftResource{Root: writ.LoadRoot(string(r.Kind)+"/"+r.Name, version), Resource: r}
}

// put records that actor creates or replaces the resource.
func (r *draftResource) put(actor string) {
	action := "update"
	if r.Version() == 0 {
		action = "create"
	}
	r.actor = actor
	r.Record(change(Entry{Actor: actor, Action: action, Kind: r.Kind, Name: r.Name}))
}

// remove records that actor removes the resource.
func (r *draftResource) remove(actor string) {
	r.actor = actor
	r.Record(change(Entry{Actor: actor, Action: "delete", Kind: r.Kind, Name: r.Name}))
}
