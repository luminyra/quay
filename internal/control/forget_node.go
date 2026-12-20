package control

import (
	"context"

	"github.com/luminyra/writ"
)

// ForgetNode removes a gateway from the list; it reappears when it next
// asks for its configuration.
type ForgetNode struct {
	Acting
	Name string
}

type forgetNode struct{ store *Store }

func (h forgetNode) Handle(ctx context.Context, c ForgetNode) (struct{}, error) {
	if err := h.store.forgetNode(ctx, c.Name); err != nil {
		return struct{}{}, err
	}
	writ.Raise(ctx, change(Entry{Actor: c.By.Name, Action: "forget_node", Name: c.Name}))
	return struct{}{}, nil
}
