package agentpanel

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	ac "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/contract"
)

// Identity is resolved from the authenticated host on every invocation.
// Epoch changes with authorization, installation or binding changes.
type Identity struct {
	TenantUUID, Environment, InstallationUUID, AgentUUID string
	SubjectUUID, SessionKind, SessionUUID                string
	ProjectUUID, ScenarioUUID, RunUUID                   string
	Epoch                                                string
}

// ContextView is the already authorized 034 view, including only the current
// subject's candidates. Grants contain positive field-level permissions.
type ContextView struct {
	Context   ac.Context          `json:"context"`
	Slots     []ac.Slot           `json:"slots"`
	Changes   []ac.ChangeSet      `json:"changes"`
	Revisions []ac.Revision       `json:"revisions"`
	Grants    map[string][]string `json:"grants"`
	ReadOnly  bool                `json:"readOnly"`
}
type PanelGrant struct {
	// No entry means denied. The host must choose exactly one bound context.
	ContextUUID string
	Columns     map[string][]string // data id -> authorized keys
	Inputs      map[string][]string // action id -> keys allowed for this purpose
	Permissions map[string]bool
}
type Snapshot struct {
	Identity     Identity
	Release      *Publication
	Contexts     map[string]ContextView
	Panels       map[string]PanelGrant
	Active       Source
	Tenant, User *Layout
	AutoTitle    Label
	MayConfigure map[string]bool
}

const AutomaticID = "conditions"

func sourceOf(ctx ac.Context) Source {
	return Source{SkillID: ctx.SkillID, SkillVersion: ctx.SkillVersion, DefinitionRevision: ctx.DefinitionRevision}
}
func (id Identity) bound(c ac.Context) bool {
	if c.TenantUUID != id.TenantUUID || !identifier(c.ContextUUID) {
		return false
	}
	switch c.Owner.Scope {
	case "session":
		return id.SessionUUID != "" && c.Owner.SessionKind == id.SessionKind && c.Owner.SessionUUID == id.SessionUUID
	case "object":
		return identifier(id.ProjectUUID) && id.ProjectUUID == c.Owner.ProjectUUID
	case "scenario":
		return identifier(id.ProjectUUID) && id.ProjectUUID == c.Owner.ProjectUUID && identifier(id.ScenarioUUID) && id.ScenarioUUID == c.Owner.ScenarioUUID
	case "run":
		return identifier(id.RunUUID) && id.RunUUID == c.Owner.RunUUID && identifier(c.Owner.ParentContextUUID)
	default:
		return false
	}
}
func (s Snapshot) usable(id string) (ContextView, bool) {
	grant, ok := s.Panels[id]
	if !ok {
		return ContextView{}, false
	}
	v, ok := s.Contexts[grant.ContextUUID]
	return v, ok && v.Context.ContextUUID == grant.ContextUUID && s.Identity.bound(v.Context)
}

