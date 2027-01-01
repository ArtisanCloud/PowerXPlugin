package agentcontext

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	v1 "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/contract"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func fixture[T any](t *testing.T, name string) T {
	t.Helper()
	b, e := os.ReadFile("testdata/" + name + ".json")
	require.NoError(t, e)
	var v T
	require.NoError(t, json.Unmarshal(b, &v))
	return v
}

type recording struct {
	Body     json.RawMessage `json:"body"`
	Response struct {
		Data json.RawMessage `json:"data"`
	} `json:"response"`
}

func decode[T any](t *testing.T, b json.RawMessage) T {
	t.Helper()
	var v T
	require.NoError(t, json.Unmarshal(b, &v))
	return v
}

type rig struct {
	t           *testing.T
	ctx         context.Context
	m           *Manager
	store       ContextStore
	a           Access
	id          string
	def         Definition
	now         time.Time
	fingerprint string
	impact      Impact
	denial      error
	src         v1.Source
}

func (r *rig) Resolve(_ context.Context, _ Scope, src v1.Source) (Resolution, error) {
	return Resolution{Fingerprint: r.fingerprint}, nil
}

func (r *rig) Validate(context.Context, Scope, v1.Context, []v1.Operation, map[string]v1.Slot) error {
	return nil
}

func (r *rig) Impact(context.Context, Scope, v1.Context, map[string]v1.Slot) (Impact, error) {
	return r.impact, nil
}

func newRig(t *testing.T, name string, store ContextStore) *rig {
	t.Helper()
	u := uuid.NewString()
	id := uuid.NewString()
	r := &rig{t: t, ctx: t.Context(), store: store, id: id, def: Definition{"spec.test", "1.0.0", fixture[v1.Manifest](t, name)}, now: time.Unix(1730000000, 0).UTC(), fingerprint: "1", impact: Impact{BusinessVersion: "1"}, src: v1.Source{Kind: "manual", Reason: "v1"}}
	r.a = Access{Scope: Scope{Target: Target{TenantUUID: uuid.NewString(), Env: "dev", ProjectUUID: uuid.NewString(), ContextUUID: id, Authority: "core"}, Principal: Principal{Kind: "admin_user", UUID: u, SessionKind: "chat", SessionUUID: uuid.NewString()}, ActorUUID: u},
		Origin: "manual", Explicit: true, EditSource: &r.src, Allows: func(string, string) bool { return true }, AuthorizeRun: func(context.Context, v1.Freeze) error { return nil }}
	m, e := New(Options{Store: store, Authorize: func(context.Context, string, string) (Access, error) { return r.a, r.denial },
		Definitions: func(context.Context, Scope, string) (Definition, error) { return r.def, nil }, Evidence: r, Domain: r, Now: func() time.Time { return r.now }})
	require.NoError(t, e)
	r.m = m
	return r
}

func (r *rig) open() v1.Context {
	r.t.Helper()
	c, e := r.m.OpenContext(r.ctx, r.id, uuid.NewString(), v1.Open{SkillID: r.def.SkillID, DefinitionRevision: r.def.Manifest.DefinitionRevision})
	require.NoError(r.t, e)
	return c
}

func (r *rig) evidence() string {
	r.t.Helper()
	e, err := r.m.RegisterEvidence(r.ctx, r.id, uuid.NewString(), v1.Register{Source: r.src})
	require.NoError(r.t, err)
	return e.EvidenceUUID
}

func (r *rig) read() *State {
	r.t.Helper()
	s, e := r.store.Read(r.ctx, r.a.Scope, r.id, nil)
	require.NoError(r.t, e)
	return s
}

func (r *rig) mutate(fn func(*State)) {
	r.t.Helper()
	require.NoError(r.t, r.store.Transact(r.ctx, r.a.Scope, r.id, uuid.NewString(), "fixture", func(s *State) error { fn(s); return nil }))
}

func (r *rig) proposal(ops ...v1.Operation) v1.Proposal {
	st := r.read()
	return v1.Proposal{ExpectedRevision: st.Context.Revision, DefinitionRevision: st.Context.DefinitionRevision, Operations: ops}
}

func (r *rig) save(ops ...v1.Operation) (v1.Receipt, error) {
	r.t.Helper()
	return r.m.SaveManual(r.ctx, r.id, uuid.NewString(), v1.Manual{Proposal: r.proposal(ops...), Acknowledged: true})
}

func (r *rig) op(action string, value any, eid string) v1.Operation {
	s := r.read().Slots[r.def.Manifest.Slots[0].Key]
	op := v1.Operation{Action: action, SlotKey: s.Definition.Key, ExpectedVersion: s.Version, EvidenceUUIDs: []string{eid}, Value: value}
	if value != nil {
		op.Unit = s.Definition.Unit
	}
	return op
}

func decision(d v1.ChangeSet, action string, ids ...string) v1.Decision {
	return v1.Decision{Action: action, ExpectedRevision: d.BaseRevision, ExpectedChangeVersion: d.Version, ItemUUIDs: ids}
}

