package control

import (
	"context"

	domain "github.com/luminyra/quay/internal/domain/control"
	"github.com/luminyra/writ"
)

// ForgetNode removes a gateway from the list; it reappears when it next
// asks for its configuration.
type ForgetNode struct {
	Acting
	Name string
}

type forgetNode struct{ store Store }

func (h forgetNode) Handle(ctx context.Context, c ForgetNode) (struct{}, error) {
	if err := h.store.ForgetNode(ctx, c.Name); err != nil {
		return struct{}{}, err
	}
	writ.Raise(ctx, domain.NewAudited(domain.Entry{Actor: c.By.Name, Action: "forget_node", Name: c.Name}))
	return struct{}{}, nil
}
