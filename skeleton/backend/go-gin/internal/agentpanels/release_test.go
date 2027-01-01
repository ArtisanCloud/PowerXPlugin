package agentpanels

import (
	"context"
	"encoding/json"
	"testing"
	"testing/fstest"

	panel "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentpanel"
)

func TestGeneratedAgentPanels(t *testing.T) {
	const installation = "89f862ec-ff1f-4715-9b7e-b64f3b185852"
	const key = "example.tracking"
	const agentUUID = "fceab08c-c095-4799-98e1-ea3335e8a2ed"
	const path = "agent-panels/" + key + ".json"
	raw, err := json.Marshal(panel.Manifest{Contract: panel.Contract, Version: "1.0.0", AgentKey: key, Panels: []panel.Panel{}})
	if err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{path: &fstest.MapFile{Data: raw}}
	catalogs := map[string]panel.Catalog{key: {Installation: installation}}
	installed, err := Install(files, catalogs, nil)
	if err != nil || installed[key] == nil {
		t.Fatal(err)
	}
	files[path].Data = append(raw, '\n')
	if _, err = Install(files, catalogs, installed); err == nil {
		t.Fatal("PANEL_IMMUTABLE")
	}
	release := installed[key]
	host, err := Standalone(agentUUID, release, panel.Bindings{Load: func(context.Context, panel.Resolve) (panel.Snapshot, error) {
		return panel.Snapshot{Identity: panel.Identity{
			AgentUUID: agentUUID, TenantUUID: "aa410290-304d-430d-898d-df9679f66d06",
			InstallationUUID: installation, SubjectUUID: "050f63ca-e62f-4ee2-a640-02036d58c181", Epoch: "1", Environment: "test",
		}, Release: release}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	req := panel.Resolve{Contract: panel.Contract, AgentUUID: agentUUID, Locale: "en"}
	projection, err := host.Resolve(t.Context(), req)
	if err != nil || projection.Mode != "empty" || len(projection.Panels) != 0 {
		t.Fatal("PANEL_DISCOVERY", err)
	}
	release = nil
	if _, err = host.Resolve(t.Context(), req); panel.AsFailure(err).Code != "forbidden" {
		t.Fatal("PANEL_REVOKED", err)
	}
}
