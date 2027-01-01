package agentpanel

import (
	"context"
	"encoding/json"
	ac "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/contract"
	"github.com/google/uuid"
	"slices"
	"sync"
)

// Layout storage has no fact-writing capability. A durable store must compare
// the version and persist the new layer and idempotent receipt atomically.
type LayoutKey struct{ Tenant, Environment, Installation, Agent, Layer, Subject string }
type LayoutStore interface {
	Load(context.Context, LayoutKey) (*Layout, error)
	Replace(context.Context, LayoutKey, string, string, Layout) (Layout, error)
}

func layoutKey(s Snapshot, layer string) LayoutKey {
	id := s.Identity
	key := LayoutKey{id.TenantUUID, id.Environment, id.InstallationUUID, id.AgentUUID, layer, ""}
	if layer == "user" {
		key.Subject = id.SubjectUUID
	}
	return key
}

type replayKey struct {
	key          LayoutKey
	actor, token string
}
type replay struct {
	digest string
	body   []byte
}
type MemoryLayouts struct {
	mu       sync.Mutex
	current  map[LayoutKey][]byte
	receipts map[replayKey]replay
}

func (m *MemoryLayouts) Load(ctx context.Context, key LayoutKey) (*Layout, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if b, ok := m.current[key]; ok {
		var out Layout
		if err := json.Unmarshal(b, &out); err != nil {
			return nil, err
		}
		return &out, nil
	}
	return nil, nil
}
func (m *MemoryLayouts) Replace(ctx context.Context, key LayoutKey, actor, token string, next Layout) (Layout, error) {
	if err := ctx.Err(); err != nil {
		return Layout{}, err
	}
	if next.Layer != key.Layer || validate("Layout", next) != nil || !ac.UUID(actor) || !ac.UUID(token) || token == uuid.Nil.String() {
		return Layout{}, failure("invalid_panel")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.current == nil {
		m.current = map[LayoutKey][]byte{}
		m.receipts = map[replayKey]replay{}
	}
	k := replayKey{key, actor, token}
	raw, _ := json.Marshal(next)
	digest := DigestBytes(raw)
	if memo, ok := m.receipts[k]; ok {
		if memo.digest != digest {
			return Layout{}, failure("conflict")
		}
		var old Layout
		err := json.Unmarshal(memo.body, &old)
		return old, err
	}
	var current Layout
	if b, ok := m.current[key]; ok {
		if err := json.Unmarshal(b, &current); err != nil {
			return Layout{}, err
		}
	}
	if current.ExpectedVersion != next.ExpectedVersion || next.ExpectedVersion >= ac.MaxInteger {
		return Layout{}, failure("conflict")
	}
	next.ExpectedVersion++
	if err := ctx.Err(); err != nil {
		return Layout{}, err
	}
	saved, _ := json.Marshal(next)
	m.current[key] = saved
	m.receipts[k] = replay{digest, saved}
	return next, nil
}
func (h *Host) LoadLayout(ctx context.Context, r Resolve, layer string) (Layout, error) {
	s, err := h.load(ctx, r)
	if err != nil {
		return Layout{}, err
	}
	if layer != "user" && layer != "tenant" || !s.MayConfigure[layer] {
		return Layout{}, failure("forbidden")
	}
	v := s.User
	if layer == "tenant" {
		v = s.Tenant
	}
	if v == nil {
		return Layout{Contract: Contract, Layer: layer, ManifestDigest: s.Release.Digest, Items: []LayoutItem{}}, nil
	}
	if v.Layer != layer || validate("Layout", v) != nil {
		return Layout{}, failure("invalid_panel")
	}
	b, err := json.Marshal(v)
	if err != nil {
		return Layout{}, err
	}
	var out Layout
	err = json.Unmarshal(b, &out)
	return out, err
}
func (h *Host) SaveLayout(ctx context.Context, r Resolve, next Layout, key string) (Layout, error) {
	if h.port.Layouts == nil {
		return Layout{}, failure("unavailable")
	}
	s, err := h.load(ctx, r)
	if err != nil {
		return Layout{}, err
	}
	if !s.MayConfigure[next.Layer] {
		return Layout{}, failure("forbidden")
	}
	if !ac.UUID(key) || key == uuid.Nil.String() {
		return Layout{}, failure("invalid_panel")
	}
	defs, _, err := s.panelList()
	if err != nil {
		return Layout{}, err
	}
	if next.ManifestDigest != s.Release.Digest {
		return Layout{}, failure("conflict")
	}
	if err = CheckLayout(next, s.Release.Digest, defs); err != nil {
		return Layout{}, failure("invalid_panel")
	}
	if next.Layer == "user" {
		v, err := Project(r, uuid.NewString(), s)
		if err != nil {
			return Layout{}, err
		}
		allowed := func(id string) bool {
			return slices.ContainsFunc(v.Panels, func(p PanelView) bool { return p.ID == id })
		}
		if next.DefaultPanel != "" && !allowed(next.DefaultPanel) {
			return Layout{}, failure("forbidden")
		}
		for _, item := range next.Items {
			if !allowed(item.ID) {
				return Layout{}, failure("forbidden")
			}
			for _, section := range item.CollapsedSections {
				for _, p := range v.Panels {
					if p.ID == item.ID && !slices.ContainsFunc(p.Sections, func(g SectionView) bool { return g.ID == section && g.Collapsible }) {
						return Layout{}, failure("forbidden")
					}
				}
			}
		}
	}
	out, err := h.port.Layouts.Replace(ctx, layoutKey(s, next.Layer), s.Identity.SubjectUUID, key, next)
	if err != nil {
		return Layout{}, err
	}
	want := next
	want.ExpectedVersion++
	expected, _ := json.Marshal(want)
	actual, marshalErr := json.Marshal(out)
	if marshalErr != nil || string(expected) != string(actual) || out.ExpectedVersion != next.ExpectedVersion+1 || out.Layer != next.Layer || CheckLayout(out, s.Release.Digest, defs) != nil {
		return Layout{}, failure("invalid_panel")
	}
	return out, nil
}
