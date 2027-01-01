package agentcontext

import (
	"context"

	v1 "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/contract"
	"github.com/google/uuid"
)

func (m *Manager) FreezeRun(ctx context.Context, id, key string, in v1.Freeze) (v1.Snapshot, error) {
	return write(ctx, m, "FreezeRun", id, "", key, "freeze", "snapshot", in, func(t *transaction) (v1.Snapshot, error) {
		var zero v1.Snapshot
		if t.a.AuthorizeRun == nil {
			return zero, Forbidden
		}
		if err := t.a.AuthorizeRun(ctx, in); err != nil {
			return zero, err
		}
		if old, ok := t.s.Snapshots[in.RunUUID]; ok {
			if !visibleSnapshot(t.a, old) {
				return zero, NotFound
			}
			if old.Revision != in.ExpectedRevision || old.DefinitionRevision != in.DefinitionRevision || len(old.Slots) != len(in.SlotKeys) {
				return zero, IdempotencyConflict
			}
			for i, s := range old.Slots {
				if in.SlotKeys[i] != s.Definition.Key {
					return zero, IdempotencyConflict
				}
				if !t.allows(s.Definition.Key, "execute") {
					return zero, Forbidden
				}
			}
			return old, nil
		}
		if err := t.expect(in.ExpectedRevision, in.DefinitionRevision); err != nil {
			return zero, err
		}
		set := map[string]v1.Slot{}
		ordered := []v1.Slot{}
		for _, k := range in.SlotKeys {
			slot, ok := t.s.Slots[k]
			if !ok || !t.allows(k, "read") {
				return zero, NotFound
			}
			if !t.allows(k, "execute") {
				return zero, Forbidden
			}
			if slot.State != "confirmed" || !validValue(slot.Definition, slot.Value, slot.Definition.Unit) {
				return zero, InvalidState
			}
			for _, eid := range slot.EvidenceUUIDs {
				if _, err := t.evidence(eid); err != nil {
					return zero, err
				}
			}
			set[k] = slot
			ordered = append(ordered, slot)
		}
		for k, slot := range t.s.Slots {
			if _, ok := set[k]; !ok {
				if slot.Definition.Required {
					return zero, PolicyDenied
				}
				continue
			}
			for _, dep := range slot.Definition.DependsOn {
				if _, ok := set[dep]; !ok {
					return zero, PolicyDenied
				}
			}
		}
		if m.opts.Domain != nil {
			if err := m.opts.Domain.Validate(ctx, t.a.Scope, t.s.Context, nil, set); err != nil {
				return zero, err
			}
		}
		v := v1.Snapshot{SnapshotUUID: uuid.NewString(), RunUUID: in.RunUUID, ContextUUID: id, Revision: in.ExpectedRevision,
			DefinitionRevision: in.DefinitionRevision, FrozenAt: timestamp(t.now), Slots: ordered}
		t.s.Snapshots[in.RunUUID] = v
		return v, nil
	})
}
