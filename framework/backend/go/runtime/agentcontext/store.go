package agentcontext

import (
	"context"
	"encoding/json"
	"sync"

	v1 "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/contract"
)

// State is the private persistence boundary, never a response DTO. A database
// adapter can map the collections to separate tables in the same transaction.
type State struct {
	Target    Target
	Context   v1.Context
	Manifest  v1.Manifest
	Slots     map[string]v1.Slot
	Evidence  map[string]EvidenceRecord
	Changes   map[string]Draft
	Revisions []v1.Revision
	Snapshots map[string]v1.Snapshot
	Replays   map[string]Replay
	Outbox    []Delivery
}

type EvidenceRecord struct {
	Value       v1.Evidence
	Owner       Principal
	Fingerprint string
}

type Draft struct {
	Value           v1.ChangeSet
	Owner           Principal
	BusinessVersion string
	ReviewRequired  bool
	// Manual edits preserve the initial evidence plus additional manual proof.
	EditEvidence map[string][]string
}

type FieldGrant struct{ Key, Action string }

type Replay struct {
	Digest    string
	Response  json.RawMessage
	CreatedAt string
	Principal Principal
	Grants    []FieldGrant
}

// NewState initializes an absent context in a store transaction.
func NewState() *State {
	return &State{Slots: map[string]v1.Slot{}, Evidence: map[string]EvidenceRecord{},
		Changes: map[string]Draft{}, Snapshots: map[string]v1.Snapshot{}, Replays: map[string]Replay{}}
}

func clone[T any](src T) (T, error) {
	var out T
	raw, e := json.Marshal(src)
	if e != nil {
		return out, InvalidRequest
	}
	if json.Unmarshal(raw, &out) != nil {
		return out, InvalidRequest
	}
	return out, nil
}

// MemoryStore is a reference transactional adapter, not a persistent backend.
// Every view, including a rolled back transaction, owns its nested slices/maps.
type MemoryStore struct {
	mu      sync.RWMutex
	data    map[partition]*State
	initial map[partition]map[string]v1.Slot
}

type partition struct{ Tenant, Environment, Context string }

func partitionOf(s Scope, id string) partition { return partition{s.TenantUUID, s.Env, id} }
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{data: make(map[partition]*State), initial: make(map[partition]map[string]v1.Slot)}
}

func (s *MemoryStore) Read(ctx context.Context, a Scope, id string, revision *int64) (*State, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	p := partitionOf(a, id)
	v := s.data[p]
	if v == nil || id != a.ContextUUID || v.Target != a.Target {
		return nil, NotFound
	}
	if revision == nil {
		return clone(v)
	}
	if *revision < 0 || *revision > v.Context.Revision {
		return nil, NotFound
	}
	// Historical views contain facts and revisions only, never current drafts.
	h := NewState()
	h.Target = v.Target
	h.Manifest = v.Manifest
	h.Context = v.Context
	h.Context.Revision = *revision
	for k, slot := range s.initial[p] {
		h.Slots[k] = slot
	}
	for _, r := range v.Revisions {
		if r.Revision <= *revision {
			h.Revisions = append(h.Revisions, r)
			h.Slots[r.Slot.Definition.Key] = r.Slot
		}
	}
	return clone(h)
}

func (s *MemoryStore) Transact(ctx context.Context, a Scope, id, key, digest string, fn func(*State) error) error {
	if id != a.ContextUUID || !v1.UUID(id) {
		return NotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	p := partitionOf(a, id)
	old := s.data[p]
	next := NewState()
	if old != nil {
		if old.Target != a.Target {
			return NotFound
		}
		var err error
		next, err = clone(old)
		if err != nil {
			return err
		}
	}
	if err := fn(next); err != nil {
		return err
	}
	if next.Target != a.Target || next.Context.ContextUUID != id {
		return BindingConflict
	}
	detached, err := clone(next)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if old == nil {
		s.initial[p] = detached.Slots
	}
	s.data[p] = detached
	return nil
}

// Flush acknowledges only persisted event IDs after successful delivery.
// Crashes between publish and acknowledgement can redeliver the same ID.
func Flush(ctx context.Context, store ContextStore, s Scope, sink EventSink) error {
	if sink == nil || store == nil {
		return Unavailable
	}
	data, err := store.Read(ctx, s, s.ContextUUID, nil)
	if err != nil {
		return err
	}
	for _, d := range data.Outbox {
		if d.Target != s.Target || d.Event.ContextUUID != s.ContextUUID || v1.Validate("events", d.Event) != nil || (d.Event.Type == "changeset.changed") != (d.PrivateTo != nil) {
			return InvalidState
		}
		if err = sink.Publish(ctx, d); err != nil {
			return err
		}
		if err = store.Transact(ctx, s, s.ContextUUID, d.Event.EventUUID, "outbox", func(st *State) error {
			for i, e := range st.Outbox {
				if e.Event.EventUUID == d.Event.EventUUID {
					st.Outbox = append(st.Outbox[:i], st.Outbox[i+1:]...)
					break
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}
