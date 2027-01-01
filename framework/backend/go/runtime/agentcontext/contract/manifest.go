package contract

import (
	"encoding/json"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

type Manifest struct {
	Contract            string       `json:"contract" yaml:"contract"`
	DefinitionRevision  string       `json:"definition_revision" yaml:"definition_revision"`
	AllowDynamic        bool         `json:"allow_dynamic" yaml:"allow_dynamic"`
	ValidatorCapability string       `json:"validator_capability,omitempty" yaml:"validator_capability,omitempty"`
	Slots               []Definition `json:"slots" yaml:"slots"`
}

type Definition struct {
	Key        string   `json:"key" yaml:"key"`
	Label      string   `json:"label" yaml:"label"`
	Group      string   `json:"group" yaml:"group"`
	GroupLabel string   `json:"group_label" yaml:"group_label"`
	Type       string   `json:"type" yaml:"type"`
	Required   bool     `json:"required" yaml:"required"`
	Policy     Policy   `json:"policy" yaml:"policy"`
	Labels     []string `json:"labels,omitempty" yaml:"labels,omitempty"`
	DependsOn  []string `json:"depends_on,omitzero" yaml:"depends_on,omitempty"`
	Unit       string   `json:"unit,omitempty" yaml:"unit,omitempty"`
	Minimum    *float64 `json:"minimum,omitempty" yaml:"minimum,omitempty"`
	Maximum    *float64 `json:"maximum,omitempty" yaml:"maximum,omitempty"`
	Options    []string `json:"options,omitempty" yaml:"options,omitempty"`
}

type Policy struct {
	Editable     bool     `json:"editable" yaml:"editable"`
	Clearable    bool     `json:"clearable" yaml:"clearable"`
	Removable    bool     `json:"removable" yaml:"removable"`
	Lockable     bool     `json:"lockable" yaml:"lockable"`
	Confirmation string   `json:"confirmation" yaml:"confirmation"`
	Sources      []string `json:"sources" yaml:"sources"`
}

func (m *Manifest) UnmarshalJSON(b []byte) error {
	type plain Manifest
	var p plain
	if err := Decode("skill-manifest", b, &p); err != nil {
		return err
	}
	v := Manifest(p)
	if err := v.check(); err != nil {
		return err
	}
	*m = v
	return nil
}

// YAML's omitempty drops both a missing slice and an explicitly empty one.
// Use the JSON field-presence rules for the whole extension on export.
func (m Manifest) MarshalYAML() (any, error) {
	data, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	var fields map[string]any
	if err = json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	return fields, nil
}

func (m *Manifest) UnmarshalYAML(n *yaml.Node) error {
	var v map[string]any
	if err := n.Decode(&v); err != nil {
		return err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return m.UnmarshalJSON(b)
}

func (m Manifest) Clone() Manifest {
	m.Slots = slices.Clone(m.Slots)
	for i, d := range m.Slots {
		m.Slots[i] = d.Clone()
	}
	return m
}

func (d Definition) Clone() Definition {
	d.Policy.Sources = slices.Clone(d.Policy.Sources)
	d.DependsOn = slices.Clone(d.DependsOn)
	d.Labels = slices.Clone(d.Labels)
	d.Options = slices.Clone(d.Options)
	if d.Minimum != nil {
		v := *d.Minimum
		d.Minimum = &v
	}
	if d.Maximum != nil {
		v := *d.Maximum
		d.Maximum = &v
	}
	return d
}

func (m Manifest) Validate() error {
	if err := Validate("skill-manifest", m); err != nil {
		return err
	}
	return m.check()
}

func (m Manifest) check() error {
	for _, d := range m.Slots {
		if d.Key == "custom" || strings.HasPrefix(d.Key, "custom.") {
			return ErrInvalid
		}
	}
	return CheckDefinitions(m.Slots)
}

func SafePath(key string) bool {
	for _, part := range strings.Split(key, ".") {
		if part == "" || part == "constructor" || part == "__proto__" || part == "prototype" || strings.Trim(part, "0123456789") == "" {
			return false
		}
	}
	return true
}

// CheckDefinitions also checks the final projected graph after dynamic edits.
func CheckDefinitions(defs []Definition) error {
	if len(defs) > 256 {
		return ErrInvalid
	}
	graph := map[string][]string{}
	for _, d := range defs {
		if !SafePath(d.Key) || d.Minimum != nil && d.Maximum != nil && *d.Minimum > *d.Maximum {
			return ErrInvalid
		}
		for k := range graph {
			if d.Key == k || strings.HasPrefix(k, d.Key+".") || strings.HasPrefix(d.Key, k+".") {
				return ErrInvalid
			}
		}
		graph[d.Key] = d.DependsOn
	}
	marks := map[string]int{}
	var visit func(string) bool
	visit = func(k string) bool {
		if marks[k] != 0 {
			return marks[k] == 2
		}
		deps, ok := graph[k]
		if !ok {
			return false
		}
		marks[k] = 1
		for _, dep := range deps {
			if !visit(dep) {
				return false
			}
		}
		marks[k] = 2
		return true
	}
	for k := range graph {
		if !visit(k) {
			return ErrInvalid
		}
	}
	return nil
}

// MatchInputs only binds declared action arguments. A context may also have
// project-only facts that must never become executor parameters automatically.
func (m Manifest) MatchInputs(input map[string]any, required, optional map[string][]string) error {
	if err := m.Validate(); err != nil {
		return err
	}
	b, err := json.Marshal(input)
	if err != nil {
		return ErrInvalid
	}
	var root map[string]any
	if err = json.Unmarshal(b, &root); err != nil {
		return ErrInvalid
	}
	for _, d := range m.Slots {
		bound := false
		for action, args := range required {
			if slices.Contains(args, d.Key) {
				if slices.Contains(optional[action], d.Key) {
					return ErrInvalid
				}
				bound = true
			}
		}
		for _, args := range optional {
			bound = bound || slices.Contains(args, d.Key)
		}
		if !bound {
			continue
		}
		item := root
		requiredPath := true
		for _, part := range strings.Split(d.Key, ".") {
			props, ok := item["properties"].(map[string]any)
			if !ok {
				return ErrInvalid
			}
			fields, _ := item["required"].([]any)
			requiredPath = requiredPath && slices.Contains(fields, any(part))
			item, ok = props[part].(map[string]any)
			if !ok {
				return ErrInvalid
			}
		}
		if item["type"] != d.Type || requiredPath != d.Required {
			return ErrInvalid
		}
		unit, exists := item["unit"]
		if exists && unit != d.Unit || !exists && d.Unit != "" {
			return ErrInvalid
		}
		for key, bound := range map[string]*float64{"minimum": d.Minimum, "maximum": d.Maximum} {
			v, ok := item[key]
			if ok != (bound != nil) || ok && v != *bound {
				return ErrInvalid
			}
		}
		if options, ok := item["enum"]; ok || d.Options != nil {
			enum, valid := options.([]any)
			if !valid || len(enum) != len(d.Options) {
				return ErrInvalid
			}
			for _, choice := range d.Options {
				if !slices.Contains(enum, any(choice)) {
					return ErrInvalid
				}
			}
		}
	}
	return nil
}
