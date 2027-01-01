// Package storetest is the shared conformance suite for Core and plugin stores.
// The supplied factory must allocate a test-only store and arrange cleanup.
// Never run it on a production/business database.
package storetest

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	ac "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext"
	v1 "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/contract"
	"github.com/google/uuid"
)

type resolver struct{}

func (resolver) Resolve(_ context.Context, _ ac.Scope, src v1.Source) (ac.Resolution, error) {
	return ac.Resolution{Fingerprint: src.Reason}, nil
}

// Run exercises only the public ports. No host, HTTP server or model is used.
func Run(t *testing.T, factory func(*testing.T) ac.ContextStore) {
	t.Helper()
	ctx := t.Context()
	ok := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	store := factory(t)
	id, user, rev := uuid.NewString(), uuid.NewString(), uuid.NewString()
	scope := ac.Scope{Target: ac.Target{TenantUUID: uuid.NewString(), Env: "test", ProjectUUID: uuid.NewString(), ContextUUID: id, Authority: "core"}, ActorUUID: user,
		Principal: ac.Principal{Kind: "admin_user", UUID: user, SessionUUID: uuid.NewString(), SessionKind: "chat"}}
	field := v1.Definition{Key: "field", Label: "spec.field", Type: "boolean", Group: "group", GroupLabel: "spec.group", Required: true,
		Policy: v1.Policy{Editable: true, Clearable: true, Confirmation: "manual_save", Sources: []string{"manual"}}}
	d := ac.Definition{SkillID: "spec.store", SkillVersion: "1.0.0", Manifest: v1.Manifest{Contract: v1.Version, DefinitionRevision: rev, Slots: []v1.Definition{field}}}
	a := ac.Access{Scope: scope, Origin: "manual", Explicit: true, Allows: func(string, string) bool { return true }}
	m, err := ac.New(ac.Options{Store: store, Authorize: func(context.Context, string, string) (ac.Access, error) { return a, nil },
		Definitions: func(context.Context, ac.Scope, string) (ac.Definition, error) { return d, nil }, Evidence: resolver{}, Now: func() time.Time { return time.Unix(1730000000, 0) }})
	ok(err)
	open := v1.Open{SkillID: d.SkillID, DefinitionRevision: rev}
	c, err := m.OpenContext(ctx, id, uuid.NewString(), open)
	ok(err)
	if c.Revision != 0 || c.ContextUUID != id {
		t.Fatal(ac.InvalidState)
	}
	e, err := m.RegisterEvidence(ctx, id, uuid.NewString(), v1.Register{Source: v1.Source{Kind: "manual", Reason: "spec.proof"}})
	ok(err)
	op := v1.Operation{SlotKey: field.Key, Action: "set", Value: false, ExpectedVersion: 1, EvidenceUUIDs: []string{e.EvidenceUUID}}
	v := v1.Manual{Proposal: v1.Proposal{DefinitionRevision: rev, Operations: []v1.Operation{op}}, Acknowledged: true}
	key := uuid.NewString()
	var receipts [2]v1.Receipt
	var failures [2]error
	var wg sync.WaitGroup
	start := make(chan struct{})
	for n := range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); <-start; receipts[n], failures[n] = m.SaveManual(ctx, id, key, v) }()
	}
	close(start)
	wg.Wait()
	ok(failures[0])
	ok(failures[1])
	if receipts[0].ReceiptUUID == "" || receipts[0].ReceiptUUID != receipts[1].ReceiptUUID || receipts[0].Revision != 1 {
		t.Fatal(ac.IdempotencyConflict)
	}
	v.Operations[0].Value = true
	_, err = m.SaveManual(ctx, id, key, v)
	if !errors.Is(err, ac.IdempotencyConflict) {
		t.Fatal(ac.InvalidState)
	}
	err = store.Transact(ctx, scope, id, uuid.NewString(), "spec.rollback", func(st *ac.State) error {
		st.Slots = nil
		st.Revisions = nil
		st.Replays = nil
		st.Outbox = nil
		st.Context.Revision++
		return ac.PolicyDenied
	})
	if !errors.Is(err, ac.PolicyDenied) {
		t.Fatal(ac.InvalidState)
	}
	st, err := store.Read(ctx, scope, id, nil)
	ok(err)
	if len(st.Outbox) != 1 || len(st.Revisions) != 1 || st.Context.Revision != 1 || len(st.Replays) != 3 || st.Slots[field.Key].Value != false {
		t.Fatal(ac.InvalidState)
	}
	st.Slots[field.Key].EvidenceUUIDs[0] = uuid.NewString()
	a.SessionUUID = uuid.NewString()
	slots, err := m.ListSlots(ctx, id, ac.PageRequest{})
	ok(err)
	if len(slots.Items) != 1 || slots.Items[0].EvidenceUUIDs[0] != e.EvidenceUUID || slots.Items[0].Version != 2 {
		t.Fatal(ac.InvalidState)
	}
	zero := int64(0)
	initial, err := store.Read(ctx, scope, id, &zero)
	ok(err)
	if initial.Slots[field.Key].State != "missing" || initial.Context.Revision != 0 {
		t.Fatal(ac.InvalidState)
	}
	a.ProjectUUID = uuid.NewString()
	if _, err = m.GetContext(ctx, id); !errors.Is(err, ac.NotFound) {
		t.Fatal(ac.NotFound)
	}
}
