// Package agentpanels composes a verified, immutable release with per-request
// authorization. No HTTP route, business store or default grant is installed.
package agentpanels

import (
	"context"
	"io/fs"

	ac "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/contract"
	panel "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentpanel"
)

// Install runs AFTER signature verification. Supply the dependency locks from
// that installation, and the previous release of each publisher-local key.
func Install(root fs.FS, catalogs map[string]panel.Catalog, previous map[string]*panel.Publication) (map[string]*panel.Publication, error) {
	return panel.Discover(root, catalogs, previous)
}

// Standalone binds exactly one signed agent release. The supplied Load
// must authenticate the caller and confirm the active release and binding
// on EVERY request. It must return the same publication pointer, or revoke.
// An upgrade creates a new host. Keep the old host revoked.
func Standalone(agentUUID string, current *panel.Publication, b panel.Bindings) (*panel.Host, error) {
	deny := panel.Failure{Contract: panel.Contract, Code: "forbidden"}
	if current == nil || b.Load == nil {
		return nil, deny
	}
	if !ac.UUID(agentUUID) {
		return nil, deny
	}
	load := b.Load
	b.Load = func(ctx context.Context, request panel.Resolve) (panel.Snapshot, error) {
		if request.AgentUUID != agentUUID {
			return panel.Snapshot{}, deny
		}
		snapshot, err := load(ctx, request)
		if err != nil {
			return panel.Snapshot{}, err
		}
		if snapshot.Release != current {
			return panel.Snapshot{}, deny
		}
		return snapshot, nil
	}
	return panel.NewStandalone(b)
}
