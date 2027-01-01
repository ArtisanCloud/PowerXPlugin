package agentpanel

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	ac "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/contract"
)

func intentPanel(in Intent, v Projection) (PanelView, error) {
	if err := validate("Intent", in); err != nil {
		return PanelView{}, err
	}
	if in.ViewID != v.ViewID {
		return PanelView{}, issue("/view_id", "stale")
	}
	for _, p := range v.Panels {
		if p.ID != in.PanelID {
			continue
		}
		if in.Kind == "read" && slices.ContainsFunc(p.Data, func(d DataView) bool { return d.ID == in.ItemID }) {
			return p, nil
		}
		if in.Kind == "prepare" && p.Scope != "run" && slices.ContainsFunc(p.Actions, func(a ActionView) bool { return a.ID == in.ItemID }) {
			return p, nil
		}
		return PanelView{}, issue("/item_id", "intent")
	}
	return PanelView{}, issue("/panel_id", "panel")
}
func CheckIntent(in Intent, projection Projection) error {
	_, err := intentPanel(in, projection)
	return err
}
func CheckPrepared(out Prepared, request Intent) error {
	if err := validate("Prepared", out); err != nil {
		return err
	}
	if validate("Intent", request) != nil || !identifier(out.PlanUUID) || request.Kind != "prepare" || out.ViewID != request.ViewID || out.PanelID != request.PanelID || out.ItemID != request.ItemID {
		return issue("/view_id", "stale")
	}
	return nil
}
func CheckRows(rows Rows, in Intent, v Projection, limit int64) error {
	if err := validate("Rows", rows); err != nil {
		return err
	}
	if in.Kind != "read" || in.ViewID != rows.ViewID || in.PanelID != rows.PanelID || in.ItemID != rows.ItemID {
		return issue("/view_id", "stale")
	}
	panel, err := intentPanel(in, v)
	if err != nil {
		return err
	}
	if int64(len(rows.Rows)) > limit {
		return issue("/rows", "limit")
	}
	cols := map[string]bool{}
	for _, view := range panel.Data {
		if view.ID == in.ItemID {
			for _, col := range view.Columns {
				cols[col.Key] = true
			}
		}
	}
	for i, row := range rows.Rows {
		for k, val := range row {
			p := fmt.Sprintf("/rows/%d/%s", i, pointer(k))
			if !cols[k] {
				return issue(p, "column")
			}
			if s, ok := val.(string); ok && strings.Contains(s, "<") && strings.Contains(s, ">") {
				return issue(p, "text")
			}
		}
	}
	return nil
}

// QueryRequest and PlanInput are for trusted in-process callbacks only. The
// browser Intent supplies neither a target nor arbitrary arguments.
type QueryRequest struct {
	Binding    Data
	Capability Query
	Columns    []string
}
type PlanInput struct {
	Target                          Target
	Arguments                       map[string]any
	ContextUUID, DefinitionRevision string
	Revision                        int64
	Versions                        map[string]int64
}

func (r *rendered) query(id string, skill *Skill) (QueryRequest, error) {
	for _, data := range r.panel.Data {
		if data.ID != id {
			continue
		}
		for _, view := range r.view.Data {
			if view.ID != id {
				continue
			}
			cols := make([]string, 0, len(view.Columns))
			for _, col := range view.Columns {
				cols = append(cols, col.Key)
			}
			q := skill.Queries[data.Capability]
			q.Columns = slices.Clone(cols)
			data.Title = maps.Clone(data.Title)
			data.Columns = slices.DeleteFunc(slices.Clone(data.Columns), func(col Column) bool { return !slices.Contains(cols, col.Key) })
			for i := range data.Columns {
				data.Columns[i].Title = maps.Clone(data.Columns[i].Title)
			}
			return QueryRequest{data, q, cols}, nil
		}
	}
	return QueryRequest{}, failure("forbidden")
}

func (r *rendered) plan(id string, skill *Skill, grant PanelGrant) (PlanInput, error) {
	for _, a := range r.panel.Actions {
		if a.ID != id {
			continue
		}
		t := skill.target(a)
		if t == nil || r.view.Scope == "run" || !grant.Permissions[t.Permission] {
			return PlanInput{}, failure("forbidden")
		}
		out := PlanInput{Target: *t, Arguments: map[string]any{}, ContextUUID: r.view.ContextUUID,
			DefinitionRevision: r.view.DefinitionRevision, Revision: r.model.Context.Revision, Versions: map[string]int64{}}
		out.Target.Args = maps.Clone(t.Args)
		out.Target.Required = slices.Clone(t.Required)
		for _, b := range a.Inputs {
			s, ok := r.bind[b.Bind]
			if !ok || s.State != "confirmed" || s.Value == nil || !slices.Contains(grant.Inputs[id], b.Bind) {
				continue
			}
			param := t.Args[b.Arg]
			if param.Type != s.Definition.Type || param.Unit != s.Definition.Unit || !validValue(s) {
				return PlanInput{}, failure("incomplete_input")
			}
			out.Arguments[b.Arg] = s.Value
			out.Versions[s.SlotUUID] = s.Version
		}
		for _, key := range t.Required {
			if _, ok := out.Arguments[key]; !ok {
				return PlanInput{}, failure("incomplete_input")
			}
		}
		return out, nil
	}
	return PlanInput{}, failure("forbidden")
}
func validValue(s ac.Slot) bool {
	d := s.Definition
	switch d.Type {
	case "boolean":
		_, ok := s.Value.(bool)
		return ok
	case "string":
		v, ok := s.Value.(string)
		return ok && strings.TrimSpace(v) != "" && (len(d.Options) == 0 || slices.Contains(d.Options, v))
	case "number", "integer":
		b, err := json.Marshal(s.Value)
		if err != nil {
			return false
		}
		var n float64
		if json.Unmarshal(b, &n) != nil || n > ac.MaxInteger || n < -ac.MaxInteger || d.Type == "integer" && float64(int64(n)) != n {
			return false
		}
		return (d.Minimum == nil || n >= *d.Minimum) && (d.Maximum == nil || n <= *d.Maximum)
	}
	return false
}
