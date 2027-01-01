package agentcontext

import (
	"testing"
	"time"

	v1 "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/contract"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestDynamicRemovalRestoreHistory(t *testing.T) {
	r := newRig(t, "media", NewMemoryStore())
	r.open()
	op := fixture[[]v1.Operation](t, "operations")[0]
	original := r.evidence()
	op.EvidenceUUIDs = []string{original}
	added, err := r.save(op)
	require.NoError(t, err)
	slot := r.read().Slots[op.SlotKey]
	require.EqualValues(t, 1, slot.Version)
	require.Equal(t, "dynamic", slot.Origin)
	proof := r.evidence()
	_, err = r.save(v1.Operation{Action: "remove", SlotKey: op.SlotKey, ExpectedVersion: 1, EvidenceUUIDs: []string{proof}})
	require.NoError(t, err)
	page, err := r.m.ListSlots(r.ctx, r.id, PageRequest{})
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	require.NotEqual(t, slot.SlotUUID, page.Items[0].SlotUUID)
	removed, err := r.m.GetSlot(r.ctx, r.id, slot.SlotUUID)
	require.NoError(t, err)
	require.Equal(t, "removed", removed.State)
	require.Nil(t, removed.Value)
	_, err = r.save(op)
	require.ErrorIs(t, err, InvalidState)
	require.EqualValues(t, 2, r.read().Context.Revision)
	restored, err := r.save(v1.Operation{Action: "restore", SlotKey: op.SlotKey, ExpectedVersion: 2, RevisionUUID: added.RevisionUUIDs[0], EvidenceUUIDs: []string{proof}})
	require.NoError(t, err)
	rev, err := r.m.GetRevision(r.ctx, r.id, restored.RevisionUUIDs[0])
	require.NoError(t, err)
	require.EqualValues(t, 3, rev.Revision)
	require.EqualValues(t, 3, rev.Slot.Version)
	require.Equal(t, slot.SlotUUID, rev.Slot.SlotUUID)
	require.Equal(t, slot.Value, rev.Slot.Value)
	require.Equal(t, added.RevisionUUIDs[0], rev.RestoredFrom)
	require.Equal(t, []string{original}, rev.Slot.EvidenceUUIDs)
	require.Equal(t, []string{proof}, rev.EvidenceUUIDs)

	for i, state := range []string{"", "confirmed", "removed", "confirmed"} {
		revision := int64(i)
		old, err := r.store.Read(r.ctx, r.a.Scope, r.id, &revision)
		require.NoError(t, err)
		require.Equal(t, state, old.Slots[op.SlotKey].State)
		require.Empty(t, old.Evidence)
	}
}

func TestTwoSessionsAndDelegatedActor(t *testing.T) {
	r := newRig(t, "media", NewMemoryStore())
	r.a.ActorUUID = uuid.NewString()
	initial := r.open()
	owner := r.a
	set := r.op("set", 60, r.evidence())
	change, err := r.m.ProposeChange(r.ctx, r.id, uuid.NewString(), r.proposal(set))
	require.NoError(t, err)
	r.a.SessionUUID = uuid.NewString()
	other := r.a
	require.Equal(t, initial, r.open())
	_, err = r.m.DecideChange(r.ctx, r.id, change.ChangeUUID, uuid.NewString(), decision(change, "confirm", change.Items[0].ItemUUID))
	require.ErrorIs(t, err, NotFound)
	require.Zero(t, r.read().Context.Revision)
	_, err = r.m.GetEvidence(r.ctx, r.id, set.EvidenceUUIDs[0])
	require.ErrorIs(t, err, NotFound)
	r.a = owner
	receipt, err := r.m.DecideChange(r.ctx, r.id, change.ChangeUUID, uuid.NewString(), decision(change, "confirm", change.Items[0].ItemUUID))
	require.NoError(t, err)
	r.a = other
	shared, err := r.m.GetRevision(r.ctx, r.id, receipt.RevisionUUIDs[0])
	require.NoError(t, err)
	require.Equal(t, owner.ActorUUID, shared.ActorUUID)
	require.Empty(t, shared.ChangeUUID)
	require.Empty(t, shared.ItemUUID)
	require.EqualValues(t, 60, shared.Slot.Value)
	private, err := r.m.ProposeChange(r.ctx, r.id, uuid.NewString(), r.proposal(r.op("update", 45, r.evidence())))
	require.NoError(t, err)
	r.now = r.now.Add(30 * time.Minute)
	pending, err := r.m.ListChanges(r.ctx, r.id, PageRequest{}, true)
	require.NoError(t, err)
	require.Empty(t, pending.Items)
	expired, err := r.m.GetChange(r.ctx, r.id, private.ChangeUUID)
	require.NoError(t, err)
	require.Equal(t, "expired", expired.Items[0].Status)
	_, err = r.m.DecideChange(r.ctx, r.id, private.ChangeUUID, uuid.NewString(), decision(private, "confirm", private.Items[0].ItemUUID))
	require.ErrorIs(t, err, Expired)
	second, err := r.save(r.op("update", 45, r.evidence()))
	require.NoError(t, err)
	r.a = owner
	updated, err := r.m.GetSlot(r.ctx, r.id, shared.Slot.SlotUUID)
	require.NoError(t, err)
	require.EqualValues(t, 45, updated.Value)
	require.EqualValues(t, 2, second.Revision)
	require.Equal(t, updated.ContextUUID, initial.ContextUUID)
	_, err = r.m.GetChange(r.ctx, r.id, private.ChangeUUID)
	require.ErrorIs(t, err, NotFound)
}
