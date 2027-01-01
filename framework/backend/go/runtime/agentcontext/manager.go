package agentcontext

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"slices"
	"time"

	v1 "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/contract"
	"github.com/google/uuid"
)

func New(o Options) (*Manager, error) {
	if o.Store == nil || o.Authorize == nil || o.Definitions == nil || o.Evidence == nil {
		return nil, InvalidRequest
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if len(o.CursorKey) == 0 {
		o.CursorKey = make([]byte, 32)
		if _, e := rand.Read(o.CursorKey); e != nil {
			return nil, Unavailable
		}
	} else if len(o.CursorKey) < 32 {
		return nil, InvalidRequest
	} else {
		o.CursorKey = slices.Clone(o.CursorKey)
	}
	return &Manager{opts: o}, nil
}

func timestamp(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }
func (m *Manager) access(ctx context.Context, op, id string) (Access, error) {
	if !v1.UUID(id) {
		return Access{}, InvalidRequest
	}
	a, err := m.opts.Authorize(ctx, op, id)
	if err != nil {
		return Access{}, err
	}
	if !v1.UUID(a.UUID) || !v1.UUID(a.ActorUUID) || !v1.UUID(a.SessionUUID) ||
		(a.Kind != "admin_user" && a.Kind != "service_actor") ||
		(a.Kind == "service_actor" && a.SessionKind != "service") ||
		(a.SessionKind != "service" && a.SessionKind != "chat") {
		return Access{}, Unauthenticated
	}
	if !v1.UUID(a.TenantUUID) || !v1.UUID(a.ProjectUUID) || a.Env == "" || a.ContextUUID != id {
		return Access{}, NotFound
	}
	if a.Allows == nil || a.Authority != "plugin" && a.Authority != "core" {
		return Access{}, Forbidden
	}
	method, ok := v1.Lookup("provider:" + op)
	if !ok {
		return Access{}, Forbidden
	}
	if method.HumanRequired && (a.Kind != "admin_user" || !a.Explicit) {
		return Access{}, Forbidden
	}
	if a.Kind == "service_actor" {
		if _, ok = v1.Lookup("service:" + op); !ok {
			return Access{}, Forbidden
		}
	}
	return a, nil
}

func (m *Manager) definition(ctx context.Context, a Access, id, rev string) (Definition, error) {
	d, err := m.opts.Definitions(ctx, a.Scope, id)
	if err != nil {
		return Definition{}, err
	}
	if d.SkillID != id || d.SkillVersion == "" || d.Manifest.DefinitionRevision != rev || d.Manifest.Validate() != nil {
		return Definition{}, DefinitionChanged
	}
	if d.Manifest.ValidatorCapability != "" && m.opts.Domain == nil {
		return Definition{}, PolicyDenied
	}
	return d, nil
}

func (m *Manager) check(ctx context.Context, a Access, s *State) error {
	if s == nil || s.Target != a.Target || s.Context.ContextUUID != a.ContextUUID || s.Context.TenantUUID != a.TenantUUID ||
		s.Context.Owner.Scope != "object" || s.Context.Owner.ProjectUUID != a.ProjectUUID || a.Authority != s.Context.Authority {
		return NotFound
	}
	d, err := m.definition(ctx, a, s.Context.SkillID, s.Context.DefinitionRevision)
	if err != nil {
		return err
	}
	if d.SkillVersion != s.Context.SkillVersion || !reflect.DeepEqual(d.Manifest, s.Manifest) {
		return DefinitionChanged
	}
	return nil
}

func (m *Manager) view(ctx context.Context, op, id string) (Access, *State, error) {
	a, err := m.access(ctx, op, id)
	if err != nil {
		return Access{}, nil, err
	}
	s, err := m.opts.Store.Read(ctx, a.Scope, id, nil)
	if err != nil {
		return Access{}, nil, err
	}
	if err = m.check(ctx, a, s); err != nil {
		return Access{}, nil, err
	}
	return a, s, nil
}

type transaction struct {
	m      *Manager
	ctx    context.Context
	a      Access
	s      *State
	now    time.Time
	grants []FieldGrant
}

// Keep the exact field rights used by the accepted request for reauthorization.
func (t *transaction) allows(key, action string) bool {
	if !t.a.Allows(key, action) {
		return false
	}
	grant := FieldGrant{key, action}
	if !slices.Contains(t.grants, grant) {
		t.grants = append(t.grants, grant)
	}
	return true
}

func (t *transaction) expect(rev int64, definition string) error {
	if t.s.Context.DefinitionRevision != definition {
		return DefinitionChanged
	}
	if rev != t.s.Context.Revision {
		return &Conflict{VersionConflict, t.s.Context.Revision, 0}
	}
	return nil
}

func (t *transaction) event(change *Draft) {
	e := v1.Event{Contract: v1.Version, EventUUID: uuid.NewString(), OccurredAt: timestamp(t.now), ContextUUID: t.a.ContextUUID}
	var owner *Principal
	if change != nil {
		e.Type = "changeset.changed"
		e.ChangeUUID = change.Value.ChangeUUID
		e.ChangeVersion = change.Value.Version
		who := change.Owner
		owner = &who
	} else {
		e.Type = "context.committed"
		e.Revision = t.s.Context.Revision
	}
	t.s.Outbox = append(t.s.Outbox, Delivery{t.a.Target, owner, e})
}

func digest(raw []byte) string { sum := sha256.Sum256(raw); return hex.EncodeToString(sum[:]) }

// The authenticated scope partitions the idempotency index. Normalizing via the
// typed request excludes transport whitespace without reordering selections.
func write[T any](ctx context.Context, m *Manager, op, id, resource, key, rule, output string, input any, fn func(*transaction) (T, error)) (T, error) {
	var zero, result T
	if !v1.UUID(key) || resource != "" && !v1.UUID(resource) {
		return zero, InvalidRequest
	}
	a, err := m.access(ctx, op, id)
	if err != nil {
		return zero, err
	}
	b, err := json.Marshal(input)
	if err != nil || v1.Decode(rule, b, nil) != nil {
		return zero, InvalidRequest
	}
	fingerprint := []any{v1.Version, op, id, resource, json.RawMessage(b)}
	switch op {
	case "EditChange":
		if a.EditSource == nil {
			return zero, Forbidden
		}
		fingerprint = append(fingerprint, a.EditSource)
	case "RegisterEvidence", "ProposeChange", "SaveManual":
		if a.Origin == "manual" && (a.Kind != "admin_user" || !a.Explicit) {
			return zero, Forbidden
		}
		fingerprint = append(fingerprint, a.Origin)
	}
	data, err := json.Marshal(fingerprint)
	if err != nil {
		return zero, InvalidRequest
	}
	hash := digest(data)
	identity, _ := json.Marshal([]string{a.TenantUUID, a.Env, a.Kind, a.UUID, op, id, resource, key})
	index := digest(identity)
	apply := func() error {
		return m.opts.Store.Transact(ctx, a.Scope, id, index, hash, func(s *State) error {
			if s.Context.ContextUUID == "" {
				if op != "OpenContext" {
					return NotFound
				}
			} else if err := m.check(ctx, a, s); err != nil {
				return err
			}
			t := &transaction{m: m, ctx: ctx, a: a, s: s, now: m.opts.Now().UTC()}
			if prior, ok := s.Replays[index]; ok {
				if prior.Principal != a.Principal {
					return NotFound
				}
				for _, grant := range prior.Grants {
					if !a.Allows(grant.Key, "read") {
						return NotFound
					}
					if !a.Allows(grant.Key, grant.Action) {
						return Forbidden
					}
				}
				if prior.Digest != hash {
					return IdempotencyConflict
				}
				if v1.Decode(output, prior.Response, &result) != nil {
					return InvalidState
				}
				switch value := any(&result).(type) {
				case *v1.Evidence:
					e, err := t.evidence(value.EvidenceUUID)
					if err != nil {
						return err
					}
					*value = e
				case *v1.Snapshot:
					if t.a.AuthorizeRun == nil {
						return Forbidden
					}
					if err := t.a.AuthorizeRun(ctx, input.(v1.Freeze)); err != nil {
						return err
					}
				}
				return t.checkReplay(result)
			}
			if a.Archived {
				return Archived
			}
			v, err := fn(t)
			if err != nil {
				return err
			}
			response, err := json.Marshal(v)
			if err != nil || v1.Decode(output, response, &result) != nil {
				return InvalidState
			}
			s.Replays[index] = Replay{hash, response, timestamp(t.now), a.Principal, t.grants}
			return nil
		})
	}
	if m.opts.Fence != nil {
		// Returning success without a completed transaction cannot produce a receipt.
		var transactionErr error = Unavailable
		err = m.opts.Fence(ctx, a.Scope, op, key, hash, func() error {
			transactionErr = apply()
			return transactionErr
		})
		if err == nil {
			err = transactionErr
		}
	} else {
		err = apply()
	}
	if err != nil {
		return zero, err
	}
	return result, nil
}

func (t *transaction) checkReplay(value any) error {
	switch v := value.(type) {
	case v1.ChangeSet:
		if !canView(t.a, t.s.Changes[v.ChangeUUID]) {
			return NotFound
		}
	case v1.Receipt:
		if v.Change != nil && !canView(t.a, t.s.Changes[v.Change.ChangeUUID]) {
			return NotFound
		}
	case v1.Snapshot:
		if !visibleSnapshot(t.a, v) {
			return NotFound
		}
	}
	return nil
}

// OpenContext initializes a UUID already reserved by the trusted directory.
// No project index, alternate authority or session binding is created here.
func (m *Manager) OpenContext(ctx context.Context, id, key string, in v1.Open) (v1.Context, error) {
	return write(ctx, m, "OpenContext", id, "", key, "context.Open", "context", in, func(t *transaction) (v1.Context, error) {
		if t.s.Context.ContextUUID != "" {
			if t.s.Context.SkillID != in.SkillID {
				return v1.Context{}, BindingConflict
			}
			if t.s.Context.DefinitionRevision != in.DefinitionRevision {
				return v1.Context{}, DefinitionChanged
			}
			return t.s.Context, nil
		}
		d, err := m.definition(ctx, t.a, in.SkillID, in.DefinitionRevision)
		if err != nil {
			return v1.Context{}, err
		}
		*t.s = *NewState()
		t.s.Target = t.a.Target
		t.s.Manifest = d.Manifest.Clone()
		t.s.Context = v1.Context{TenantUUID: t.a.TenantUUID, ContextUUID: id, Owner: v1.Owner{Scope: "object", ProjectUUID: t.a.ProjectUUID},
			SkillID: in.SkillID, SkillVersion: d.SkillVersion, DefinitionRevision: in.DefinitionRevision, Authority: t.a.Authority}
		for _, def := range t.s.Manifest.Slots {
			t.s.Slots[def.Key] = v1.Slot{SlotUUID: uuid.NewString(), ContextUUID: id, Definition: def, Origin: "skill", State: "missing", Version: 1,
				EvidenceUUIDs: []string{}, UpdatedAt: timestamp(t.now)}
		}
		return t.s.Context, nil
	})
}
