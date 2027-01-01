package agentcontext

import (
	"context"
	"strings"

	v1 "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/contract"
	"github.com/google/uuid"
)

func (m *Manager) RegisterEvidence(ctx context.Context, id, key string, in v1.Register) (v1.Evidence, error) {
	return write(ctx, m, "RegisterEvidence", id, "", key, "register-source", "evidence", in, func(t *transaction) (v1.Evidence, error) {
		src := in.Source
		if t.a.Origin != src.Kind || src.Kind == "manual" && (t.a.Kind != "admin_user" || !t.a.Explicit) {
			return v1.Evidence{}, Forbidden
		}
		if src.Kind == "conversation" && src.SessionUUID != t.a.SessionUUID {
			return v1.Evidence{}, NotFound
		}
		if src.Kind == "attachment" && (strings.HasPrefix(src.Locator, "/") || strings.ContainsAny(src.Locator, "\\") ||
			strings.Contains(src.Locator, "://") || strings.Contains(src.Locator, "../")) {
			return v1.Evidence{}, InvalidRequest
		}
		resolution, err := m.opts.Evidence.Resolve(ctx, t.a.Scope, src)
		if err != nil {
			return v1.Evidence{}, err
		}
		if resolution.Fingerprint == "" {
			return v1.Evidence{}, EvidenceStale
		}
		e := v1.Evidence{ContextUUID: id, EvidenceUUID: uuid.NewString(), Source: src, CapturedAt: timestamp(t.now), CapturedBy: t.a.UUID, Visibility: "private"}
		if resolution.Shared {
			e.Visibility = "shared"
		}
		t.s.Evidence[e.EvidenceUUID] = EvidenceRecord{e, t.a.Principal, resolution.Fingerprint}
		return e, nil
	})
}

func (t *transaction) evidence(id string) (v1.Evidence, error) {
	e, ok := t.s.Evidence[id]
	if !ok || e.Value.ContextUUID != t.a.ContextUUID || e.Owner != t.a.Principal && e.Value.Visibility != "shared" {
		return v1.Evidence{}, NotFound
	}
	r, err := t.m.opts.Evidence.Resolve(t.ctx, t.a.Scope, e.Value.Source)
	if err != nil {
		return v1.Evidence{}, err
	}
	if e.Owner != t.a.Principal && !r.Shared {
		return v1.Evidence{}, NotFound
	}
	if r.Fingerprint == "" || r.Fingerprint != e.Fingerprint {
		return v1.Evidence{}, EvidenceStale
	}
	result := e.Value
	if !r.Shared {
		result.Visibility = "private"
	}
	return result, nil
}

func (m *Manager) GetEvidence(ctx context.Context, id, evidenceID string) (v1.Evidence, error) {
	a, s, err := m.view(ctx, "GetEvidence", id)
	if err != nil {
		return v1.Evidence{}, err
	}
	return (&transaction{m: m, ctx: ctx, a: a, s: s}).evidence(evidenceID)
}