func readable(v ContextView, key string) bool { return slices.Contains(v.Grants[key], "read") }
func pending(v ContextView) bool {
	for _, c := range v.Changes {
		for _, i := range c.Items {
			if i.Status == "pending" {
				return true
			}
		}
	}
	return false
}
func visibleSlots(v ContextView, decl ac.Manifest, auto bool) (map[string]ac.Slot, error) {
	fields := definitions(decl)
	result := map[string]ac.Slot{}
	ids := map[string]bool{}
	for _, s := range v.Slots {
		k := s.Definition.Key
		if !readable(v, k) || s.State == "removed" {
			continue
		}
		d, exists := fields[k]
		if s.Origin == "dynamic" {
			if !auto || !decl.AllowDynamic {
				continue
			}
			if exists || !ac.SafePath(k) || !strings.HasPrefix(k, "custom.") {
				return nil, failure("stale_view")
			}
		} else if s.Origin != "skill" || !exists || !reflect.DeepEqual(d, s.Definition) {
			return nil, failure("stale_view")
		}
		if _, used := result[k]; used || !identifier(s.SlotUUID) || ids[s.SlotUUID] || s.ContextUUID != v.Context.ContextUUID || s.Version < 1 {
			return nil, failure("stale_view")
		}
		if s.State != "confirmed" && s.State != "missing" || s.State == "missing" && s.Value != nil || s.State == "confirmed" && !validValue(s) || s.Version > ac.MaxInteger || ac.Validate("slot.Definition", s.Definition) != nil {
			return nil, failure("invalid_panel")
		}
		if err := validate("Id", k); err != nil {
			return nil, failure("invalid_panel")
		}
		ids[s.SlotUUID] = true
		result[k] = s
	}
	return result, nil
}
func autoPanel(v ContextView, decl ac.Manifest, title Label) (Panel, error) {
	if err := validate("Label", title); err != nil {
		return Panel{}, err
	}
	p := Panel{ID: AutomaticID, Title: title, Scope: v.Context.Owner.Scope, Placement: "tracking", Source: sourceOf(v.Context), When: []string{"available"}, Sections: []Section{}}
	slots, err := visibleSlots(v, decl, true)
	if err != nil {
		return p, err
	}
	ordered := slices.Clone(decl.Slots)
	for _, s := range v.Slots {
		if s.Origin == "dynamic" {
			ordered = append(ordered, s.Definition)
		}
	}
	groups := map[string]int{}
	reservedGroups := map[string]bool{}
	for _, d := range ordered {
		reservedGroups[d.Group] = true
	}
	for _, d := range ordered {
		if _, exists := slots[d.Key]; !exists {
			continue
		}
		i, exists := groups[d.Group]
		if !exists || len(p.Sections[i].Fields) == 64 {
			if len(p.Sections) >= 12 {
				return p, issue("/sections", "limit")
			}
			i = len(p.Sections)
			groups[d.Group] = i
			id := d.Group
			if exists || validate("Id", id) != nil {
				for n := i; ; n++ {
					id = fmt.Sprintf("group-%d", n)
					if !reservedGroups[id] {
						reservedGroups[id] = true
						break
					}
				}
			}
			p.Sections = append(p.Sections, Section{ID: id, Title: Label{"en": d.GroupLabel}, Layout: "key_value", Collapsible: true})
		}
		p.Sections[i].Fields = append(p.Sections[i].Fields, Field{Bind: d.Key, Widget: "auto"})
	}
	return p, nil
}
func (s Snapshot) panelList() ([]Panel, bool, error) {
	if s.Release == nil || !s.Release.intact() {
		return nil, false, failure("invalid_panel")
	}
	if len(s.Release.Manifest.Panels) > 0 {
		return s.Release.Manifest.Panels, false, nil
	}
	v, allowed := s.usable(AutomaticID)
	if !allowed {
		return nil, true, nil
	}
	m, ok := s.Release.definitions[sourceOf(v.Context)]
	if !ok {
		return nil, true, nil
	}
	panel, err := autoPanel(v, m, s.AutoTitle)
	if err != nil {
		return nil, true, err
	}
	return []Panel{panel}, true, nil
}
func canWrite(v ContextView, s ac.Slot) bool {
	if v.ReadOnly || v.Context.Owner.Scope == "run" || s.Locked || !s.Definition.Policy.Editable {
		return false
	}
	grants := v.Grants[s.Definition.Key]
	action := "set"
	if s.State == "confirmed" {
		action = "update"
	}
	if !slices.Contains(s.Definition.Policy.Sources, "manual") || !slices.Contains(grants, action) {
		return false
	}
	return slices.Contains(grants, "propose") || (s.Definition.Policy.Confirmation == "manual_save" && slices.Contains(grants, "save"))
}

type rendered struct {
	panel Panel
	view  PanelView
	model ContextView
	order int64
	bind  map[string]ac.Slot
}

