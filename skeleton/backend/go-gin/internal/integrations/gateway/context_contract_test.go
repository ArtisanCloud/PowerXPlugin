package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	skills "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/skills"
	"github.com/ArtisanCloud/PowerXPlugin/skeleton/backend/internal/config"
	samples "github.com/ArtisanCloud/PowerXPlugin/skeleton/backend/internal/skills"
	"github.com/stretchr/testify/require"
)

type registryTransport func(*http.Request) (*http.Response, error)

func (f registryTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestContextContractSkillSync(t *testing.T) {
	for _, name := range []string{"airside", "media", "legacy"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			header := map[string]any{"id": "test.skill", "title": "skill.title", "description": "skill.description", "input_schema": map[string]string{"type": "object"}, "executor": map[string]any{"type": "capability", "capability": "example.test", "action_map": map[string]string{"test": "example.test"}}}
			if name != "legacy" {
				b, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "..", "..", "framework", "backend", "go", "runtime", "agentcontext", "testdata", name+".json"))
				require.NoError(t, err)
				header["context_contract"] = json.RawMessage(b)
			}
			raw, err := json.Marshal(header)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\n"+string(raw)+"\n---\nskill.body\n"), 0600))
			pkg, err := samples.LoadPackageAt(dir)
			require.NoError(t, err)
			m := pkg.Manifest
			data, err := json.Marshal(pkg.Frontmatter)
			require.NoError(t, err)
			block, err := skills.ReadContextContract(data)
			require.NoError(t, err)
			require.Equal(t, m.ContextContract, block)
			before := http.DefaultTransport
			t.Cleanup(func() { http.DefaultTransport = before })
			http.DefaultTransport = registryTransport(func(req *http.Request) (*http.Response, error) {
				var wire map[string]json.RawMessage
				require.NoError(t, json.NewDecoder(req.Body).Decode(&wire))
				if name == "legacy" {
					require.NotContains(t, wire, "context_contract")
				} else {
					require.JSONEq(t, string(header["context_contract"].(json.RawMessage)), string(wire["context_contract"]))
				}
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"success":true,"code":200,"data":{"status":"published"}}`))}, nil
			})
			client := NewClient(&config.Config{Gateway: &config.GatewayConfig{BaseURL: "https://core.invalid/api/v1", AuthScheme: "apikey", APIKey: "fixture"}}, nil)
			_, err = client.SyncPluginSkill(t.Context(), PluginSkillSyncParams{PluginSkillID: m.SkillID, Title: m.Title, Version: m.Version, Capability: m.Executor.Capability, Executor: m.Executor, InputSchema: m.InputSchema, ContextContract: block, Checksum: pkg.Checksum})
			require.NoError(t, err)
		})
	}
}
