package agentcontext

import (
	"encoding/json"
	"maps"
	"math"
	"slices"
	"strings"

	v1 "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/contract"
	"github.com/google/uuid"
)

func validValue(d v1.Definition, value any, unit string) bool {
	if d.Unit != unit {
		return false
	}
	switch d.Type {
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "string":
		v, ok := value.(string)
		return ok && v != "" && (len(d.Options) == 0 || slices.Contains(d.Options, v))
	case "integer", "number":
		raw, err := json.Marshal(value)
		if err != nil {
			return false
		}
		var n float64
		if value == nil || json.Unmarshal(raw, &n) != nil || math.Abs(n) > v1.MaxInteger {
			return false
		}
		if d.Type == "integer" && math.Trunc(n) != n {
			return false
		}
		return (d.Minimum == nil || n >= *d.Minimum) && (d.Maximum == nil || n <= *d.Maximum)
	}
	return false
}

func equalValue(a, b any) bool {
	x, err := json.Marshal(a)
	if err != nil {
		return false
	}
	y, err := json.Marshal(b)
	return err == nil && string(x) == string(y)
}

type projection struct {
	slots  map[string]v1.Slot
	impact Impact
}

func (t *transaction) project(ops []v1.Operation, origin string) (projection, error) {
	var zero projection
	out := projection{slots: maps.Clone(t.s.Slots)}
	seen := map[string]bool{}
	for _, op := range ops {
		if seen[op.SlotKey] || op.Action == "unlock" && len(ops) != 1 {
			return zero, InvalidState
		}
		seen[op.SlotKey] = true
		s, err := t.apply(op, origin)
		if err != nil {
			return zero, err
		}
		out.slots[op.SlotKey] = s
	}
	defs := []v1.Definition{}
	for _, v := range out.slots {
		if v.State != "removed" {
			defs = append(defs, v.Definition)
		}
	}
	if v1.CheckDefinitions(defs) != nil {
		return zero, PolicyDenied
	}
	// Validate dependencies against the selected projection, never against
	// unselected draft values. A clear may leave an existing result incomplete.
	for _, op := range ops {
		if op.Action != "set" && op.Action != "update" && op.Action != "restore" {
			continue
		}
		checked := map[string]bool{}
		var ready func(string) bool
		ready = func(k string) bool {
			if checked[k] {
				return true
			}
			checked[k] = true
			if out.slots[k].State != "confirmed" || !t.allows(k, "read") {
				return false
			}
			for _, dep := range out.slots[k].Definition.DependsOn {
				if !ready(dep) {
					return false
				}
			}
			return true
		}
		if !ready(op.SlotKey) {
			return zero, PolicyDenied
		}
	}
	if p := t.m.opts.Domain; p != nil {
		projected, err := clone(out.slots)
		if err != nil {
			return zero, err
		}
		operations, err := clone(ops)
		if err != nil {
			return zero, err
		}
		if err = p.Validate(t.ctx, t.a.Scope, t.s.Context, operations, projected); err != nil {
			return zero, err
		}
		out.impact, err = p.Impact(t.ctx, t.a.Scope, t.s.Context, projected)
		if err != nil {
			return zero, err
		}
		if out.impact.BusinessVersion == "" {
			return zero, PolicyDenied
		}
		// Each nonempty impact must belong to a proposed operation. Otherwise
		// the change card would omit consequences of the actual selection.
		for k, effects := range out.impact.ByKey {
			if len(effects) > 0 && !seen[k] {
				return zero, ImpactChanged
			}
		}
	}
	return out, nil
}

