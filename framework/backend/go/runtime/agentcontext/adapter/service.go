// Package adapter separates the service actor, signed plugin capability and
// local application boundaries. No channel accepts identity fields from a DTO.
package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	ac "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext"
	v1 "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/contract"
)

// ServiceGrant must be resolved from live installation, tenant, release,
// object, version, session and service grant checks for this method.
type ServiceGrant struct {
	Scope                     ac.Scope
	Capability, PluginVersion string
}

type ServiceAuth func(context.Context, v1.Method) (ServiceGrant, error)
type Transport interface {
	Invoke(context.Context, v1.Method, json.RawMessage) (json.RawMessage, error)
}

type Service struct {
	auth      ServiceAuth
	transport Transport
}

func NewService(auth ServiceAuth, transport Transport) (*Service, error) {
	if auth == nil || transport == nil {
		return nil, ac.Unauthenticated
	}
	return &Service{auth, transport}, nil
}

type projectQuery struct {
	Contract    string `json:"contract"`
	ProjectUUID string `json:"project_uuid"`
}

type bindInput struct {
	projectQuery
	Key  string  `json:"idempotency_key"`
	Body v1.Bind `json:"body"`
}

type contextQuery struct {
	Contract    string `json:"contract"`
	ContextUUID string `json:"context_uuid"`
}

type serviceWrite[B any] struct {
	contextQuery
	Key  string `json:"idempotency_key"`
	Body B      `json:"body"`
}