func TestRecordedFlow(t *testing.T) {
	r := newRig(t, "airside", NewMemoryStore())
	http := fixture[map[string]recording](t, "http")
	c := decode[v1.Context](t, http["GetContext"].Response.Data)
	ev := decode[v1.Evidence](t, http["RegisterEvidence"].Response.Data)
	r.def.SkillID = c.SkillID
	r.id = c.ContextUUID
	r.a.Target = Target{TenantUUID: c.TenantUUID, ContextUUID: c.ContextUUID, ProjectUUID: c.Owner.ProjectUUID, Authority: c.Authority, Env: "dev"}
	r.a.UUID = ev.CapturedBy
	r.a.ActorUUID = ev.CapturedBy
	r.a.SessionUUID = ev.Source.SessionUUID
	r.a.Origin = ev.Source.Kind
	r.open()
	before := decode[v1.Page[v1.Slot]](t, http["ListSlots"].Response.Data)
	r.impact.ByKey = map[string][]string{before.Items[0].Definition.Key: {"capacity"}}
	r.mutate(func(s *State) {
		s.Context = c
		for _, slot := range before.Items {
			s.Slots[slot.Definition.Key] = slot
			e := ev
			e.EvidenceUUID = slot.EvidenceUUIDs[0]
			s.Evidence[e.EvidenceUUID] = EvidenceRecord{e, r.a.Principal, r.fingerprint}
		}
		s.Evidence[ev.EvidenceUUID] = EvidenceRecord{ev, r.a.Principal, r.fingerprint}
	})
	p := decode[v1.Proposal](t, http["ProposeChange"].Body)
	d, err := r.m.ProposeChange(r.ctx, r.id, uuid.NewString(), p)
	require.NoError(t, err)
	require.Equal(t, int64(7), r.read().Context.Revision)
	edit := decode[v1.Edit](t, http["EditChange"].Body)
	edit.ItemUUID = d.Items[1].ItemUUID
	next, err := r.m.EditChange(r.ctx, r.id, d.ChangeUUID, uuid.NewString(), edit)
	require.NoError(t, err)
	require.Equal(t, d.ExpiresAt, next.ExpiresAt)
	require.Equal(t, float64(17), next.Items[1].Operation.Value)
	choice := decode[v1.Decision](t, http["DecideChange"].Body)
	choice.ItemUUIDs = []string{next.Items[0].ItemUUID}
	key := uuid.NewString()
	receipt, err := r.m.DecideChange(r.ctx, r.id, d.ChangeUUID, key, choice)
	require.NoError(t, err)
	require.Equal(t, int64(8), receipt.Revision)
	require.Len(t, receipt.RevisionUUIDs, 1)
	require.Equal(t, "conflicted", receipt.Change.Items[1].Status)
	require.Equal(t, float64(17), receipt.Change.Items[1].Operation.Value)
	require.Len(t, r.read().Outbox, 4)
	again, err := r.m.DecideChange(r.ctx, r.id, d.ChangeUUID, key, choice)
	require.NoError(t, err)
	require.Equal(t, receipt, again)
	require.Len(t, r.read().Outbox, 4)
	revision, err := r.m.GetRevision(r.ctx, r.id, receipt.RevisionUUIDs[0])
	require.NoError(t, err)
	require.Equal(t, float64(90), revision.Slot.Value)
	require.Equal(t, int64(4), revision.Slot.Version)
	frozen := decode[v1.Freeze](t, http["FreezeRun"].Body)
	snapshot, err := r.m.FreezeRun(r.ctx, r.id, uuid.NewString(), frozen)
	require.NoError(t, err)
	require.Equal(t, float64(90), snapshot.Slots[0].Value)
	require.Equal(t, float64(20), snapshot.Slots[1].Value)
	_, err = r.m.DecideChange(r.ctx, r.id, d.ChangeUUID, uuid.NewString(), decision(*receipt.Change, "confirm", next.Items[1].ItemUUID))
	require.ErrorIs(t, err, VersionConflict)
	// Repropose against the new revision, then make sure the run never moves.
	p.Operations = []v1.Operation{next.Items[1].Operation}
	p.ExpectedRevision = 8
	// An old impact map for the first field is not evidence for the new
	// selection. Require recalculation before proposing only the second item.
	unchanged := r.read()
	_, err = r.m.ProposeChange(r.ctx, r.id, uuid.NewString(), p)
	require.ErrorIs(t, err, ImpactChanged)
	require.Equal(t, unchanged, r.read())
	r.impact.ByKey = nil
	retry, err := r.m.ProposeChange(r.ctx, r.id, uuid.NewString(), p)
	require.NoError(t, err)
	_, err = r.m.DecideChange(r.ctx, r.id, retry.ChangeUUID, uuid.NewString(), decision(retry, "confirm", retry.Items[0].ItemUUID))
	require.NoError(t, err)
	snap, err := r.m.GetSnapshot(r.ctx, r.id, snapshot.SnapshotUUID)
	require.NoError(t, err)
	require.Equal(t, snapshot, snap)
	snap, err = r.m.FreezeRun(r.ctx, r.id, uuid.NewString(), frozen)
	require.NoError(t, err)
	require.Equal(t, snapshot, snap)
	r.a.UUID = uuid.NewString()
	r.a.SessionUUID = uuid.NewString()
	current, err := r.m.GetSlot(r.ctx, r.id, before.Items[1].SlotUUID)
	require.NoError(t, err)
	require.Equal(t, float64(17), current.Value)
	require.Len(t, current.EvidenceUUIDs, 1)
	_, err = r.m.GetChange(r.ctx, r.id, d.ChangeUUID)
	require.ErrorIs(t, err, NotFound)
	_, err = r.m.GetEvidence(r.ctx, r.id, ev.EvidenceUUID)
	require.ErrorIs(t, err, NotFound)
	rev, err := r.m.GetRevision(r.ctx, r.id, revision.RevisionUUID)
	require.NoError(t, err)
	require.Empty(t, rev.ChangeUUID)
	require.Empty(t, rev.ItemUUID)
	r.a.Allows = func(k, action string) bool { return k != rev.Slot.Definition.Key }
	_, err = r.m.GetSnapshot(r.ctx, r.id, snapshot.SnapshotUUID)
	require.ErrorIs(t, err, NotFound)
	entries, err := r.m.ListSlots(r.ctx, r.id, PageRequest{})
	require.NoError(t, err)
	require.Len(t, entries.Items, 1)
}

