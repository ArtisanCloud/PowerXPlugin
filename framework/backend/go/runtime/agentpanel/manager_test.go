package agentpanel

import (
	"context"
	"encoding/json"
	"testing"

	domain "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext"
	ac "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/contract"
	"github.com/stretchr/testify/require"
)

type testPolicy struct{}

func (testPolicy) Validate(context.Context, domain.Scope, ac.Context, []ac.Operation, map[string]ac.Slot) error {
	return nil
}
func (testPolicy) Impact(context.Context, domain.Scope, ac.Context, map[string]ac.Slot) (domain.Impact, error) {
	return domain.Impact{BusinessVersion: "1"}, nil
}
func (testPolicy) Resolve(context.Context, domain.Scope, ac.Source) (domain.Resolution, error) {
	return domain.Resolution{Fingerprint: "1"}, nil
}

func TestManagerReadBack(t *testing.T) {
	s, r, p := shop(t)
	ctx := t.Context()
	s.Identity.ProjectUUID = uid(900)
	c := p.Panels[0].ContextUUID
	manifest := s.Release.Manifest
	manifest.Panels[0].Scope = "object"
	data, err := json.Marshal(manifest)
	require.NoError(t, err)
	s.Release, err = Parse(data, catalog(t))
	require.NoError(t, err)
	s.Tenant.ManifestDigest = s.Release.Digest
	s.User = nil
	src := manifest.Panels[0].Source
	scope := domain.Scope{ActorUUID: s.Identity.SubjectUUID, Principal: domain.Principal{Kind: "admin_user", UUID: s.Identity.SubjectUUID, SessionKind: r.SessionKind, SessionUUID: r.SessionUUID}, Target: domain.Target{TenantUUID: s.Identity.TenantUUID, Env: s.Identity.Environment, ProjectUUID: s.Identity.ProjectUUID, ContextUUID: c, Authority: "core"}}
	reason := ac.Source{Kind: "manual", Reason: "panel.edit"}
	access := domain.Access{Scope: scope, Origin: "manual", Explicit: true, EditSource: &reason, Allows: func(string, string) bool { return true }}
	manager, err := domain.New(domain.Options{
		Store:     domain.NewMemoryStore(),
		Authorize: func(context.Context, string, string) (domain.Access, error) { return access, nil },
		Definitions: func(context.Context, domain.Scope, string) (domain.Definition, error) {
			return domain.Definition{SkillID: src.SkillID, SkillVersion: src.SkillVersion, Manifest: s.Release.definitions[src]}, nil
		},
		Domain: testPolicy{}, Evidence: testPolicy{},
	})
	require.NoError(t, err)
	_, err = manager.OpenContext(ctx, c, uid(401), ac.Open{SkillID: src.SkillID, DefinitionRevision: src.DefinitionRevision})
	require.NoError(t, err)
	proof, err := manager.RegisterEvidence(ctx, c, uid(402), ac.Register{Source: reason})
	require.NoError(t, err)
	b := ports(&s)
	b.Manager = func(_ context.Context, id Identity, target string) (domain.ContextManager, error) {
		require.Equal(t, s.Identity, id)
		require.Equal(t, c, target)
		return manager, nil
	}
	b.Human = func(_ context.Context, _ Identity) bool { return access.Explicit }
	b.Load = func(ctx context.Context, _ Resolve) (Snapshot, error) {
		current, err := manager.GetContext(ctx, c)
		if err != nil {
			return Snapshot{}, err
		}
		slots, err := manager.ListSlots(ctx, c, domain.PageRequest{})
		if err != nil {
			return Snapshot{}, err
		}
		revs, err := manager.ListRevisions(ctx, c, domain.PageRequest{}, "")
		if err != nil {
			return Snapshot{}, err
		}
		changes, err := manager.ListChanges(ctx, c, domain.PageRequest{}, false)
		if err != nil {
			return Snapshot{}, err
		}
		grants := map[string][]string{}
		for _, slot := range slots.Items {
			grants[slot.Definition.Key] = []string{"read", "history", "source", "set", "update", "save", "propose", "confirm", "reject", "edit"}
		}
		s.Contexts[c] = ContextView{Context: current, Slots: slots.Items, Changes: changes.Items, Revisions: revs.Items, Grants: grants}
		return s, nil
	}
	h, err := NewHosted(b)
	require.NoError(t, err)
	v, err := h.Resolve(ctx, r)
	require.NoError(t, err)
	op := func(k string, val any) ac.Operation {
		return ac.Operation{Action: "set", SlotKey: k, Value: val, ExpectedVersion: 1, EvidenceUUIDs: []string{proof.EvidenceUUID}}
	}
	publish := func(key string, ops ...ac.Operation) (Result, error) {
		return h.Perform(ctx, v.ViewID, v.DefaultPanel, Command{Key: key, Propose: &ac.Proposal{DefinitionRevision: src.DefinitionRevision, Operations: ops}})
	}
	_, err = publish(uid(403), op("in_stock", true))
	require.EqualError(t, err, "forbidden")
	proposed, err := publish(uid(404), op("limit", 10), op("state", "published"))
	require.NoError(t, err)
	draft := proposed.Change
	cmd := Command{ChangeUUID: draft.ChangeUUID, Key: uid(405), Decide: &ac.Decision{ExpectedChangeVersion: draft.Version, ExpectedRevision: 0, Action: "reject", ItemUUIDs: []string{draft.Items[0].ItemUUID}}}
	access.Explicit = false
	_, err = h.Perform(ctx, v.ViewID, v.DefaultPanel, cmd)
	require.EqualError(t, err, "forbidden")
	access.Explicit = true
	first, err := h.Perform(ctx, v.ViewID, v.DefaultPanel, cmd)
	require.NoError(t, err)
	require.Zero(t, first.Receipt.Revision)
	require.Len(t, first.Receipt.Change.Items, 2)
	require.Equal(t, "rejected", first.Receipt.Change.Items[0].Status)
	require.Equal(t, "pending", first.Receipt.Change.Items[1].Status)
	replay, err := h.Perform(ctx, v.ViewID, v.DefaultPanel, cmd)
	require.NoError(t, err)
	require.Equal(t, first, replay)
	view, err := h.ReadContext(ctx, v.ViewID, v.DefaultPanel)
	require.NoError(t, err)
	require.Empty(t, view.Revisions)
	require.Zero(t, view.Context.Revision)

	// A pending-only panel disappears on the last rejection. Its original
	// complete change is still due, with zero fact history and no writes.
	original := s.Release
	manifest.Panels[0].When = []string{"pending_changes"}
	rawPending, err := json.Marshal(manifest)
	require.NoError(t, err)
	s.Release, err = Parse(rawPending, catalog(t))
	require.NoError(t, err)
	s.Tenant.ManifestDigest = s.Release.Digest
	pendingView, err := h.Resolve(ctx, r)
	require.NoError(t, err)
	require.NotEmpty(t, pendingView.Panels)
	last := Command{ChangeUUID: draft.ChangeUUID, Key: uid(406), Decide: &ac.Decision{ExpectedChangeVersion: first.Receipt.Change.Version, ExpectedRevision: 0, Action: "reject", ItemUUIDs: []string{draft.Items[1].ItemUUID}}}
	discarded, err := h.Perform(ctx, pendingView.ViewID, pendingView.DefaultPanel, last)
	require.NoError(t, err)
	require.Zero(t, discarded.Receipt.Revision)
	require.Len(t, discarded.Receipt.Change.Items, 2)
	require.Empty(t, discarded.Receipt.RevisionUUIDs)
	after, err := h.Resolve(ctx, r)
	require.NoError(t, err)
	require.Equal(t, "empty", after.Mode)
	s.Release = original
	s.Tenant.ManifestDigest = original.Digest
	v, err = h.Resolve(ctx, r)
	require.NoError(t, err)
	view, err = h.ReadContext(ctx, v.ViewID, v.DefaultPanel)
	require.NoError(t, err)
	require.Zero(t, view.Context.Revision)
	require.Empty(t, view.Revisions)
	manual := Command{Key: uid(409), Save: &ac.Manual{Proposal: ac.Proposal{DefinitionRevision: src.DefinitionRevision, Operations: []ac.Operation{op("limit", 20)}}, Acknowledged: true}}
	saved, err := h.Perform(ctx, v.ViewID, v.DefaultPanel, manual)
	require.NoError(t, err)
	require.Equal(t, int64(1), saved.Receipt.Revision)
	again, err := h.Perform(ctx, v.ViewID, v.DefaultPanel, manual)
	require.NoError(t, err)
	require.Equal(t, saved, again)
	view, err = h.ReadContext(ctx, v.ViewID, v.DefaultPanel)
	require.NoError(t, err)
	require.Len(t, view.Revisions, 1)
	require.Equal(t, float64(20), view.Slots[0].Value)
	delete(s.Panels, v.DefaultPanel)
	_, err = h.Perform(ctx, v.ViewID, v.DefaultPanel, manual)
	require.Error(t, err)
}
