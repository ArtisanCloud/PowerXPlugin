package agentcontext

import (
	"context"
	"encoding/json"
	"testing"

	v1 "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/contract"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestReplayRequiresCurrentFieldAndRunGrants(t *testing.T) {
	r := newRig(t, "media", NewMemoryStore())
	r.open()
	eid := r.evidence()
	op := r.op("set", 60, eid)
	key := uuid.NewString()
	in := v1.Manual{Proposal: r.proposal(op), Acknowledged: true}
	_, err := r.m.SaveManual(r.ctx, r.id, key, in)
	require.NoError(t, err)
	before := r.read()
	r.a.Allows = func(k, action string) bool { return action != "set" }
	_, err = r.m.SaveManual(r.ctx, r.id, key, in)
	require.ErrorIs(t, err, Forbidden)
	require.Equal(t, before, r.read())
	f := v1.Freeze{ExpectedRevision: 1, DefinitionRevision: in.DefinitionRevision, SlotKeys: []string{op.SlotKey}, RunUUID: uuid.NewString()}
	fk := uuid.NewString()
	_, err = r.m.FreezeRun(r.ctx, r.id, fk, f)
	require.NoError(t, err)
	r.a.AuthorizeRun = func(context.Context, v1.Freeze) error { return Forbidden }
	_, err = r.m.FreezeRun(r.ctx, r.id, fk, f)
	require.ErrorIs(t, err, Forbidden)
	r.a.Allows = func(string, string) bool { return false }
	_, err = r.m.SaveManual(r.ctx, r.id, key, in)
	require.ErrorIs(t, err, NotFound)
}

func TestCursorFilteringAndRollback(t *testing.T) {
	r := newRig(t, "airside", NewMemoryStore())
	r.open()
	first, err := r.m.ListSlots(r.ctx, r.id, PageRequest{Limit: 1})
	require.NoError(t, err)
	require.NotEmpty(t, first.NextCursor)
	q := PageRequest{Limit: 1, Cursor: first.NextCursor}
	second, err := r.m.ListSlots(r.ctx, r.id, q)
	require.NoError(t, err)
	require.Less(t, first.Items[0].SlotUUID, second.Items[0].SlotUUID)
	r.a.Allows = func(k, action string) bool { return k != first.Items[0].Definition.Key }
	_, err = r.m.ListSlots(r.ctx, r.id, q)
	require.ErrorIs(t, err, VersionConflict)
	subset, err := r.m.ListSlots(r.ctx, r.id, PageRequest{Limit: 1})
	require.NoError(t, err)
	require.Empty(t, subset.NextCursor)
	require.Equal(t, second.Items, subset.Items)
	_, err = r.m.ListSlots(r.ctx, r.id, PageRequest{Limit: 101})
	require.ErrorIs(t, err, InvalidRequest)
	r.a.Allows = func(string, string) bool { return true }
	// Exercise partial rejection with a prior revision and revoked proof.
	r.mutate(func(s *State) { s.Context.Revision = 1 })
	eid := r.evidence()
	ops := []v1.Operation{}
	for _, d := range r.def.Manifest.Slots {
		ops = append(ops, v1.Operation{Action: "set", SlotKey: d.Key, Value: 1, ExpectedVersion: 1, Unit: d.Unit, EvidenceUUIDs: []string{eid}})
	}
	d, err := r.m.ProposeChange(r.ctx, r.id, uuid.NewString(), r.proposal(ops...))
	require.NoError(t, err)
	r.mutate(func(s *State) { k := ops[1].SlotKey; slot := s.Slots[k]; slot.Locked = true; s.Slots[k] = slot })
	before := r.read()
	_, err = r.m.DecideChange(r.ctx, r.id, d.ChangeUUID, uuid.NewString(), decision(d, "confirm", d.Items[0].ItemUUID, d.Items[1].ItemUUID))
	require.ErrorIs(t, err, SlotLocked)
	require.Equal(t, before, r.read())
	r.fingerprint = "2"
	receipt, err := r.m.DecideChange(r.ctx, r.id, d.ChangeUUID, uuid.NewString(), decision(d, "reject", d.Items[1].ItemUUID))
	require.NoError(t, err)
	require.Equal(t, "pending", receipt.Change.Items[0].Status)
	require.Empty(t, receipt.RevisionUUIDs)
}

func TestApprovalDriftAndMissingPermit(t *testing.T) {
	r := newRig(t, "media", NewMemoryStore())
	r.open()
	op := r.op("set", 60, r.evidence())
	p := r.proposal(op)
	r.impact.ByKey = map[string][]string{"other": {"effect"}}
	before := r.read()
	_, err := r.m.ProposeChange(r.ctx, r.id, uuid.NewString(), p)
	require.ErrorIs(t, err, ImpactChanged)
	require.Equal(t, before, r.read())

	r.impact.ByKey = nil
	r.impact.ReviewRequired = true
	d, err := r.m.ProposeChange(r.ctx, r.id, uuid.NewString(), p)
	require.NoError(t, err)
	before = r.read()
	confirm := func() error {
		_, err := r.m.DecideChange(r.ctx, r.id, d.ChangeUUID, uuid.NewString(), decision(d, "confirm", d.Items[0].ItemUUID))
		return err
	}
	require.ErrorIs(t, confirm(), ReviewRequired)
	r.impact.ReviewRequired = false
	require.ErrorIs(t, confirm(), ImpactChanged)
	require.Equal(t, before, r.read())

	r.impact.ReviewRequired = true
	r.a.Approve = func(context.Context, v1.ChangeSet, v1.Decision, Impact) error { return nil }
	r.m.opts.Fence = func(context.Context, Scope, string, string, string, func() error) error { return nil }
	require.ErrorIs(t, confirm(), Unavailable)
	require.Equal(t, before, r.read())
	r.m.opts.Fence = func(_ context.Context, _ Scope, _, _, _ string, apply func() error) error { return apply() }
	require.NoError(t, confirm())
	require.EqualValues(t, 1, r.read().Context.Revision)
}

func TestModelIsProposalOnly(t *testing.T) {
	signals := fixture[struct {
		Tool []json.RawMessage `json:"tool"`
	}](t, "signals")
	for _, raw := range signals.Tool {
		v := decode[v1.ModelOutput](t, raw)
		turn := ModelScope{Keys: v.SlotKeys}
		for _, a := range v.Assumptions {
			turn.Keys = append(turn.Keys, a.SlotKey)
		}
		if v.Proposal != nil {
			turn.Supports = func(context.Context, v1.Operation) error { return nil }
			for _, op := range v.Proposal.Operations {
				turn.Keys = append(turn.Keys, op.SlotKey)
			}
			_, err := ValidateModelOutput(t.Context(), raw, turn)
			require.ErrorIs(t, err, Forbidden)
			for _, op := range v.Proposal.Operations {
				turn.EvidenceUUIDs = append(turn.EvidenceUUIDs, op.EvidenceUUIDs...)
			}
		}
		got, e := ValidateModelOutput(t.Context(), raw, turn)
		require.NoError(t, e)
		require.Equal(t, v, got)
	}
	_, err := ValidateModelOutput(t.Context(), []byte(`{"intent":"confirm"}`), ModelScope{})
	require.ErrorIs(t, err, InvalidRequest)
}

func TestErrorCatalog(t *testing.T) {
	for reason := range codes {
		f, err := Failure(reason, "spec", func(r Reason) string { return string(r) })
		require.NoError(t, err)
		require.Equal(t, reason, ReasonOf(&f))
	}
}
