package agentcontext

import (
	"context"
	"slices"

	v1 "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/contract"
)

// ModelScope is built by the host for this inference only. It deliberately has
// no operation to commit, confirm, reject or execute anything.
type ModelScope struct {
	Keys          []string
	EvidenceUUIDs []string
	// Supports rechecks the proposed value and its cited sources for this turn.
	Supports func(context.Context, v1.Operation) error
}

func ValidateModelOutput(ctx context.Context, raw []byte, turn ModelScope) (v1.ModelOutput, error) {
	var v, zero v1.ModelOutput
	if v1.Decode("tool-calling", raw, &v) != nil {
		return zero, InvalidRequest
	}
	allowed := func(k string) bool { return v1.SafePath(k) && slices.Contains(turn.Keys, k) }
	for _, key := range v.SlotKeys {
		if !allowed(key) {
			return zero, NotFound
		}
	}
	for _, h := range v.Assumptions {
		if !allowed(h.SlotKey) {
			return zero, NotFound
		}
	}
	if v.Proposal != nil {
		if turn.Supports == nil {
			return zero, Forbidden
		}
		for _, op := range v.Proposal.Operations {
			if !allowed(op.SlotKey) {
				return zero, NotFound
			}
			for _, id := range op.EvidenceUUIDs {
				if !slices.Contains(turn.EvidenceUUIDs, id) {
					return zero, Forbidden
				}
			}
			if err := turn.Supports(ctx, op); err != nil {
				return zero, err
			}
		}
	}
	return v, nil
}