func (t *transaction) apply(op v1.Operation, origin string) (v1.Slot, error) {
	var zero v1.Slot
	key := op.SlotKey
	if !t.allows(key, "read") {
		return zero, NotFound
	}
	if !t.allows(key, op.Action) {
		return zero, Forbidden
	}
	s, exists := t.s.Slots[key]
	if !exists {
		if op.Definition == nil {
			return zero, NotFound
		}
		if !t.s.Manifest.AllowDynamic || !strings.HasPrefix(key, "custom.") || op.Definition.Key != key ||
			op.Definition.Required || t.m.opts.Domain == nil {
			return zero, PolicyDenied
		}
		s = v1.Slot{SlotUUID: uuid.NewString(), ContextUUID: t.a.ContextUUID, State: "missing", Definition: op.Definition.Clone(), Origin: "dynamic"}
	} else if op.Definition != nil {
		return zero, InvalidState
	}
	if op.ExpectedVersion != s.Version {
		return zero, &Conflict{VersionConflict, t.s.Context.Revision, s.Version}
	}
	if s.Locked && op.Action != "unlock" {
		return zero, SlotLocked
	}
	if s.State == "removed" && op.Action != "restore" {
		return zero, InvalidState
	}
	d := s.Definition
	p := d.Policy
	if !slices.Contains(p.Sources, origin) {
		return zero, PolicyDenied
	}
	matched := false
	for _, eid := range op.EvidenceUUIDs {
		e, err := t.evidence(eid)
		if err != nil {
			return zero, err
		}
		if !slices.Contains(p.Sources, e.Source.Kind) {
			return zero, PolicyDenied
		}
		if e.Source.Kind == origin {
			if origin == "manual" && e.CapturedBy != t.a.UUID {
				return zero, Forbidden
			}
			matched = true
		} else if origin == "manual" {
			return zero, Forbidden
		}
	}
	if !matched {
		return zero, Forbidden
	}
	switch op.Action {
	case "set", "update":
		if !p.Editable {
			return zero, PolicyDenied
		}
		if op.Action == "set" && s.State != "missing" || op.Action == "update" && s.State != "confirmed" {
			return zero, InvalidState
		}
		if !validValue(d, op.Value, op.Unit) {
			return zero, InvalidValue
		}
		if equalValue(s.Value, op.Value) {
			return zero, InvalidState
		}
		s.Value = op.Value
		s.State = "confirmed"
		s.EvidenceUUIDs = slices.Clone(op.EvidenceUUIDs)
	case "clear":
		if !p.Clearable {
			return zero, PolicyDenied
		}
		if s.State != "confirmed" {
			return zero, InvalidState
		}
		s.State = "missing"
		s.Value = nil
		s.EvidenceUUIDs = []string{}
	case "remove":
		if s.Origin != "dynamic" || d.Required || !p.Removable {
			return zero, PolicyDenied
		}
		s.State = "removed"
		s.Value = nil
		s.EvidenceUUIDs = []string{}
	case "lock":
		if !p.Lockable {
			return zero, PolicyDenied
		}
		s.Locked = true
	case "unlock":
		if !s.Locked {
			return zero, InvalidState
		}
		s.Locked = false
	case "restore":
		if !p.Editable {
			return zero, PolicyDenied
		}
		var target *v1.Revision
		for i, r := range t.s.Revisions {
			if op.RevisionUUID == r.RevisionUUID && s.SlotUUID == r.Slot.SlotUUID && r.Slot.State == "confirmed" {
				target = &t.s.Revisions[i]
				break
			}
		}
		if target == nil || equalValue(s.Value, target.Slot.Value) {
			return zero, InvalidState
		}
		if !validValue(d, target.Slot.Value, target.Slot.Definition.Unit) {
			return zero, InvalidValue
		}
		for _, eid := range target.Slot.EvidenceUUIDs {
			e, err := t.evidence(eid)
			if err != nil {
				return zero, err
			}
			if !slices.Contains(p.Sources, e.Source.Kind) {
				return zero, PolicyDenied
			}
		}
		s.State = "confirmed"
		s.Value = target.Slot.Value
		s.EvidenceUUIDs = slices.Clone(target.Slot.EvidenceUUIDs)
	default:
		return zero, InvalidRequest
	}
	s.Version++
	s.UpdatedAt = timestamp(t.now)
	if v1.Validate("slot", s) != nil {
		return zero, InvalidState
	}
	return s, nil
}
