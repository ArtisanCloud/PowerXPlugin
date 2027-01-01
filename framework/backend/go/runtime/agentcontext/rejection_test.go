package agentcontext

import (
	"context"
	"testing"

	v1 "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/contract"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type rejectionExample struct {
	Key      string `json:"idempotency_key"`
	Request  v1.Decision
	Response v1.Receipt
}
type rejectionCases struct {
	First struct {
		Request  v1.Proposal
		Response v1.ChangeSet
	}
	All    rejectionExample `json:"reject_all"`
	Some   rejectionExample `json:"reject_some"`
	Replay rejectionExample
}

// Simulate an authority error after the decision, receipt and outbox have all
// been prepared, before the transaction commits.
type interruptedStore struct {
	ContextStore
	interrupt bool
}

func (s *interruptedStore) Transact(ctx context.Context, scope Scope, id, key, hash string, fn func(*State) error) error {
	return s.ContextStore.Transact(ctx, scope, id, key, hash, func(view *State) error {
		if err := fn(view); err != nil {
			return err
		}
		if s.interrupt {
			return Unavailable
		}
		return nil
	})
}

func TestFirstRejection(t *testing.T) {
	for _, test := range []struct {
		name                 string
		partial, confirmRest bool
	}{
		{"all", false, false}, {"some_then_reject", true, false}, {"some_then_confirm", true, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			cases := fixture[rejectionCases](t, "revision-zero")
			require.Equal(t, cases.Some, cases.Replay)
			selected := cases.All
			if test.partial {
				selected = cases.Some
			}
			store := &interruptedStore{ContextStore: NewMemoryStore()}
			r := newRig(t, "airside", store)
			r.open()
			source := decode[v1.Register](t, fixture[map[string]recording](t, "http")["RegisterEvidence"].Body).Source
			r.a.SessionUUID = source.SessionUUID
			r.a.Origin = source.Kind
			r.src = source
			proof := r.evidence()
			proposal := cases.First.Request
			for i := range proposal.Operations {
				proposal.Operations[i].EvidenceUUIDs = []string{proof}
			}
			draft, err := r.m.ProposeChange(r.ctx, r.id, uuid.NewString(), proposal)
			require.NoError(t, err)
			before := r.read()
			require.Zero(t, before.Context.Revision)
			require.Empty(t, before.Revisions)
			require.Len(t, draft.Items, len(cases.First.Response.Items))
			// Map only generated identifiers and timestamps. Preserve and
			// compare every operation, previous value, impact and status.
			ids := map[string]string{}
			expected := selected.Response.Change
			expected.ContextUUID, expected.ChangeUUID, expected.OwnerUUID = r.id, draft.ChangeUUID, r.a.UUID
			expected.ExpiresAt = draft.ExpiresAt
			for i, original := range cases.First.Response.Items {
				ids[original.ItemUUID] = draft.Items[i].ItemUUID
				expected.Items[i].ItemUUID = draft.Items[i].ItemUUID
				expected.Items[i].Operation.EvidenceUUIDs = []string{proof}
			}
			req := selected.Request
			for i, old := range req.ItemUUIDs {
				req.ItemUUIDs[i] = ids[old]
			}
			submit := func() (v1.Receipt, error) { return r.m.DecideChange(r.ctx, r.id, draft.ChangeUUID, selected.Key, req) }
			store.interrupt = true
			_, err = submit()
			require.ErrorIs(t, err, Unavailable)
			require.Equal(t, before, r.read())
			store.interrupt = false
			receipt, err := submit()
			require.NoError(t, err)
			require.True(t, v1.UUID(receipt.ReceiptUUID))
			require.NoError(t, v1.Validate("provider:DecideChange.output", receipt))
			require.Error(t, v1.Validate("provider:SaveManual.output", receipt))
			selected.Response.ReceiptUUID = receipt.ReceiptUUID
			selected.Response.ContextUUID = r.id
			require.Equal(t, selected.Response, receipt)
			after := r.read()
			require.Equal(t, before.Context, after.Context)
			require.Equal(t, before.Slots, after.Slots)
			require.Equal(t, before.Revisions, after.Revisions)
			require.Equal(t, before.Evidence, after.Evidence)
			require.Equal(t, before.Snapshots, after.Snapshots)
			require.Len(t, after.Outbox, len(before.Outbox)+1)
			for _, d := range after.Outbox {
				require.Equal(t, "changeset.changed", d.Event.Type)
				require.Equal(t, &r.a.Principal, d.PrivateTo)
			}
			require.Len(t, after.Replays, len(before.Replays)+1)
			change, err := r.m.GetChange(r.ctx, r.id, draft.ChangeUUID)
			require.NoError(t, err)
			require.Equal(t, *receipt.Change, change)
			replay, err := submit()
			require.NoError(t, err)
			require.Equal(t, receipt, replay)
			require.Equal(t, after, r.read())
			other := req
			other.Action = "confirm"
			_, err = r.m.DecideChange(r.ctx, r.id, draft.ChangeUUID, selected.Key, other)
			require.ErrorIs(t, err, IdempotencyConflict)
			require.Equal(t, after, r.read())

			pending, err := r.m.ListChanges(r.ctx, r.id, PageRequest{}, true)
			require.NoError(t, err)
			if !test.partial {
				require.Empty(t, pending.Items)
				return
			}
			require.Equal(t, []v1.ChangeSet{change}, pending.Items)
			require.Equal(t, "pending", change.Items[0].Status)
			require.Equal(t, "rejected", change.Items[1].Status)
			action := "reject"
			if test.confirmRest {
				action = "confirm"
			}
			remaining := decision(change, action, change.Items[0].ItemUUID)
			next, err := r.m.DecideChange(r.ctx, r.id, change.ChangeUUID, uuid.NewString(), remaining)
			require.NoError(t, err)
			require.EqualValues(t, 3, next.Change.Version)
			require.Equal(t, "rejected", next.Change.Items[1].Status)
			if test.confirmRest {
				require.EqualValues(t, 1, next.Revision)
				require.Len(t, next.RevisionUUIDs, 1)
				require.Len(t, r.read().Revisions, 1)
			} else {
				require.Zero(t, next.Revision)
				require.Empty(t, next.RevisionUUIDs)
				require.Equal(t, before.Slots, r.read().Slots)
				require.Empty(t, r.read().Revisions)
			}
			final := r.read()
			replay, err = submit()
			require.NoError(t, err)
			require.Equal(t, receipt, replay)
			require.Equal(t, final, r.read())
		})
	}
}