func (s Snapshot) render(p Panel, locale string, auto bool) (*rendered, error) {
	v, ok := s.usable(p.ID)
	if !ok || v.Context.Owner.Scope != p.Scope {
		return nil, nil
	}
	if ac.Validate("context", v.Context) != nil || p.Source != sourceOf(v.Context) {
		return nil, failure("stale_view")
	}
	v.Changes = slices.DeleteFunc(slices.Clone(v.Changes), func(c ac.ChangeSet) bool {
		return c.ContextUUID != v.Context.ContextUUID || c.DefinitionRevision != p.Source.DefinitionRevision || c.OwnerUUID != s.Identity.SubjectUUID
	})
	slots, err := visibleSlots(v, s.Release.definitions[p.Source], auto)
	if err != nil {
		return nil, err
	}
	order, title, disabled, hidden, collapsed := orderFor(p, s.Tenant, s.User)
	if disabled {
		return nil, nil
	}
	rv := PanelView{ID: p.ID, Title: Translate(title, locale), Scope: p.Scope, ContextUUID: v.Context.ContextUUID,
		DefinitionRevision: p.Source.DefinitionRevision, Sections: []SectionView{}, Data: []DataView{}, Actions: []ActionView{}}
	visible := map[string]ac.Slot{}
	unlock := map[string]bool{}
	matched := slices.Contains(p.When, "available") || (p.Source == s.Active && slices.Contains(p.When, "active_skill"))
	for _, g := range p.Sections {
		group := SectionView{ID: g.ID, Title: Translate(g.Title, locale), Layout: g.Layout, Collapsible: g.Collapsible, Collapsed: g.Collapsible && slices.Contains(collapsed, g.ID)}
		for _, f := range g.Fields {
			slot, ok := slots[f.Bind]
			if !ok || slices.Contains(hidden, f.Bind) {
				continue
			}
			w, ok := WidgetFor(slot.Definition, f.Widget)
			if !ok {
				return nil, failure("invalid_panel")
			}
			ro := f.ReadOnly || w == "readonly" || !canWrite(v, slot)
			group.Fields = append(group.Fields, FieldView{Bind: f.Bind, SlotUUID: slot.SlotUUID, Widget: w, ReadOnly: ro})
			visible[f.Bind] = slot
			unlock[f.Bind] = !f.ReadOnly && w != "readonly" && slot.Locked && slot.Definition.Policy.Lockable && slices.Contains(v.Grants[f.Bind], "unlock")
			if slot.State == "confirmed" && slices.Contains(p.When, "has_values") {
				matched = true
			}
		}
		if len(group.Fields) > 0 {
			rv.Sections = append(rv.Sections, group)
		}
	}
	model := subset(v, rv, visible, unlock)
	if !matched && !(slices.Contains(p.When, "pending_changes") && pending(model)) {
		return nil, nil
	}
	skill := s.Release.catalog.lookup(p.Source)
	grant := s.Panels[p.ID]
	for _, d := range p.Data {
		if !grant.Permissions[skill.Queries[d.Capability].Permission] {
			continue
		}
		q := DataView{ID: d.ID, Title: Translate(d.Title, locale), Widget: d.Widget}
		for _, col := range d.Columns {
			if slices.Contains(grant.Columns[d.ID], col.Key) {
				q.Columns = append(q.Columns, ColumnView{Key: col.Key, Title: Translate(col.Title, locale)})
			}
		}
		if len(q.Columns) > 0 {
			rv.Data = append(rv.Data, q)
		}
	}
	for _, a := range p.Actions {
		use, ok := grant.Inputs[a.ID]
		t := skill.target(a)
		if !ok || t == nil || !grant.Permissions[t.Permission] || p.Scope == "run" {
			continue
		}
		ready := true
		for _, in := range a.Inputs {
			_, has := visible[in.Bind]
			if slices.Contains(t.Required, in.Arg) && (!has || !slices.Contains(use, in.Bind)) {
				ready = false
			}
		}
		if ready {
			rv.Actions = append(rv.Actions, ActionView{ID: a.ID, Label: Translate(a.Label, locale)})
		}
	}
	if len(rv.Sections)+len(rv.Data)+len(rv.Actions) == 0 {
		return nil, nil
	}
	return &rendered{p, rv, model, order, visible}, nil
}

