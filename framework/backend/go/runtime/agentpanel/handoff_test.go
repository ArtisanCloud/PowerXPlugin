package agentpanel

import (
	"context"
	"encoding/json"
	ac "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/contract"
	"github.com/stretchr/testify/require"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// The optional output is consumed by scripts/test-agent-panel-client.mjs.
// These are synthetic auth-scoped views, never actual project data.
func TestSDKExchange(t *testing.T) {
	root := os.Getenv("PX_PANEL_EXCHANGE")
	ctx := t.Context()
	for _, name := range []string{"commerce", "media", "auto"} {
		t.Run(name, func(t *testing.T) {
			s, r, expected := shop(t)
			old := expected.Panels[0]
			key := old.ContextUUID
			grant := s.Panels[old.ID]
			model := s.Contexts[key]
			if name != "commerce" {
				var err error
				s.Release, err = Parse(raw(t, name), catalog(t))
				require.NoError(t, err)
				s.User = nil
				s.Tenant = nil
				if name == "auto" {
					s.Panels = map[string]PanelGrant{AutomaticID: grant}
					model.Slots[2].State = "missing"
					model.Slots[2].Value = nil
					model.Grants[model.Slots[2].Definition.Key] = []string{"read", "set", "save"}
				} else {
					panel := s.Release.Manifest.Panels[0]
					src := panel.Source
					s.Active = src
					s.Identity.ProjectUUID = uid(195)
					model.Context.Owner = ac.Owner{Scope: "object", ProjectUUID: s.Identity.ProjectUUID}
					model.Context.SkillID = src.SkillID
					model.Context.SkillVersion = src.SkillVersion
					model.Context.DefinitionRevision = src.DefinitionRevision
					slot := model.Slots[0]
					slot.Definition = s.Release.definitions[src].Slots[0]
					slot.SlotUUID = uid(193)
					model.Slots = []ac.Slot{slot}
					model.Grants = map[string][]string{slot.Definition.Key: {"read", "source", "history", "save", "update"}}
					s.Panels = map[string]PanelGrant{panel.ID: {ContextUUID: key}}
				}
			}
			for i := range model.Slots {
				if model.Slots[i].State == "confirmed" {
					model.Slots[i].EvidenceUUIDs = []string{uid(205 + i)}
				}
			}
			s.Contexts[key] = model
			h, err := NewStandalone(ports(&s))
			require.NoError(t, err)
			resolved, err := h.Resolve(ctx, r)
			require.NoError(t, err)
			require.Len(t, resolved.Panels, 1)
			panel := resolved.Panels[0]
			view, err := h.ReadContext(ctx, resolved.ViewID, panel.ID)
			require.NoError(t, err)
			for _, slot := range view.Slots {
				require.NoError(t, ac.Validate("slot", slot))
			}
			if name == "commerce" {
				expected.ViewID = resolved.ViewID
				require.Equal(t, expected, resolved)
			}
			if name == "auto" {
				require.Equal(t, "auto", resolved.Mode)
				require.Len(t, view.Slots, 3)
				require.Equal(t, "switch", panel.Sections[0].Fields[2].Widget)
			}
			source := sourceOf(view.Context)
			data, err := json.Marshal(map[string]any{"resolve": r, "projection": resolved, "view": view, "allowDynamic": s.Release.definitions[source].AllowDynamic})
			require.NoError(t, err)
			if root != "" {
				require.NoError(t, os.WriteFile(filepath.Join(root, name+".json"), data, 0600))
			}
		})
	}
}

func TestVisibleCandidates(t *testing.T) {
	s, r, want := shop(t)
	key := want.Panels[0].ContextUUID
	p := s.Release.Manifest.Panels[0]
	p.When = []string{"pending_changes"}
	b, err := json.Marshal(Manifest{Contract, Version, s.Release.Manifest.AgentKey, []Panel{p}})
	require.NoError(t, err)
	s.Release, err = Parse(b, catalog(t))
	require.NoError(t, err)
	s.User = nil
	s.Tenant.ManifestDigest = s.Release.Digest
	v := s.Contexts[key]
	candidate := ac.ChangeSet{ChangeUUID: uid(801), ContextUUID: key, Version: 1, OwnerUUID: uid(499), DefinitionRevision: p.Source.DefinitionRevision,
		Items: []ac.Item{{ItemUUID: uid(802), Operation: ac.Operation{SlotKey: "limit", Action: "update", ExpectedVersion: 1, Value: float64(20), EvidenceUUIDs: []string{uid(805)}}, Status: "pending", Impacts: []string{}}}, Origin: "manual", ExpiresAt: "2030-01-01T00:00:00Z"}
	check := func(mode string) {
		v.Changes = []ac.ChangeSet{candidate}
		s.Contexts[key] = v
		projected, err := Project(r, want.ViewID, s)
		require.NoError(t, err)
		require.Equal(t, mode, projected.Mode)
	}
	check("empty")
	candidate.OwnerUUID = s.Identity.SubjectUUID
	check("declared")
	candidate.Items = append(candidate.Items, ac.Item{ItemUUID: uid(803), Operation: ac.Operation{SlotKey: "in_stock", Action: "update"}, Status: "pending"})
	check("empty")
	candidate.Items = candidate.Items[:1]
	v.Grants["limit"] = slices.DeleteFunc(slices.Clone(v.Grants["limit"]), func(g string) bool { return g == "source" })
	check("declared")
	h, _ := NewHosted(ports(&s))
	view, err := h.Resolve(t.Context(), r)
	require.NoError(t, err)
	visible, err := h.ReadContext(t.Context(), view.ViewID, view.DefaultPanel)
	require.NoError(t, err)
	require.Empty(t, visible.Changes[0].Items[0].Operation.EvidenceUUIDs)
	require.NotEmpty(t, candidate.Items[0].Operation.EvidenceUUIDs)
}

func TestScopeAndLayoutBoundaries(t *testing.T) {
	for _, scope := range []string{"scenario", "run"} {
		s, r, want := shop(t)
		key := want.Panels[0].ContextUUID
		p := s.Release.Manifest.Panels[0]
		p.Scope = scope
		p.Actions = nil
		b, err := json.Marshal(Manifest{Contract, Version, s.Release.Manifest.AgentKey, []Panel{p}})
		require.NoError(t, err)
		s.Release, err = Parse(b, catalog(t))
		require.NoError(t, err)
		s.User = nil
		s.Tenant.ManifestDigest = s.Release.Digest
		v := s.Contexts[key]
		if scope == "scenario" {
			s.Identity.ProjectUUID = uid(87)
			s.Identity.ScenarioUUID = uid(88)
			v.Context.Owner = ac.Owner{Scope: scope, ProjectUUID: uid(87), ScenarioUUID: uid(88)}
		} else {
			s.Identity.RunUUID = uid(89)
			v.Context.Owner = ac.Owner{Scope: scope, RunUUID: uid(89), ParentContextUUID: uid(90)}
		}
		s.Contexts[key] = v
		h, err := NewHosted(ports(&s))
		require.NoError(t, err)
		ctx := t.Context()
		pv, err := h.Resolve(ctx, r)
		require.NoError(t, err)
		require.Len(t, pv.Panels, 1)
		cv, err := h.ReadContext(ctx, pv.ViewID, p.ID)
		require.NoError(t, err)
		require.Equal(t, scope == "run", cv.ReadOnly)
		if scope == "run" {
			_, err = h.Perform(ctx, pv.ViewID, p.ID, Command{})
			require.EqualError(t, err, "forbidden")
		}
		s.Identity.RunUUID = ""
		s.Identity.ScenarioUUID = ""
		pv, err = h.Resolve(ctx, r)
		require.NoError(t, err)
		require.Empty(t, pv.Panels)
	}
	s, r, want := shop(t)
	h, _ := NewHosted(ports(&s))
	original, err := h.LoadLayout(t.Context(), r, "tenant")
	require.NoError(t, err)
	original.Items[0].HiddenFields = nil
	require.NotEmpty(t, s.Tenant.Items[0].HiddenFields)
	s.Tenant.ManifestDigest = DigestBytes(nil)
	hidden, err := Project(r, want.ViewID, s)
	require.NoError(t, err)
	require.Empty(t, hidden.Panels)
}

func TestInvalidCatalogAndUnicode(t *testing.T) {
	b := raw(t, "commerce")
	var diagnostic *Issue
	err := Decode("Manifest", replace(t, b, "panels.0.unknown", false), nil)
	require.ErrorAs(t, err, &diagnostic)
	require.Equal(t, "/panels/0/unknown", diagnostic.Pointer)
	require.Error(t, Decode("Label", []byte(`{"en":"\ud800"}`), nil))
	require.NoError(t, Decode("Label", []byte(`{"en":"\ud83d\ude00"}`), nil))
	require.NoError(t, Decode("Label", []byte(`{"en":"\\ud800"}`), nil))
	s, r, want := shop(t)
	id := want.Panels[0].ContextUUID
	v := s.Contexts[id]
	v.Slots[0].Value = false
	s.Contexts[id] = v
	_, err = Project(r, want.ViewID, s)
	require.EqualError(t, err, "invalid_panel")
}

func TestImmutableCapabilities(t *testing.T) {
	s, r, _ := shop(t)
	b := ports(&s)
	b.Query = func(_ context.Context, _ Identity, q QueryRequest) ([]Row, bool, error) {
		q.Binding.Title["en"] = "private"
		q.Binding.Columns[0].Title["en"] = "private"
		return nil, false, nil
	}
	b.Review = func(_ context.Context, _ Identity, input PlanInput) (string, error) {
		delete(input.Target.Args, "limit")
		return uid(42), nil
	}
	h, _ := NewStandalone(b)
	ctx := t.Context()
	v, err := h.Resolve(ctx, r)
	require.NoError(t, err)
	read := fixture[Intent](t, "read")
	read.ViewID = v.ViewID
	_, err = h.Read(ctx, read)
	require.NoError(t, err)
	a := fixture[Intent](t, "prepare")
	a.ViewID = v.ViewID
	_, err = h.Prepare(ctx, a)
	require.EqualError(t, err, "conflict")
	v, err = h.Resolve(ctx, r)
	require.NoError(t, err)
	require.Contains(t, s.Release.catalog.Skills[0].Actions[0].Args, "limit")
}
