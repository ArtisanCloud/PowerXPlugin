package agentcontext

import (
	"context"
	"reflect"
	"slices"
	"time"

	v1 "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/contract"
	"github.com/google/uuid"
)

func (t *transaction) saveDraft(d Draft) {
	t.s.Changes[d.Value.ChangeUUID] = d
	t.event(&d)
}

func (m *Manager) ProposeChange(ctx context.Context, id, key string, in v1.Proposal) (v1.ChangeSet, error) {
	return write(ctx, m, "ProposeChange", id, "", key, "changeset.Proposal", "changeset", in, func(t *transaction) (v1.ChangeSet, error) {
		var zero v1.ChangeSet
		if err := t.expect(in.ExpectedRevision, in.DefinitionRevision); err != nil {
			return zero, err
		}
		p, err := t.project(in.Operations, t.a.Origin)
		if err != nil {
			return zero, err
		}
		c := v1.ChangeSet{ChangeUUID: uuid.NewString(), ContextUUID: id, OwnerUUID: t.a.UUID, Version: 1, BaseRevision: in.ExpectedRevision,
			DefinitionRevision: in.DefinitionRevision, ExpiresAt: timestamp(t.now.Add(30 * time.Minute)), Origin: t.a.Origin}
		for _, op := range in.Operations {
			c.Items = append(c.Items, v1.Item{ItemUUID: uuid.NewString(), Operation: op, Status: "pending", PreviousValue: t.s.Slots[op.SlotKey].Value,
				Impacts: append([]string{}, p.impact.ByKey[op.SlotKey]...)})
		}
		d := Draft{Value: c, Owner: t.a.Principal, BusinessVersion: p.impact.BusinessVersion, ReviewRequired: p.impact.ReviewRequired, EditEvidence: map[string][]string{}}
		t.saveDraft(d)
		return c, nil
	})
}

func (t *transaction) draft(id string, expected, version int64) (Draft, error) {
	d := t.s.Changes[id]
	if !canView(t.a, d) {
		return Draft{}, NotFound
	}
	expires, err := time.Parse(time.RFC3339Nano, d.Value.ExpiresAt)
	if err != nil || !t.now.Before(expires) {
		return Draft{}, Expired
	}
	if d.Value.DefinitionRevision != t.s.Context.DefinitionRevision {
		return Draft{}, DefinitionChanged
	}
	if d.Value.Version != version || expected != t.s.Context.Revision || d.Value.BaseRevision != expected {
		return Draft{}, &Conflict{VersionConflict, t.s.Context.Revision, d.Value.Version}
	}
	return d, nil
}

func (m *Manager) EditChange(ctx context.Context, id, change, key string, in v1.Edit) (v1.ChangeSet, error) {
	return write(ctx, m, "EditChange", id, change, key, "changeset.Edit", "changeset", in, func(t *transaction) (v1.ChangeSet, error) {
		var zero v1.ChangeSet
		d, err := t.draft(change, in.ExpectedRevision, in.ExpectedChangeVersion)
		if err != nil {
			return zero, err
		}
		index := slices.IndexFunc(d.Value.Items, func(it v1.Item) bool { return it.ItemUUID == in.ItemUUID })
		if index < 0 {
			return zero, NotFound
		}
		item := &d.Value.Items[index]
		old, next := item.Operation, in.Operation
		if item.Status != "pending" || old.SlotKey != next.SlotKey || old.Action != next.Action || old.ExpectedVersion != next.ExpectedVersion ||
			!reflect.DeepEqual(old.Definition, next.Definition) || !slices.Equal(old.EvidenceUUIDs, next.EvidenceUUIDs) ||
			old.RevisionUUID == next.RevisionUUID && equalValue(old.Value, next.Value) {
			return zero, InvalidState
		}
		if t.a.EditSource == nil || t.a.EditSource.Kind != "manual" || v1.Validate("evidence.Source", *t.a.EditSource) != nil {
			return zero, Forbidden
		}
		if len(old.EvidenceUUIDs)+len(d.EditEvidence[in.ItemUUID]) >= 16 {
			return zero, PolicyDenied
		}
		item.Operation = next
		ops := []v1.Operation{}
		for _, it := range d.Value.Items {
			if it.Status == "pending" {
				ops = append(ops, it.Operation)
			}
		}
		p, err := t.project(ops, d.Value.Origin)
		if err != nil {
			return zero, err
		}
		if !slices.Contains(p.slots[old.SlotKey].Definition.Policy.Sources, "manual") {
			return zero, PolicyDenied
		}
		proof, err := m.opts.Evidence.Resolve(ctx, t.a.Scope, *t.a.EditSource)
		if err != nil {
			return zero, err
		}
		if proof.Fingerprint == "" {
			return zero, EvidenceStale
		}
		e := v1.Evidence{EvidenceUUID: uuid.NewString(), ContextUUID: id, Source: *t.a.EditSource, CapturedAt: timestamp(t.now), CapturedBy: t.a.UUID, Visibility: "private"}
		t.s.Evidence[e.EvidenceUUID] = EvidenceRecord{e, t.a.Principal, proof.Fingerprint}
		d.EditEvidence[in.ItemUUID] = append(d.EditEvidence[in.ItemUUID], e.EvidenceUUID)
		for i, it := range d.Value.Items {
			if it.Status == "pending" {
				d.Value.Items[i].Impacts = append([]string{}, p.impact.ByKey[it.Operation.SlotKey]...)
			}
		}
		d.BusinessVersion = p.impact.BusinessVersion
		d.ReviewRequired = p.impact.ReviewRequired
		d.Value.Version++
		t.saveDraft(d)
		return d.Value, nil
	})
}