// Copy only fields, items and historical records that survive final layout
// filtering. Never mutate the domain adapter's shared read model.
func subset(v ContextView, rv PanelView, visible map[string]ac.Slot, unlock map[string]bool) ContextView {
	out := ContextView{Context: v.Context, ReadOnly: v.ReadOnly || rv.Scope == "run", Grants: map[string][]string{}, Slots: []ac.Slot{}, Changes: []ac.ChangeSet{}, Revisions: []ac.Revision{}}
	trim := func(s ac.Slot) ac.Slot {
		d := s.Definition.Clone()
		d.DependsOn = slices.DeleteFunc(d.DependsOn, func(k string) bool { _, ok := visible[k]; return !ok })
		s.Definition = d
		if !slices.Contains(v.Grants[d.Key], "source") {
			s.EvidenceUUIDs = []string{}
		}
		return s
	}
	for _, g := range rv.Sections {
		for _, f := range g.Fields {
			s := trim(visible[f.Bind])
			out.Slots = append(out.Slots, s)
			allow := []string{}
			for _, op := range v.Grants[f.Bind] {
				unlockOnly := unlock[f.Bind] && (op == "unlock" || op == "save" || op == "propose")
				if op == "read" || op == "history" || op == "source" || (!out.ReadOnly && (!f.ReadOnly || unlockOnly)) {
					allow = append(allow, op)
				}
			}
			out.Grants[f.Bind] = allow
		}
	}
	for _, ch := range v.Changes {
		if ch.ContextUUID != v.Context.ContextUUID || ch.DefinitionRevision != v.Context.DefinitionRevision {
			continue
		}
		items := []ac.Item{}
		for _, it := range ch.Items {
			k := it.Operation.SlotKey
			if _, ok := visible[k]; !ok {
				continue
			}
			if !slices.Contains(v.Grants[k], "source") {
				it.Operation.EvidenceUUIDs = []string{}
			}
			items = append(items, it)
		}
		// A 034 decision must return a complete change. Do not offer a
		// partially visible ChangeSet which would disclose hidden items on commit.
		if len(items) > 0 && len(items) == len(ch.Items) {
			ch.Items = items
			out.Changes = append(out.Changes, ch)
		}
	}
	for _, h := range v.Revisions {
		k := h.Slot.Definition.Key
		if s, ok := visible[k]; !ok || s.SlotUUID != h.Slot.SlotUUID || h.ContextUUID != v.Context.ContextUUID || h.Slot.ContextUUID != v.Context.ContextUUID || !slices.Contains(v.Grants[k], "history") {
			continue
		}
		h.Slot = trim(h.Slot)
		if !slices.Contains(v.Grants[k], "source") {
			h.EvidenceUUIDs = []string{}
		}
		out.Revisions = append(out.Revisions, h)
	}
	return out
}
func (s Snapshot) identityOK(req Resolve) bool {
	id := s.Identity
	return s.Release != nil && s.Release.intact() && id.Epoch != "" && id.Environment != "" && id.InstallationUUID == s.Release.catalog.Installation && identifier(id.SubjectUUID) && identifier(id.TenantUUID) && identifier(id.AgentUUID) && (id.SessionUUID == "" || identifier(id.SessionUUID)) && id.AgentUUID == req.AgentUUID && id.SessionUUID == req.SessionUUID && id.SessionKind == req.SessionKind
}
func (s Snapshot) projection(req Resolve, viewID string) (Projection, map[string]*rendered, error) {
	if validate("Resolve", req) != nil || !identifier(viewID) {
		return Projection{}, nil, failure("invalid_panel")
	}
	if !s.identityOK(req) {
		return Projection{}, nil, failure("forbidden")
	}
	out := Projection{Contract: Contract, Mode: "empty", ManifestDigest: s.Release.Digest, ViewID: viewID, Panels: []PanelView{}}
	views := map[string]*rendered{}
	if req.SessionUUID == "" {
		return out, views, nil
	}
	defs, auto, err := s.panelList()
	if err != nil {
		return Projection{}, nil, err
	}
	if len(defs) == 0 {
		return out, views, nil
	}
	if s.Tenant != nil {
		if s.Tenant.Layer != "tenant" {
			return Projection{}, nil, failure("invalid_panel")
		}
		if s.Tenant.ManifestDigest != out.ManifestDigest {
			for _, item := range s.Tenant.Items {
				if item.Enabled == nil || !*item.Enabled || len(item.HiddenFields) > 0 {
					return out, views, nil
				}
			}
			s.Tenant = nil
		} else if err = CheckLayout(*s.Tenant, out.ManifestDigest, defs); err != nil {
			return Projection{}, nil, err
		}
	}
	if s.User != nil {
		if s.User.Layer != "user" {
			return Projection{}, nil, failure("invalid_panel")
		}
		if s.User.ManifestDigest != out.ManifestDigest {
			s.User = nil
		} else if err = CheckLayout(*s.User, out.ManifestDigest, defs); err != nil {
			return Projection{}, nil, err
		}
	}
	for _, def := range defs {
		v, err := s.render(def, req.Locale, auto)
		if err != nil {
			return Projection{}, nil, err
		}
		if v != nil {
			out.Panels = append(out.Panels, v.view)
			views[def.ID] = v
		}
	}
	if len(out.Panels) > 0 {
		out.Mode = "declared"
		if auto {
			out.Mode = "auto"
		}
		slices.SortFunc(out.Panels, func(a, b PanelView) int {
			if d := views[a.ID].order - views[b.ID].order; d != 0 {
				return int(d)
			}
			return strings.Compare(a.ID, b.ID)
		})
		out.DefaultPanel = chooseDefault(out.Panels, s.Tenant, s.User)
	}
	if err = validate("Projection", out); err != nil {
		return Projection{}, nil, err
	}
	return out, views, nil
}

