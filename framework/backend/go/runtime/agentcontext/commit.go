package agentcontext

import (
	"context"
	"slices"

	v1 "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/contract"
	"github.com/google/uuid"
)

func (t *transaction) receipt() v1.Receipt {
	return v1.Receipt{ContextUUID: t.a.ContextUUID, Revision: t.s.Context.Revision, ReceiptUUID: uuid.NewString(), RevisionUUIDs: []string{}}
}

func (t *transaction) commit(p projection, items []v1.Item, d *Draft) (v1.Receipt, error) {
	t.s.Context.Revision++
	receipt := t.receipt()
	for _, item := range items {
		op := item.Operation
		slot := p.slots[op.SlotKey]
		rev := v1.Revision{RevisionUUID: uuid.NewString(), ContextUUID: t.a.ContextUUID, Revision: receipt.Revision,
			ActorUUID: t.a.ActorUUID, Action: op.Action, RestoredFrom: op.RevisionUUID, Slot: slot,
			EvidenceUUIDs: slices.Clone(op.EvidenceUUIDs), CommittedAt: timestamp(t.now)}
		if d != nil {
			rev.ChangeUUID = d.Value.ChangeUUID
			rev.ItemUUID = item.ItemUUID
			if additional := d.EditEvidence[item.ItemUUID]; len(additional) > 0 {
				rev.EvidenceUUIDs = append(rev.EvidenceUUIDs, additional...)
				if op.Action == "set" || op.Action == "update" {
					slot.EvidenceUUIDs = slices.Clone(rev.EvidenceUUIDs)
					rev.Slot = slot
				}
			}
		}
		if v1.Validate("revision", rev) != nil {
			return v1.Receipt{}, InvalidState
		}
		t.s.Slots[op.SlotKey] = slot
		t.s.Revisions = append(t.s.Revisions, rev)
		receipt.RevisionUUIDs = append(receipt.RevisionUUIDs, rev.RevisionUUID)
	}
	t.event(nil)
	return receipt, nil
}

func (m *Manager) SaveManual(ctx context.Context, id, key string, in v1.Manual) (v1.Receipt, error) {
	return write(ctx, m, "SaveManual", id, "", key, "changeset.Manual", "receipt.Manual", in, func(t *transaction) (v1.Receipt, error) {
		var zero v1.Receipt
		if t.a.Origin != "manual" || !in.Acknowledged {
			return zero, Forbidden
		}
		if err := t.expect(in.ExpectedRevision, in.DefinitionRevision); err != nil {
			return zero, err
		}
		p, err := t.project(in.Operations, "manual")
		if err != nil {
			return zero, err
		}
		if p.impact.ReviewRequired {
			return zero, ReviewRequired
		}
		for _, impacts := range p.impact.ByKey {
			if len(impacts) > 0 {
				return zero, ReviewRequired
			}
		}
		items := []v1.Item{}
		for _, op := range in.Operations {
			if p.slots[op.SlotKey].Definition.Policy.Confirmation != "manual_save" {
				return zero, ReviewRequired
			}
			items = append(items, v1.Item{Operation: op})
		}
		return t.commit(p, items, nil)
	})
}
