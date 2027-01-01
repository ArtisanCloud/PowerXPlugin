package adapter

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	ac "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext"
	v1 "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/contract"
)

// Proof comes only from verification of the signed capability channel. The
// channel must validate signature, freshness, call ID replay, publication,
// installation and delegation chain against the live host, never the body.
type Proof struct {
	Scope                                                   ac.Scope
	CallUUID, Capability, Grant, PluginVersion, InputSHA256 string
	ExpiresAt                                               time.Time
	HumanAction                                             bool
}

type Verify func(context.Context, string, string) (Proof, error)
type proofKey struct{}

func VerifiedProof(ctx context.Context) (Proof, bool) {
	p, ok := ctx.Value(proofKey{}).(Proof)
	return p, ok
}

type Provider struct {
	plugin, version string
	verify          Verify
	manager         *ac.Manager
	now             func() time.Time
}

func NewProvider(plugin, version string, verify Verify, o ac.Options) (*Provider, error) {
	if plugin == "" || version == "" || verify == nil || o.Fence == nil || o.Authorize == nil {
		return nil, ac.Forbidden
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	authorize := o.Authorize
	o.Authorize = func(ctx context.Context, op, id string) (ac.Access, error) {
		proof, ok := VerifiedProof(ctx)
		if !ok {
			return ac.Access{}, ac.Unauthenticated
		}
		a, err := authorize(ctx, op, id)
		if err != nil {
			return ac.Access{}, err
		}
		if proof.Scope != a.Scope {
			return ac.Access{}, ac.NotFound
		}
		if a.Explicit && !proof.HumanAction {
			return ac.Access{}, ac.Forbidden
		}
		return a, nil
	}
	m, err := ac.New(o)
	if err != nil {
		return nil, err
	}
	return &Provider{plugin, version, verify, m, o.Now}, nil
}

type ProviderScope struct {
	ProjectUUID string         `json:"project_uuid"`
	ContextUUID string         `json:"context_uuid"`
	BusinessRef v1.BusinessRef `json:"business_ref"`
}

// Handler binds one registered operation at construction. No dynamic method
// selection, HTTP forwarding or host callback is accepted in the payload.
type Handler func(context.Context, json.RawMessage) (json.RawMessage, error)

func (p *Provider) Handler(op string) (string, Handler, error) {
	m, ok := v1.Lookup("provider:" + op)
	if !ok {
		return "", nil, ac.Forbidden
	}
	capability := strings.Replace(m.Capability, "<plugin_id>", p.plugin, 1)
	return capability, func(ctx context.Context, b json.RawMessage) (json.RawMessage, error) {
		h := sha256.Sum256(b)
		digest := hex.EncodeToString(h[:])
		proof, err := p.verify(ctx, capability, digest)
		if err != nil {
			return nil, err
		}
		s := proof.Scope
		if proof.InputSHA256 != digest || proof.Capability != capability || proof.Grant != m.Grant || !v1.UUID(proof.CallUUID) ||
			!p.now().Before(proof.ExpiresAt) || proof.PluginVersion != p.version || s.Authority != "plugin" ||
			!v1.UUID(s.InstallationUUID) || s.BusinessRef.PluginID != p.plugin ||
			m.HumanRequired && (!proof.HumanAction || s.Kind != "admin_user") {
			return nil, ac.Forbidden
		}
		var req struct {
			Contract     string          `json:"contract"`
			Scope        ProviderScope   `json:"scope"`
			Body         json.RawMessage `json:"body"`
			Key          string          `json:"idempotency_key"`
			Cursor       string          `json:"cursor"`
			Limit        int             `json:"limit"`
			PendingOnly  bool            `json:"pending_only"`
			SlotUUID     string          `json:"slot_uuid"`
			ChangeUUID   string          `json:"change_uuid"`
			EvidenceUUID string          `json:"evidence_uuid"`
			SnapshotUUID string          `json:"snapshot_uuid"`
			RevisionUUID string          `json:"revision_uuid"`
		}
		if err = v1.Decode("provider:"+op, b, &req); err != nil {
			if reqVersion(b) != "" && reqVersion(b) != v1.Version {
				return nil, ac.Unsupported
			}
			return nil, ac.InvalidRequest
		}
		if req.Scope != (ProviderScope{s.ProjectUUID, s.ContextUUID, s.BusinessRef}) {
			return nil, ac.NotFound
		}
		ctx = context.WithValue(ctx, proofKey{}, proof)
		id, key := s.ContextUUID, req.Key
		page := ac.PageRequest{Cursor: req.Cursor, Limit: req.Limit}
		manager := p.manager
		var result any
		switch op {
		case "OpenContext":
			result, err = withBody(req.Body, func(v v1.Open) (v1.Context, error) { return manager.OpenContext(ctx, id, key, v) })
		case "GetContext":
			result, err = manager.GetContext(ctx, id)
		case "ListSlots":
			result, err = manager.ListSlots(ctx, id, page)
		case "GetSlot":
			result, err = manager.GetSlot(ctx, id, req.SlotUUID)
		case "RegisterEvidence":
			result, err = withBody(req.Body, func(v v1.Register) (v1.Evidence, error) { return manager.RegisterEvidence(ctx, id, key, v) })
		case "GetEvidence":
			result, err = manager.GetEvidence(ctx, id, req.EvidenceUUID)
		case "ProposeChange":
			result, err = withBody(req.Body, func(v v1.Proposal) (v1.ChangeSet, error) { return manager.ProposeChange(ctx, id, key, v) })
		case "ListChanges":
			result, err = manager.ListChanges(ctx, id, page, req.PendingOnly)
		case "GetChange":
			result, err = manager.GetChange(ctx, id, req.ChangeUUID)
		case "EditChange":
			result, err = withBody(req.Body, func(v v1.Edit) (v1.ChangeSet, error) { return manager.EditChange(ctx, id, req.ChangeUUID, key, v) })
		case "DecideChange":
			result, err = withBody(req.Body, func(v v1.Decision) (v1.Receipt, error) { return manager.DecideChange(ctx, id, req.ChangeUUID, key, v) })
		case "SaveManual":
			result, err = withBody(req.Body, func(v v1.Manual) (v1.Receipt, error) { return manager.SaveManual(ctx, id, key, v) })
		case "ListRevisions":
			result, err = manager.ListRevisions(ctx, id, page, req.SlotUUID)
		case "GetRevision":
			result, err = manager.GetRevision(ctx, id, req.RevisionUUID)
		case "FreezeRun":
			result, err = withBody(req.Body, func(v v1.Freeze) (v1.Snapshot, error) { return manager.FreezeRun(ctx, id, key, v) })
		case "GetSnapshot":
			result, err = manager.GetSnapshot(ctx, id, req.SnapshotUUID)
		default:
			return nil, ac.Forbidden
		}
		if err != nil {
			return nil, err
		}
		raw, err := json.Marshal(result)
		if err != nil || v1.Decode("provider:"+op+".output", raw, nil) != nil {
			return nil, ac.InvalidState
		}
		return raw, nil
	}, nil
}

func withBody[B, T any](body json.RawMessage, fn func(B) (T, error)) (T, error) {
	var v B
	var zero T
	if json.Unmarshal(body, &v) != nil {
		return zero, ac.InvalidRequest
	}
	return fn(v)
}

func reqVersion(raw []byte) string {
	v, err := v1.StrictJSON(raw)
	if err != nil {
		return ""
	}
	m, _ := v.(map[string]any)
	s, _ := m["contract"].(string)
	return s
}
