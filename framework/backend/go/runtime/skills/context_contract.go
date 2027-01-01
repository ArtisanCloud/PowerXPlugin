package skills

import (
	"bytes"
	"encoding/json"
	"reflect"

	"github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/contract"
	"gopkg.in/yaml.v3"
)

// A null extension must not be silently decoded as an old, undeclared Skill.
func (m *PluginSkillManifest) UnmarshalJSON(raw []byte) error {
	type wire PluginSkillManifest
	var v wire
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	declared, err := ReadContextContract(raw)
	if err != nil || (declared == nil) != (v.ContextContract == nil) {
		return contract.ErrInvalid
	}
	*m = PluginSkillManifest(v)
	return nil
}

func (m *PluginSkillManifest) UnmarshalYAML(n *yaml.Node) error {
	type wire PluginSkillManifest
	var v wire
	if err := n.Decode(&v); err != nil {
		return err
	}
	if v.ContextContract == nil {
		var fields map[string]yaml.Node
		if err := n.Decode(&fields); err != nil {
			return err
		}
		if _, ok := fields["context_contract"]; ok {
			return contract.ErrInvalid
		}
	}
	*m = PluginSkillManifest(v)
	return nil
}

// ReadContextContract reads the optional top-level block without manufacturing
// an empty declaration for old packages or accepting invalid data as absent.
func ReadContextContract(records ...[]byte) (*ContextContract, error) {
	var result *ContextContract
	for _, raw := range records {
		if len(raw) == 0 {
			continue
		}
		// Leave unrelated legacy metadata (including numeric bounds outside the
		// v1 safe integer range) under its existing decoder.
		if !json.Valid(raw) {
			return nil, contract.ErrInvalid
		}
		if !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
			continue
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			return nil, err
		}
		if _, ok := fields["context_contract"]; !ok {
			continue
		}
		v, err := contract.StrictJSON(raw)
		if err != nil {
			return nil, err
		}
		m, _ := v.(map[string]any)
		block, ok := m["context_contract"]
		if !ok {
			continue
		}
		b, err := json.Marshal(block)
		if err != nil {
			return nil, err
		}
		var c ContextContract
		if err = json.Unmarshal(b, &c); err != nil {
			return nil, err
		}
		if result != nil && !reflect.DeepEqual(*result, c) {
			return nil, contract.ErrInvalid
		}
		result = &c
	}
	return result, nil
}

func ValidateContextInputs(c *ContextContract, input, required, optional any) error {
	if c == nil {
		return nil
	}
	var schema map[string]any
	var req, opt map[string][]string
	for _, item := range []struct{ value, dst any }{{input, &schema}, {required, &req}, {optional, &opt}} {
		raw, err := json.Marshal(item.value)
		if err != nil || json.Unmarshal(raw, item.dst) != nil {
			return contract.ErrInvalid
		}
	}
	if len(schema) == 0 {
		return contract.ErrInvalid
	}
	return c.MatchInputs(schema, req, opt)
}
