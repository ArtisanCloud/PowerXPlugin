package agentpanel

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	ac "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/contract"
	"github.com/stretchr/testify/require"
)

func uid(i int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", i) }
func raw(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name+".json"))
	require.NoError(t, err)
	return b
}
func fixture[T any](t *testing.T, name string) T {
	t.Helper()
	var x T
	require.NoError(t, json.Unmarshal(raw(t, name), &x))
	return x
}

type sample struct {
	Source  Source
	Context string
	Data    map[string]struct {
		ReadOnly bool
		Columns  []string
	}
	Actions []struct {
		Kind, Target, Action string
		Args                 map[string]string
		Required             []string
	}
	Slots map[string]struct {
		ID     string `json:"slot_uuid"`
		Locked bool
	}
}

func catalog(t *testing.T) Catalog {
	t.Helper()
	samples := fixture[map[string]sample](t, "dependencies")
	c := Catalog{Installation: uid(101)}
	for _, name := range []string{"commerce", "media"} {
		s := samples[name]
		var b []byte
		if name == "media" {
			var err error
			b, err = os.ReadFile("../agentcontext/testdata/media.json")
			require.NoError(t, err)
		} else {
			b = raw(t, "commerce-context")
		}
		d := Skill{Installation: c.Installation, Source: s.Source, Declaration: b, Digest: DigestBytes(b), Queries: map[string]Query{}}
		for id, q := range s.Data {
			d.Queries[id] = Query{c.Installation, "1.0.0", "query.read", q.ReadOnly, q.Columns}
		}
		for _, a := range s.Actions {
			item := Target{Installation: c.Installation, Kind: a.Kind, Target: a.Target, Action: a.Action, Version: "1.0.0", Permission: "plans.prepare", Required: a.Required, Args: map[string]Parameter{}}
			for k, kind := range a.Args {
				item.Args[k] = Parameter{Type: kind}
			}
			d.Actions = append(d.Actions, item)
		}
		c.Skills = append(c.Skills, d)
	}
	return c
}
func shop(t *testing.T) (Snapshot, Resolve, Projection) {
	t.Helper()
	c := catalog(t)
	rel, err := Parse(raw(t, "commerce"), c)
	require.NoError(t, err)
	projection := fixture[Projection](t, "projection")
	tenant, user := fixture[Layout](t, "tenant"), fixture[Layout](t, "user")
	req := fixture[Resolve](t, "resolve")
	id := Identity{TenantUUID: uid(3), SubjectUUID: uid(4), AgentUUID: req.AgentUUID, InstallationUUID: c.Installation, Environment: "test", Epoch: "1", SessionKind: req.SessionKind, SessionUUID: req.SessionUUID}
	p := rel.Manifest.Panels[0]
	ctx := ac.Context{ContextUUID: projection.Panels[0].ContextUUID, TenantUUID: id.TenantUUID, Owner: ac.Owner{Scope: p.Scope, SessionUUID: id.SessionUUID, SessionKind: id.SessionKind}, Authority: "core", DefinitionRevision: p.Source.DefinitionRevision, SkillID: p.Source.SkillID, SkillVersion: p.Source.SkillVersion}
	model := ContextView{Context: ctx, Grants: map[string][]string{}}
	sampleData := fixture[map[string]sample](t, "dependencies")["commerce"]
	for i, d := range rel.definitions[p.Source].Slots {
		row := sampleData.Slots[d.Key]
		model.Slots = append(model.Slots, ac.Slot{SlotUUID: row.ID, ContextUUID: ctx.ContextUUID, Definition: d, Origin: "skill", State: "confirmed", Version: 1, Locked: row.Locked, Value: []any{float64(10), "published", true}[i], EvidenceUUIDs: []string{}, UpdatedAt: "2027-01-01T00:00:00Z"})
		model.Grants[d.Key] = []string{"read", "update", "save", "propose", "confirm", "reject", "source", "history"}
	}
	s := Snapshot{Identity: id, Release: rel, Active: p.Source, Tenant: &tenant, User: &user,
		Contexts: map[string]ContextView{ctx.ContextUUID: model}, Panels: map[string]PanelGrant{p.ID: {
			ContextUUID: ctx.ContextUUID, Columns: map[string][]string{"matches": {"name"}},
			Inputs: map[string][]string{"again": {"limit", "state", "in_stock"}}, Permissions: map[string]bool{"query.read": true, "plans.prepare": true}}},
		AutoTitle: Label{"en": "panel.conditions"}, MayConfigure: map[string]bool{"user": true, "tenant": true}}
	return s, req, projection
}

