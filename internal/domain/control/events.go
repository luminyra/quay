package control

import "github.com/luminyra/writ"

// Audited is a change that a command made, as a domain event: the commit
// layer writes its entry to the audit log in the command's transaction.
type Audited struct {
	writ.EventMeta
	Entry Entry
}

// NewAudited returns the domain event for the change that e describes, named
// "control.<action>".
func NewAudited(e Entry) *Audited {
	return &Audited{Name: "control." + e.Action, Entry: e}
}
