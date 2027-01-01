package skills

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/contract"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestContextContractRoundTrip(t *testing.T) {
	for _, name := range []string{"media", "airside"} {
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile("../agentcontext/testdata/" + name + ".json")
			require.NoError(t, err)
			m := validManifest()
			m.SlotMapping = map[string]SlotSpec{"v": {Labels: []string{"v"}}}
			m.PendingTaskPolicy = &PendingTaskPolicy{Enabled: true, MergeWindowMessages: 3}
			old, err := json.Marshal(m)
			require.NoError(t, err)
			require.NotContains(t, string(old), "context_contract")
			require.NoError(t, ValidateManifest(m))
			require.NoError(t, json.Unmarshal(data, &m.ContextContract))
			require.NoError(t, ValidateManifest(m))
			out, err := yaml.Marshal(m)
			require.NoError(t, err)
			var next PluginSkillManifest
			require.NoError(t, yaml.Unmarshal(out, &next))
			require.Equal(t, m, next)
			reg := NewRegistry()
			require.NoError(t, reg.RegisterManifest(m))
			m.ContextContract.Slots[0].Policy.Sources[0] = "x"
			got, ok := reg.Schema(m.SkillID, m.Version)
			require.True(t, ok)
			raw, err := json.Marshal(got.ContextContract)
			require.NoError(t, err)
			require.JSONEq(t, string(data), string(raw))
			got.ContextContract.Slots[0].Key = "v"
			list := reg.List()
			require.Equal(t, next.ContextContract, list[0].ContextContract)
			v := list[0]
			v.Version = "2.0.0"
			v.ContextContract.Slots[0].Label = "v"
			require.Error(t, reg.RegisterManifest(v))
			buf, err := json.Marshal(next)
			require.NoError(t, err)
			read, err := ReadContextContract(buf, old)
			require.NoError(t, err)
			require.Equal(t, next.ContextContract, read)
		})
	}
}

func TestContextContractPresence(t *testing.T) {
	for _, raw := range []string{`{"context_contract":null}`, `{"context_contract":null,"context_contract":null}`} {
		var m PluginSkillManifest
		require.Error(t, json.Unmarshal([]byte(raw), &m))
		require.Error(t, yaml.Unmarshal([]byte(raw), &m))
	}
	c, err := ReadContextContract([]byte(`{"input_schema":{"maximum":9223372036854775807}}`))
	require.NoError(t, err)
	require.Nil(t, c)
}

func TestExplicitEmptyDependencies(t *testing.T) {
	raw, err := os.ReadFile("../agentcontext/testdata/media.json")
	require.NoError(t, err)
	var c ContextContract
	require.NoError(t, json.Unmarshal(raw, &c))
	c.Slots[0].DependsOn = []string{}
	data, err := yaml.Marshal(c)
	require.NoError(t, err)
	var out ContextContract
	require.NoError(t, yaml.Unmarshal(data, &out))
	require.Equal(t, c, out)
}

func TestContextContractConflicts(t *testing.T) {
	raw, err := os.ReadFile("../agentcontext/testdata/media.json")
	require.NoError(t, err)
	m := validManifest()
	require.NoError(t, json.Unmarshal(raw, &m.ContextContract))
	d := m.ContextContract.Slots[0]
	key := d.Key
	prop := map[string]any{"type": d.Type, "unit": d.Unit, "minimum": *d.Minimum}
	m.InputSchema = JSONSchema{"type": "object", "properties": map[string]any{key: prop}, "required": []string{key}}
	m.ActionRequiredArgs = map[string][]string{"a": {key}}
	require.NoError(t, ValidateManifest(m))
	for k, v := range map[string]any{"type": "string", "unit": "other", "minimum": 0, "maximum": 5} {
		old, ok := prop[k]
		prop[k] = v
		require.Error(t, ValidateManifest(m))
		if ok {
			prop[k] = old
		} else {
			delete(prop, k)
		}
	}
	m.ActionOptionalArgs = map[string][]string{"a": {key}}
	require.Error(t, ValidateManifest(m))
	m.ActionOptionalArgs = nil
	for _, k := range []string{key, key + ".b", "custom.x", "a.constructor", "a.0", "a.__proto__", "a.prototype"} {
		other := d.Clone()
		other.Key = k
		m.ContextContract.Slots = []contract.Definition{d, other}
		require.Error(t, ValidateManifest(m), k)
	}
	other := d.Clone()
	other.Key = "b"
	other.DependsOn = []string{key}
	d.DependsOn = []string{"b"}
	m.ContextContract.Slots = []contract.Definition{d, other}
	require.Error(t, ValidateManifest(m))
	for _, s := range []string{strings.Replace(string(raw), `"allow_dynamic": true,`, "", 1), strings.Replace(string(raw), `"allow_dynamic": true,`, `"allow_dynamic": true,"allow_dynamic":false,`, 1)} {
		require.Error(t, json.Unmarshal([]byte(s), m.ContextContract))
	}
}