func replace(t *testing.T, input []byte, path string, next any) []byte {
	var obj any
	require.NoError(t, json.Unmarshal(input, &obj))
	v := obj
	parts := strings.Split(path, ".")
	for _, k := range parts[:len(parts)-1] {
		switch current := v.(type) {
		case map[string]any:
			v = current[k]
		case []any:
			i, err := strconv.Atoi(k)
			require.NoError(t, err)
			v = current[i]
		}
	}
	v.(map[string]any)[parts[len(parts)-1]] = next
	data, err := json.Marshal(obj)
	require.NoError(t, err)
	return data
}

var cases = map[string]string{"commerce": "Manifest", "media": "Manifest", "auto": "Manifest", "tenant": "Layout", "user": "Layout", "projection": "Projection", "empty": "Projection", "resolve": "Resolve", "read": "Intent", "prepare": "Intent", "rows": "Rows", "prepared": "Prepared", "error": "Error"}

func validateExample(t *testing.T, name string, b []byte) error {
	t.Helper()
	kind := cases[name]
	if err := Decode(kind, b, nil); err != nil {
		return err
	}
	s, r, p := shop(t)
	switch kind {
	case "Manifest":
		_, err := Parse(b, catalog(t))
		return err
	case "Layout":
		var l Layout
		_ = json.Unmarshal(b, &l)
		return CheckLayout(l, p.ManifestDigest, s.Release.Manifest.Panels)
	case "Projection":
		var v Projection
		_ = json.Unmarshal(b, &v)
		if name == "empty" {
			s.Panels = nil
		}
		return CheckProjection(v, r, s)
	case "Intent":
		var i Intent
		_ = json.Unmarshal(b, &i)
		return CheckIntent(i, p)
	case "Rows":
		var rows Rows
		_ = json.Unmarshal(b, &rows)
		return CheckRows(rows, fixture[Intent](t, "read"), p, 5)
	case "Prepared":
		var plan Prepared
		_ = json.Unmarshal(b, &plan)
		return CheckPrepared(plan, fixture[Intent](t, "prepare"))
	}
	return nil
}
func TestFrozen(t *testing.T) {
	require.Equal(t, "1.0.2", ac.SchemaVersion)
	for name := range cases {
		t.Run(name, func(t *testing.T) { require.NoError(t, validateExample(t, name, raw(t, name))) })
	}
	neg := fixture[[][]any](t, "invalid")
	require.Len(t, cases, 13)
	require.Len(t, neg, 30)
	for i, row := range neg {
		name, path, reason := row[0].(string), row[1].(string), row[3].(string)
		t.Run(fmt.Sprintf("%02d-%s-%s", i, name, path), func(t *testing.T) {
			err := validateExample(t, name, replace(t, raw(t, name), path, row[2]))
			var diag *Issue
			require.ErrorAs(t, err, &diag)
			require.Equal(t, reason, diag.Reason)
			require.True(t, strings.HasPrefix(diag.Pointer, "/"))
			t.Log(i, diag.Pointer, diag.Reason)
		})
	}
}
func TestPublication(t *testing.T) {
	c := catalog(t)
	s, _, _ := shop(t)
	key := s.Release.Manifest.AgentKey
	b := raw(t, "commerce")
	p, err := Import(key, b, c, nil)
	require.NoError(t, err)
	require.Equal(t, DigestBytes(b), p.Digest)
	_, err = Import(key, append(b, ' '), c, p)
	require.Error(t, err)
	_, err = Import("foreign", b, c, nil)
	require.Error(t, err)
	dir := fstest.MapFS{"agent-panels/" + key + ".json": &fstest.MapFile{Data: b}}
	set, err := Discover(dir, map[string]Catalog{key: c}, nil)
	require.NoError(t, err)
	require.Equal(t, p.Digest, set[key].Digest)
	dir["agent-panels/a.json"] = &fstest.MapFile{Mode: fs.ModeSymlink, Data: []byte(key + ".json")}
	_, err = Discover(dir, map[string]Catalog{key: c}, nil)
	require.Error(t, err)
	for _, bad := range [][]byte{
		[]byte(`{"x":1,"\u0078":2}`), []byte{255}, append(b, 'x'), make([]byte, MaxManifestBytes+1),
		replace(t, b, "panels.0.id", "a.prototype.id"), replace(t, b, "panels.0.id", "constructor"),
	} {
		_, err := Parse(bad, c)
		require.Error(t, err)
	}
	for _, alter := range []func(*Skill){
		func(s *Skill) { s.Installation = uid(1001) },
		func(s *Skill) { s.Digest = DigestBytes(nil) },
		func(s *Skill) { s.Actions[0].Version = "latest" },
		func(s *Skill) { s.Actions[0].Args["limit"] = Parameter{"integer", "kg"} },
		func(s *Skill) { s.Actions[0].Installation = uid(1001) },
	} {
		alt := catalog(t)
		alter(&alt.Skills[0])
		_, err = Parse(b, alt)
		require.Error(t, err)
	}
	require.Equal(t, "a", Translate(Label{"fr": "a", "zh": "b"}, "de"))
	require.Equal(t, "b", Translate(Label{"en": "a", "zh": "b"}, "zh-TW"))
	require.Equal(t, "c", Translate(Label{"zh-CN": "c", "zh": "b"}, "zh-CN"))
}
func TestProjection(t *testing.T) {
	s, req, want := shop(t)
	out, err := Project(req, want.ViewID, s)
	require.NoError(t, err)
	require.Equal(t, want, out)
	id := out.Panels[0].ID
	grant := s.Panels[id]
	// Explicitly selected but unauthorized fields must not activate the panel.
	p := s.Release.Manifest.Panels[0]
	p.When = []string{"pending_changes"}
	b, err := json.Marshal(Manifest{Contract, Version, s.Release.Manifest.AgentKey, []Panel{p}})
	require.NoError(t, err)
	s.Release, err = Parse(b, catalog(t))
	require.NoError(t, err)
	s.Tenant.ManifestDigest = s.Release.Digest
	model := s.Contexts[grant.ContextUUID]
	model.Changes = []ac.ChangeSet{{Items: []ac.Item{{Operation: ac.Operation{SlotKey: "in_stock"}, Status: "pending"}}}}
	s.Contexts[grant.ContextUUID] = model
	out, err = Project(req, want.ViewID, s)
	require.NoError(t, err)
	require.Equal(t, "empty", out.Mode)
	s, req, want = shop(t)
	s.Panels = nil
	out, err = Project(req, want.ViewID, s)
	require.NoError(t, err)
	require.Equal(t, "empty", out.Mode)
	s.Panels = map[string]PanelGrant{AutomaticID: grant}
	s.Tenant = nil
	s.User = nil
	s.Release, err = Legacy("sample", "1.0.0", catalog(t))
	require.NoError(t, err)
	out, err = Project(req, want.ViewID, s)
	require.NoError(t, err)
	require.Equal(t, "auto", out.Mode)
	require.Len(t, out.Panels[0].Sections[0].Fields, 3)
	req.SessionUUID = ""
	req.SessionKind = ""
	s.Identity.SessionKind = ""
	s.Identity.SessionUUID = ""
	out, err = Project(req, want.ViewID, s)
	require.NoError(t, err)
	require.Empty(t, out.Panels)
}