// Project is shared by standalone authorities and trusted layout previews.
// Only the resulting projection, never Snapshot, is a browser message.
func Project(req Resolve, viewID string, s Snapshot) (Projection, error) {
	v, _, err := s.projection(req, viewID)
	return v, err
}

// CheckProjection replays authorization and layout, including the final
// visibility predicate. A later stale result cannot replace the current view.
func CheckProjection(actual Projection, req Resolve, s Snapshot) error {
	if err := validate("Projection", actual); err != nil {
		return err
	}
	expected, models, err := s.projection(req, actual.ViewID)
	if err != nil {
		return err
	}
	if actual.Mode != expected.Mode {
		return issue("/mode", "mode")
	}
	if actual.ManifestDigest != expected.ManifestDigest {
		return issue("/manifest_digest", "stale")
	}
	if actual.DefaultPanel != expected.DefaultPanel {
		return issue("/default_panel", "default")
	}
	for i, p := range actual.Panels {
		model, ok := models[p.ID]
		if !ok {
			return issue(fmt.Sprintf("/panels/%d", i), "panel")
		}
		for j, g := range p.Sections {
			for k, f := range g.Fields {
				pointer := fmt.Sprintf("/panels/%d/sections/%d/fields/%d", i, j, k)
				slot, ok := model.bind[f.Bind]
				if !ok {
					return issue(pointer+"/bind", "hidden")
				}
				if slot.SlotUUID != f.SlotUUID {
					return issue(pointer+"/slot_uuid", "authority")
				}
				for _, sg := range model.view.Sections {
					for _, sf := range sg.Fields {
						if f.Bind == sf.Bind && f.ReadOnly != sf.ReadOnly {
							return issue(pointer+"/read_only", "authority")
						}
					}
				}
			}
		}
	}
	a, _ := json.Marshal(actual)
	b, _ := json.Marshal(expected)
	if !slices.Equal(a, b) {
		return issue("/panels", "authority")
	}
	return nil
}
