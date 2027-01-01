package adapter

import (
	"context"

	ac "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext"
)

// NewLocal composes the same manager with the plugin's own authenticated
// project/session directory. It never tries Host credentials or a second store.
func NewLocal(o ac.Options) (*ac.Manager, error) {
	if o.Authorize == nil {
		return nil, ac.Unauthenticated
	}
	resolve := o.Authorize
	o.Authorize = func(ctx context.Context, op, id string) (ac.Access, error) {
		if _, ok := VerifiedProof(ctx); ok {
			return ac.Access{}, ac.Forbidden
		}
		a, err := resolve(ctx, op, id)
		if err != nil {
			return ac.Access{}, err
		}
		if a.Authority != "plugin" || a.Kind != "admin_user" || a.SessionKind != "chat" || a.ActorUUID != a.UUID {
			return ac.Access{}, ac.Forbidden
		}
		return a, nil
	}
	return ac.New(o)
}
