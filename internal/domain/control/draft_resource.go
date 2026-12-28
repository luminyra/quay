package control

import "github.com/luminyra/writ"

// DraftResource is a resource of the draft as writ's versioned aggregate.
// Its version is the one the editor read, and the store writes it only
// where the row still has that version, so that two editors cannot
// overwrite each other unawares. The draft as a whole, which publishing
// and rolling back read and replace, is guarded by the lock on the state
// row instead.
type DraftResource struct {
	writ.Root
	Resource
	actor string
}

// LoadDraftResource returns r as the editor read it, at version; version 0 is a
// resource that does not exist yet.
func LoadDraftResource(r Resource, version int64) *DraftResource {
	return &DraftResource{Root: writ.LoadRoot(string(r.Kind)+"/"+r.Name, version), Resource: r}
}

// Actor returns the actor who modified or removed the draft resource.
func (r *DraftResource) Actor() string { return r.actor }

// Put records that actor creates or replaces the resource.
func (r *DraftResource) Put(actor string) {
	action := "update"
	if r.Version() == 0 {
		action = "create"
	}
	r.actor = actor
	r.Record(NewAudited(Entry{Actor: actor, Action: action, Kind: r.Kind, Name: r.Name}))
}

// Remove records that actor removes the resource.
func (r *DraftResource) Remove(actor string) {
	r.actor = actor
	r.Record(NewAudited(Entry{Actor: actor, Action: "delete", Kind: r.Kind, Name: r.Name}))
}