func TestConcurrentDecisionAndRollback(t *testing.T) {
	r := newRig(t, "media", NewMemoryStore())
	r.open()
	eid := r.evidence()
	d, e := r.m.ProposeChange(r.ctx, r.id, uuid.NewString(), r.proposal(r.op("set", 60, eid)))
	require.NoError(t, e)
	key := uuid.NewString()
	in := decision(d, "confirm", d.Items[0].ItemUUID)
	var wg sync.WaitGroup
	start := make(chan struct{})
	var err [2]error
	for i := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err[i] = r.m.DecideChange(r.ctx, r.id, d.ChangeUUID, uuid.NewString(), in)
		}()
	}
	close(start)
	wg.Wait()
	require.True(t, (err[0] == nil) != (err[1] == nil))
	require.True(t, errors.Is(err[0], VersionConflict) || errors.Is(err[1], VersionConflict))
	before := r.read()
	require.Len(t, before.Revisions, 1)
	require.Equal(t, int64(1), before.Context.Revision)
	op := r.op("update", 45, eid)
	bad := op
	bad.SlotKey = "custom.other"
	_, e = r.save(op, bad)
	require.Error(t, e)
	require.Equal(t, before, r.read())
	e = r.store.Transact(r.ctx, r.a.Scope, r.id, key, "fixture", func(s *State) error {
		s.Context.Revision++
		s.Outbox = nil
		delete(s.Slots, op.SlotKey)
		return Unavailable
	})
	require.ErrorIs(t, e, Unavailable)
	require.Equal(t, before, r.read())
	rev := int64(0)
	historical, e := r.store.Read(r.ctx, r.a.Scope, r.id, &rev)
	require.NoError(t, e)
	require.Equal(t, "missing", historical.Slots[op.SlotKey].State)
}

type recorder struct {
	events []Delivery
	fail   bool
}

func (s *recorder) Publish(_ context.Context, d Delivery) error {
	s.events = append(s.events, d)
	if s.fail {
		return Unavailable
	}
	return nil
}

func TestIsolationAndOutbox(t *testing.T) {
	r := newRig(t, "media", NewMemoryStore())
	r.open()
	eid := r.evidence()
	d, e := r.m.ProposeChange(r.ctx, r.id, uuid.NewString(), r.proposal(r.op("set", 60, eid)))
	require.NoError(t, e)
	_, e = r.m.DecideChange(r.ctx, r.id, d.ChangeUUID, uuid.NewString(), decision(d, "confirm", d.Items[0].ItemUUID))
	require.NoError(t, e)
	out := &recorder{fail: true}
	require.ErrorIs(t, Flush(r.ctx, r.store, r.a.Scope, out), Unavailable)
	out.fail = false
	require.NoError(t, Flush(r.ctx, r.store, r.a.Scope, out))
	require.Len(t, out.events, 4)
	require.Equal(t, out.events[0], out.events[1])
	require.NotNil(t, out.events[0].PrivateTo)
	require.Nil(t, out.events[2].PrivateTo)
	require.Empty(t, r.read().Outbox)
	r.a.SessionUUID = uuid.NewString()
	_, e = r.m.GetChange(r.ctx, r.id, d.ChangeUUID)
	require.ErrorIs(t, e, NotFound)
	values, e := r.m.ListSlots(r.ctx, r.id, PageRequest{})
	require.NoError(t, e)
	require.Equal(t, float64(60), values.Items[0].Value)
	r.a.Env = "other"
	_, e = r.m.GetContext(r.ctx, r.id)
	require.ErrorIs(t, e, NotFound)
	r.a.Env = "dev"
	r.a.TenantUUID = uuid.NewString()
	_, e = r.m.GetContext(r.ctx, r.id)
	require.ErrorIs(t, e, NotFound)
}