func (m *Manager) DecideChange(ctx context.Context, id, change, key string, in v1.Decision) (v1.Receipt, error) {
	return write(ctx, m, "DecideChange", id, change, key, "changeset.Decision", "receipt", in, func(t *transaction) (v1.Receipt, error) {
		var zero v1.Receipt
		d, err := t.draft(change, in.ExpectedRevision, in.ExpectedChangeVersion)
		if err != nil {
			return zero, err
		}
		selected := []v1.Item{}
		ops := []v1.Operation{}
		for _, it := range d.Value.Items {
			if !slices.Contains(in.ItemUUIDs, it.ItemUUID) {
				continue
			}
			if it.Status != "pending" {
				return zero, InvalidState
			}
			if !t.allows(it.Operation.SlotKey, in.Action) {
				return zero, Forbidden
			}
			selected = append(selected, it)
			ops = append(ops, it.Operation)
		}
		if len(selected) != len(in.ItemUUIDs) {
			return zero, NotFound
		}
		var receipt v1.Receipt
		if in.Action == "confirm" {
			p, err := t.project(ops, d.Value.Origin)
			if err != nil {
				return zero, err
			}
			if p.impact.BusinessVersion != d.BusinessVersion || p.impact.ReviewRequired != d.ReviewRequired {
				return zero, ImpactChanged
			}
			for _, it := range selected {
				if !slices.Equal(it.Impacts, p.impact.ByKey[it.Operation.SlotKey]) {
					return zero, ImpactChanged
				}
				for _, eid := range d.EditEvidence[it.ItemUUID] {
					if _, err := t.evidence(eid); err != nil {
						return zero, err
					}
				}
			}
			if p.impact.ReviewRequired {
				if t.a.Approve == nil {
					return zero, ReviewRequired
				}
				if err = t.a.Approve(ctx, d.Value, in, p.impact); err != nil {
					return zero, err
				}
			}
			receipt, err = t.commit(p, selected, &d)
			if err != nil {
				return zero, err
			}
		} else {
			// Reject never reopens revoked evidence or updates the shared revision.
			receipt = t.receipt()
		}
		for i, it := range d.Value.Items {
			if it.Status != "pending" {
				continue
			}
			if slices.Contains(in.ItemUUIDs, it.ItemUUID) {
				if in.Action == "confirm" {
					d.Value.Items[i].Status = "confirmed"
				} else {
					d.Value.Items[i].Status = "rejected"
				}
			} else if in.Action == "confirm" {
				d.Value.Items[i].Status = "conflicted"
			}
		}
		d.Value.Version++
		t.saveDraft(d)
		receipt.Change = &d.Value
		return receipt, nil
	})
}
