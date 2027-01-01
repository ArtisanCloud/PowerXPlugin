package agent_registry

import (
	"encoding/json"
	"os"
	"testing"

	dbm "github.com/ArtisanCloud/PowerXPlugin/skeleton/backend/internal/entity/models/agent_registry"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
)

func TestContextContractRegistration(t *testing.T) {
	var req skillRequest
	for _, invalid := range []string{
		`{"context_contract":null}`,
		`{"prompt_spec":{"context_contract":{}}}`,
		`{"context_contract":null,"context_contract":{}}`,
	} {
		require.Error(t, json.Unmarshal([]byte(invalid), &req))
	}
	require.NoError(t, json.Unmarshal([]byte(`{"prompt_spec":{}}`), &req))
	require.Nil(t, req.ContextContract)

	fixture, err := os.ReadFile("../../../../../../../../framework/backend/go/runtime/agentcontext/testdata/media.json")
	require.NoError(t, err)
	data, err := json.Marshal(map[string]any{"context_contract": json.RawMessage(fixture), "action_required_args": map[string]any{}})
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(data, &req))
	require.NotNil(t, req.ContextContract)
	item := &dbm.PluginSkill{PromptSpec: datatypes.JSON(data)}
	declaration, err := storedContextContract(item)
	require.NoError(t, err)
	require.Equal(t, req.ContextContract, declaration)
	require.Equal(t, map[string]any{"action_required_args": map[string]any{}}, publishedPromptSpec(item))
	declaration.Slots[0].Label = "spec.altered"
	front, err := json.Marshal(map[string]any{"context_contract": declaration})
	require.NoError(t, err)
	item.FrontmatterJSON = front
	_, err = storedContextContract(item)
	require.Error(t, err)
}
