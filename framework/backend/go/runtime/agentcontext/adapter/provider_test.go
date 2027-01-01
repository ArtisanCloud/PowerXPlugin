package adapter

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	ac "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext"
	v1 "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/contract"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type resolver struct{}

func (resolver) Resolve(context.Context, ac.Scope, v1.Source) (ac.Resolution, error) {
	return ac.Resolution{Fingerprint: "1"}, nil
}

func TestProviderAndLocal(t *testing.T) {
	data := sample[map[string]pair](t, "provider")
	require.Len(t, data, 16)
	ctx := t.Context()
	def := sample[v1.Manifest](t, "airside")
	c := parse[v1.Context](t, data["GetContext"].Output)
	ev := parse[v1.Evidence](t, data["RegisterEvidence"].Output)
	scope := parse[struct {
		Scope ProviderScope `json:"scope"`
	}](t, data["GetContext"].Input).Scope
	a := ac.Access{Scope: ac.Scope{Target: ac.Target{TenantUUID: c.TenantUUID, Env: "dev", ProjectUUID: c.Owner.ProjectUUID, ContextUUID: c.ContextUUID,
		Authority: c.Authority, BusinessRef: scope.BusinessRef, InstallationUUID: uuid.NewString()},
		Principal: ac.Principal{Kind: "admin_user", UUID: ev.CapturedBy, SessionKind: "chat", SessionUUID: ev.Source.SessionUUID}, ActorUUID: ev.CapturedBy},
		Origin: "conversation", Explicit: true, Allows: func(k, op string) bool { return true }, AuthorizeRun: func(context.Context, v1.Freeze) error { return nil },
		EditSource: &v1.Source{Kind: "manual", Reason: "v1"}}
	store := ac.NewMemoryStore()
	held := false
	o := ac.Options{Store: store, Evidence: resolver{}, Authorize: func(context.Context, string, string) (ac.Access, error) { return a, nil },
		Definitions: func(context.Context, ac.Scope, string) (ac.Definition, error) {
			return ac.Definition{SkillID: c.SkillID, SkillVersion: c.SkillVersion, Manifest: def}, nil
		},
		Fence: func(ctx context.Context, s ac.Scope, op, key, hash string, fn func() error) error {
			p, ok := VerifiedProof(ctx)
			if !ok || s != p.Scope || hash == "" || !v1.UUID(key) {
				return ac.Forbidden
			}
			held = true
			return fn()
		}}
	var corrupt, expired, noHuman bool
	verify := func(_ context.Context, capability, digest string) (Proof, error) {
		op := strings.TrimPrefix(capability, scope.BusinessRef.PluginID+".agent_context.")
		method, ok := v1.Lookup("provider:" + op)
		require.True(t, ok)
		p := Proof{Scope: a.Scope, CallUUID: uuid.NewString(), Capability: capability, Grant: method.Grant, PluginVersion: "1.0.0", InputSHA256: digest, ExpiresAt: time.Now().Add(time.Minute), HumanAction: !noHuman}
		if corrupt {
			p.InputSHA256 = "x"
		}
		if expired {
			p.ExpiresAt = time.Time{}
		}
		return p, nil
	}
	provider, e := NewProvider(scope.BusinessRef.PluginID, "1.0.0", verify, o)
	require.NoError(t, e)
	for op, item := range data {
		name, h, err := provider.Handler(op)
		require.NoError(t, err)
		require.Equal(t, scope.BusinessRef.PluginID+".agent_context."+op, name)
		corrupt = true
		_, err = h(ctx, item.Input)
		require.ErrorIs(t, err, ac.Forbidden)
		corrupt = false
		require.NoError(t, v1.Decode("provider:"+op+".output", item.Output, nil))
	}
	_, _, e = provider.Handler("Invoke")
	require.ErrorIs(t, e, ac.Forbidden)
	_, open, e := provider.Handler("OpenContext")
	require.NoError(t, e)
	noHuman = true
	_, e = open(ctx, data["OpenContext"].Input)
	require.ErrorIs(t, e, ac.Forbidden)
	noHuman = false
	expired = true
	_, e = open(ctx, data["OpenContext"].Input)
	require.ErrorIs(t, e, ac.Forbidden)
	expired = false
	_, e = open(ctx, data["OpenContext"].Input)
	require.NoError(t, e)
	require.True(t, held)
	_, get, _ := provider.Handler("GetContext")
	forged := strings.Replace(string(data["GetContext"].Input), scope.ProjectUUID, uuid.NewString(), 1)
	_, e = get(ctx, []byte(forged))
	require.ErrorIs(t, e, ac.NotFound)
	_, e = get(ctx, []byte(strings.Replace(string(data["GetContext"].Input), v1.Version, "v2", 1)))
	require.ErrorIs(t, e, ac.Unsupported)
	_, e = get(ctx, []byte(strings.Replace(string(data["GetContext"].Input), "{", `{"actor":"x",`, 1)))
	require.ErrorIs(t, e, ac.InvalidRequest)
	response, e := get(ctx, data["GetContext"].Input)
	require.NoError(t, e)
	require.Equal(t, c.ContextUUID, parse[v1.Context](t, response).ContextUUID)
	_, register, _ := provider.Handler("RegisterEvidence")
	response, e = register(ctx, data["RegisterEvidence"].Input)
	require.NoError(t, e)
	inserted := parse[v1.Evidence](t, response)
	require.Equal(t, ev.Source, inserted.Source)
	require.NoError(t, store.Transact(ctx, a.Scope, c.ContextUUID, uuid.NewString(), "fixture", func(s *ac.State) error {
		s.Context = c
		for _, slot := range parse[v1.Page[v1.Slot]](t, data["ListSlots"].Output).Items {
			s.Slots[slot.Definition.Key] = slot
			evidence := ev
			evidence.EvidenceUUID = slot.EvidenceUUIDs[0]
			s.Evidence[evidence.EvidenceUUID] = ac.EvidenceRecord{Value: evidence, Owner: a.Principal, Fingerprint: "1"}
		}
		return nil
	}))
	call := func(op string, ids ...string) json.RawMessage {
		t.Helper()
		_, h, e := provider.Handler(op)
		require.NoError(t, e)
		body := strings.NewReplacer(ids...).Replace(string(data[op].Input))
		out, e := h(ctx, []byte(body))
		require.NoError(t, e, op)
		require.NoError(t, v1.Decode("provider:"+op+".output", out, nil))
		return out
	}
	call("GetSlot")
	call("ListSlots")
	call("GetEvidence", ev.EvidenceUUID, inserted.EvidenceUUID)
	got := parse[v1.ChangeSet](t, call("ProposeChange", ev.EvidenceUUID, inserted.EvidenceUUID))
	ref := parse[v1.ChangeSet](t, data["ProposeChange"].Output)
	call("GetChange", ref.ChangeUUID, got.ChangeUUID)
	call("ListChanges")
	call("EditChange", ref.ChangeUUID, got.ChangeUUID, ref.Items[1].ItemUUID, got.Items[1].ItemUUID, ev.EvidenceUUID, inserted.EvidenceUUID)
	rec := parse[v1.Receipt](t, call("DecideChange", ref.ChangeUUID, got.ChangeUUID, ref.Items[0].ItemUUID, got.Items[0].ItemUUID))
	require.Equal(t, int64(8), rec.Revision)
	call("ListRevisions")
	call("GetRevision", parse[v1.Revision](t, data["GetRevision"].Output).RevisionUUID, rec.RevisionUUIDs[0])
	frozen := parse[v1.Snapshot](t, call("FreezeRun"))
	call("GetSnapshot", parse[v1.Snapshot](t, data["GetSnapshot"].Output).SnapshotUUID, frozen.SnapshotUUID)
	manual := parse[struct {
		Scope ProviderScope `json:"scope"`
		Body  v1.Manual     `json:"body"`
	}](t, data["SaveManual"].Input)
	a.ContextUUID = manual.Scope.ContextUUID
	a.ProjectUUID = manual.Scope.ProjectUUID
	a.BusinessRef = manual.Scope.BusinessRef
	a.Origin = "manual"
	def = sample[v1.Manifest](t, "media")
	op := manual.Body.Operations[0]
	require.NoError(t, store.Transact(ctx, a.Scope, a.ContextUUID, uuid.NewString(), "fixture", func(s *ac.State) error {
		s.Target = a.Target
		s.Manifest = def
		s.Context = v1.Context{ContextUUID: a.ContextUUID, TenantUUID: a.TenantUUID, Owner: v1.Owner{Scope: "object", ProjectUUID: a.ProjectUUID}, Authority: "plugin", DefinitionRevision: def.DefinitionRevision, SkillID: c.SkillID, SkillVersion: c.SkillVersion, Revision: 4}
		eid := op.EvidenceUUIDs[0]
		s.Slots[op.SlotKey] = v1.Slot{SlotUUID: uuid.NewString(), ContextUUID: a.ContextUUID, Definition: def.Slots[0], Origin: "skill", State: "confirmed", Value: 60, Version: 3, EvidenceUUIDs: []string{eid}}
		s.Evidence[eid] = ac.EvidenceRecord{Value: v1.Evidence{ContextUUID: a.ContextUUID, EvidenceUUID: eid, Source: *a.EditSource, CapturedBy: a.UUID}, Owner: a.Principal, Fingerprint: "1"}
		return nil
	}))
	require.Equal(t, int64(5), parse[v1.Receipt](t, call("SaveManual")).Revision)
	// Independent local directory and session, with no host or installation.
	o.Fence = nil
	o.Store = ac.NewMemoryStore()
	_, e = NewProvider(scope.BusinessRef.PluginID, "1.0.0", verify, o)
	require.ErrorIs(t, e, ac.Forbidden)
	a.InstallationUUID = ""
	a.BusinessRef = v1.BusinessRef{}
	a.ContextUUID = uuid.NewString()
	local, e := NewLocal(o)
	require.NoError(t, e)
	_, e = local.OpenContext(ctx, a.ContextUUID, uuid.NewString(), v1.Open{SkillID: c.SkillID, DefinitionRevision: def.DefinitionRevision})
	require.NoError(t, e)
	readLocal, e := local.GetContext(ctx, a.ContextUUID)
	require.NoError(t, e)
	require.Equal(t, "plugin", readLocal.Authority)
	require.Equal(t, a.ContextUUID, readLocal.ContextUUID)
	a.UUID = ""
	_, e = local.GetContext(ctx, a.ContextUUID)
	require.Error(t, e)
}