type serviceList struct {
	contextQuery
	Cursor string `json:"cursor,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

type serviceSlot struct {
	contextQuery
	SlotUUID string `json:"slot_uuid"`
}

type serviceChange struct {
	contextQuery
	ChangeUUID string `json:"change_uuid"`
}

type serviceSnapshot struct {
	contextQuery
	SnapshotUUID string `json:"snapshot_uuid"`
}

type serviceEvidence struct {
	contextQuery
	EvidenceUUID string `json:"evidence_uuid"`
}

func send[T any](ctx context.Context, c *Service, op string, input any) (T, error) {
	var zero, out T
	name := "service:" + op
	method, ok := v1.Lookup(name)
	if !ok || method.Binding != "core_internal" || method.Method != "INVOKE" || method.Principal != "service_actor" || method.APIKey || method.Endpoint != "core://agent-context/v1/"+op {
		return zero, ac.Forbidden
	}
	if c == nil || c.transport == nil || c.auth == nil {
		return zero, ac.Unauthenticated
	}
	raw, err := json.Marshal(input)
	if err != nil || v1.Decode(name, raw, nil) != nil {
		return zero, ac.InvalidRequest
	}
	grant, err := c.auth(ctx, method)
	if err != nil {
		return zero, err
	}
	s := grant.Scope
	if s.Kind != "service_actor" || s.SessionKind != "service" || s.UUID != s.ActorUUID || !v1.UUID(s.UUID) || !v1.UUID(s.SessionUUID) ||
		!v1.UUID(s.TenantUUID) || !v1.UUID(s.InstallationUUID) || s.Env == "" || !v1.UUID(s.ProjectUUID) ||
		strings.TrimSpace(grant.PluginVersion) == "" || grant.Capability != method.Capability {
		return zero, ac.Forbidden
	}
	// Only a verified directory binding can select the project's authority.
	switch s.Authority {
	case "plugin":
		ref := s.BusinessRef
		if ref.PluginID == "" || ref.ObjectType == "" || ref.ObjectID == "" {
			return zero, ac.Forbidden
		}
	case "core":
		if s.BusinessRef != (v1.BusinessRef{}) {
			return zero, ac.Forbidden
		}
	default:
		return zero, ac.Forbidden
	}
	var ref struct {
		Project string `json:"project_uuid"`
		Context string `json:"context_uuid"`
	}
	if json.Unmarshal(raw, &ref) != nil || ref.Project != "" && ref.Project != s.ProjectUUID || ref.Context != "" && ref.Context != s.ContextUUID {
		return zero, ac.NotFound
	}
	switch r := input.(type) {
	case bindInput:
		if r.Body.SessionKind != "service" || r.Body.SessionUUID != s.SessionUUID {
			return zero, ac.Forbidden
		}
	case serviceWrite[v1.Register]:
		if r.Body.Source.Kind == "manual" || r.Body.Source.Kind == "conversation" && r.Body.Source.SessionUUID != s.SessionUUID {
			return zero, ac.Forbidden
		}
	}
	data, err := c.transport.Invoke(ctx, method, raw)
	if err != nil {
		return zero, err
	}
	if v1.Decode(name+".output", data, &out) != nil {
		return zero, ac.InvalidState
	}
	if !matches(s, input, out) {
		return zero, ac.NotFound
	}
	return out, nil
}

func matches(s ac.Scope, in, out any) bool {
	switch v := out.(type) {
	case v1.Project:
		if v.ProjectUUID != s.ProjectUUID || v.TenantUUID != s.TenantUUID {
			return false
		}
		if s.Authority == "core" {
			return v.BusinessRef == nil
		}
		return s.Authority == "plugin" && v.BusinessRef != nil && *v.BusinessRef == s.BusinessRef
	case v1.Binding:
		return v.ProjectUUID == s.ProjectUUID && v.SessionKind == "service" && v.SessionUUID == s.SessionUUID
	case v1.Context:
		return v.ContextUUID == s.ContextUUID && v.TenantUUID == s.TenantUUID && v.Owner.Scope == "object" && v.Owner.ProjectUUID == s.ProjectUUID && v.Authority == s.Authority
	case v1.Page[v1.Slot]:
		for _, slot := range v.Items {
			if slot.ContextUUID != s.ContextUUID || slot.State == "removed" {
				return false
			}
		}
		return true
	case v1.Slot:
		return v.ContextUUID == s.ContextUUID && v.SlotUUID == in.(serviceSlot).SlotUUID
	case v1.Evidence:
		if v.ContextUUID != s.ContextUUID || v.Visibility == "private" && v.CapturedBy != s.UUID {
			return false
		}
		if q, ok := in.(serviceEvidence); ok {
			return q.EvidenceUUID == v.EvidenceUUID
		}
		return v.CapturedBy == s.UUID && in.(serviceWrite[v1.Register]).Body.Source == v.Source
	case v1.ChangeSet:
		if v.ContextUUID != s.ContextUUID || v.OwnerUUID != s.UUID {
			return false
		}
		if q, ok := in.(serviceChange); ok {
			return q.ChangeUUID == v.ChangeUUID
		}
		body := in.(serviceWrite[v1.Proposal]).Body
		if v.DefinitionRevision != body.DefinitionRevision || v.BaseRevision != body.ExpectedRevision || v.Version != 1 || len(v.Items) != len(body.Operations) {
			return false
		}
		for i, item := range v.Items {
			// Numeric values may be integers on input and JSON numbers on return.
			given, err := json.Marshal(body.Operations[i])
			actual, outputErr := json.Marshal(item.Operation)
			if item.Status != "pending" || err != nil || outputErr != nil || !bytes.Equal(given, actual) {
				return false
			}
		}
		return true
	case v1.Snapshot:
		if v.ContextUUID != s.ContextUUID {
			return false
		}
		for _, slot := range v.Slots {
			if slot.ContextUUID != s.ContextUUID || slot.State != "confirmed" {
				return false
			}
		}
		if q, ok := in.(serviceSnapshot); ok {
			return q.SnapshotUUID == v.SnapshotUUID
		}
		body := in.(serviceWrite[v1.Freeze]).Body
		if body.RunUUID != v.RunUUID || body.ExpectedRevision != v.Revision || body.DefinitionRevision != v.DefinitionRevision || len(body.SlotKeys) != len(v.Slots) {
			return false
		}
		for i, key := range body.SlotKeys {
			if v.Slots[i].Definition.Key != key {
				return false
			}
		}
		return true
	}
	return false
}

func (c *Service) GetProject(ctx context.Context, id string) (v1.Project, error) {
	return send[v1.Project](ctx, c, "GetProject", projectQuery{v1.Version, id})
}

func (c *Service) BindSession(ctx context.Context, id, key string, in v1.Bind) (v1.Binding, error) {
	return send[v1.Binding](ctx, c, "BindSession", bindInput{projectQuery{v1.Version, id}, key, in})
}

func (c *Service) GetContext(ctx context.Context, id string) (v1.Context, error) {
	return send[v1.Context](ctx, c, "GetContext", contextQuery{v1.Version, id})
}

func (c *Service) ListSlots(ctx context.Context, id string, p ac.PageRequest) (v1.Page[v1.Slot], error) {
	return send[v1.Page[v1.Slot]](ctx, c, "ListSlots", serviceList{contextQuery{v1.Version, id}, p.Cursor, p.Limit})
}

func (c *Service) GetSlot(ctx context.Context, id, slot string) (v1.Slot, error) {
	return send[v1.Slot](ctx, c, "GetSlot", serviceSlot{contextQuery{v1.Version, id}, slot})
}

func (c *Service) RegisterEvidence(ctx context.Context, id, key string, in v1.Register) (v1.Evidence, error) {
	return send[v1.Evidence](ctx, c, "RegisterEvidence", serviceWrite[v1.Register]{contextQuery{v1.Version, id}, key, in})
}

func (c *Service) GetEvidence(ctx context.Context, id, source string) (v1.Evidence, error) {
	return send[v1.Evidence](ctx, c, "GetEvidence", serviceEvidence{contextQuery{v1.Version, id}, source})
}

func (c *Service) ProposeChange(ctx context.Context, id, key string, in v1.Proposal) (v1.ChangeSet, error) {
	return send[v1.ChangeSet](ctx, c, "ProposeChange", serviceWrite[v1.Proposal]{contextQuery{v1.Version, id}, key, in})
}

func (c *Service) GetChange(ctx context.Context, id, change string) (v1.ChangeSet, error) {
	return send[v1.ChangeSet](ctx, c, "GetChange", serviceChange{contextQuery{v1.Version, id}, change})
}

func (c *Service) FreezeRun(ctx context.Context, id, key string, in v1.Freeze) (v1.Snapshot, error) {
	return send[v1.Snapshot](ctx, c, "FreezeRun", serviceWrite[v1.Freeze]{contextQuery{v1.Version, id}, key, in})
}

func (c *Service) GetSnapshot(ctx context.Context, id, snapshot string) (v1.Snapshot, error) {
	return send[v1.Snapshot](ctx, c, "GetSnapshot", serviceSnapshot{contextQuery{v1.Version, id}, snapshot})
}
