package agentcontext

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	v1 "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/contract"
)

// Filter before paginating. Sign the visible result (including its versions),
// actor, query and scope so a cursor cannot be reused after an ACL or data change.
func page[T any](m *Manager, a Access, rev int64, query string, p PageRequest, items []T) (v1.Page[T], error) {
	var zero v1.Page[T]
	if p.Limit == 0 {
		p.Limit = 25
	}
	if p.Limit < 1 || p.Limit > 100 || len(p.Cursor) > 512 {
		return zero, InvalidRequest
	}
	raw, err := json.Marshal([]any{a.Scope, rev, query, p.Limit, items})
	if err != nil {
		return zero, InvalidState
	}
	cursor := func(i int) string {
		mac := hmac.New(sha256.New, m.opts.CursorKey)
		mac.Write(raw)
		token := strconv.Itoa(i)
		mac.Write([]byte(token))
		return token + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	}
	start := 0
	if p.Cursor != "" {
		offset, _, _ := strings.Cut(p.Cursor, ".")
		i, err := strconv.Atoi(offset)
		if err != nil || i <= 0 || i >= len(items) || !hmac.Equal([]byte(cursor(i)), []byte(p.Cursor)) {
			return zero, &Conflict{VersionConflict, rev, 0}
		}
		start = i
	}
	end := min(start+p.Limit, len(items))
	result := v1.Page[T]{Items: items[start:end]}
	if end < len(items) {
		result.NextCursor = cursor(end)
	}
	return result, nil
}

func (m *Manager) GetContext(ctx context.Context, id string) (v1.Context, error) {
	_, s, err := m.view(ctx, "GetContext", id)
	if err != nil {
		return v1.Context{}, err
	}
	return s.Context, nil
}

func (m *Manager) GetSlot(ctx context.Context, id, slotID string) (v1.Slot, error) {
	a, s, err := m.view(ctx, "GetSlot", id)
	if err != nil {
		return v1.Slot{}, err
	}
	for k, slot := range s.Slots {
		if slot.SlotUUID == slotID && a.Allows(k, "read") {
			return slot, nil
		}
	}
	return v1.Slot{}, NotFound
}

func (m *Manager) ListSlots(ctx context.Context, id string, p PageRequest) (v1.Page[v1.Slot], error) {
	a, s, err := m.view(ctx, "ListSlots", id)
	if err != nil {
		return v1.Page[v1.Slot]{}, err
	}
	list := []v1.Slot{}
	for k, slot := range s.Slots {
		if slot.State != "removed" && a.Allows(k, "read") {
			list = append(list, slot)
		}
	}
	slices.SortFunc(list, func(a, b v1.Slot) int { return strings.Compare(a.SlotUUID, b.SlotUUID) })
	return page(m, a, s.Context.Revision, "slots", p, list)
}

func canView(a Access, d Draft) bool {
	if d.Owner != a.Principal || d.Value.OwnerUUID != a.UUID || d.Value.ContextUUID != a.ContextUUID {
		return false
	}
	for _, i := range d.Value.Items {
		if !a.Allows(i.Operation.SlotKey, "read") {
			return false
		}
	}
	return true
}

func status(d Draft, now time.Time, revision int64) (v1.ChangeSet, bool) {
	v := d.Value
	v.Items = slices.Clone(v.Items)
	expires, err := time.Parse(time.RFC3339Nano, v.ExpiresAt)
	pending := false
	for j, item := range v.Items {
		if item.Status != "pending" {
			continue
		}
		switch {
		case err != nil || !now.Before(expires):
			v.Items[j].Status = "expired"
		case v.BaseRevision != revision:
			v.Items[j].Status = "conflicted"
		default:
			pending = true
		}
	}
	return v, pending
}

func (m *Manager) GetChange(ctx context.Context, id, changeID string) (v1.ChangeSet, error) {
	a, s, err := m.view(ctx, "GetChange", id)
	if err != nil {
		return v1.ChangeSet{}, err
	}
	d := s.Changes[changeID]
	if !canView(a, d) {
		return v1.ChangeSet{}, NotFound
	}
	v, _ := status(d, m.opts.Now(), s.Context.Revision)
	return v, nil
}

func (m *Manager) ListChanges(ctx context.Context, id string, p PageRequest, pendingOnly bool) (v1.Page[v1.ChangeSet], error) {
	a, s, err := m.view(ctx, "ListChanges", id)
	if err != nil {
		return v1.Page[v1.ChangeSet]{}, err
	}
	list := []v1.ChangeSet{}
	now := m.opts.Now()
	for _, d := range s.Changes {
		if !canView(a, d) {
			continue
		}
		v, pending := status(d, now, s.Context.Revision)
		if !pendingOnly || pending {
			list = append(list, v)
		}
	}
	slices.SortFunc(list, func(a, b v1.ChangeSet) int { return strings.Compare(a.ChangeUUID, b.ChangeUUID) })
	return page(m, a, s.Context.Revision, "changes:"+strconv.FormatBool(pendingOnly), p, list)
}

func visibleRevision(a Access, s *State, r v1.Revision) (v1.Revision, bool) {
	if !a.Allows(r.Slot.Definition.Key, "read") {
		return v1.Revision{}, false
	}
	if !canView(a, s.Changes[r.ChangeUUID]) {
		r.ChangeUUID = ""
		r.ItemUUID = ""
	}
	return r, true
}

func (m *Manager) GetRevision(ctx context.Context, id, revisionID string) (v1.Revision, error) {
	a, s, err := m.view(ctx, "GetRevision", id)
	if err != nil {
		return v1.Revision{}, err
	}
	for _, r := range s.Revisions {
		if r.RevisionUUID == revisionID {
			if v, ok := visibleRevision(a, s, r); ok {
				return v, nil
			}
		}
	}
	return v1.Revision{}, NotFound
}

func (m *Manager) ListRevisions(ctx context.Context, id string, p PageRequest, slotID string) (v1.Page[v1.Revision], error) {
	a, s, err := m.view(ctx, "ListRevisions", id)
	if err != nil {
		return v1.Page[v1.Revision]{}, err
	}
	if slotID != "" && !v1.UUID(slotID) {
		return v1.Page[v1.Revision]{}, InvalidRequest
	}
	list := []v1.Revision{}
	for _, r := range s.Revisions {
		if slotID != "" && slotID != r.Slot.SlotUUID {
			continue
		}
		if v, ok := visibleRevision(a, s, r); ok {
			list = append(list, v)
		}
	}
	slices.SortFunc(list, func(a, b v1.Revision) int {
		if a.Revision > b.Revision {
			return -1
		}
		if a.Revision < b.Revision {
			return 1
		}
		return strings.Compare(b.RevisionUUID, a.RevisionUUID)
	})
	return page(m, a, s.Context.Revision, "revisions:"+slotID, p, list)
}

func visibleSnapshot(a Access, s v1.Snapshot) bool {
	if s.ContextUUID != a.ContextUUID {
		return false
	}
	for _, slot := range s.Slots {
		if !a.Allows(slot.Definition.Key, "read") {
			return false
		}
	}
	return true
}

func (m *Manager) GetSnapshot(ctx context.Context, id, snapshotID string) (v1.Snapshot, error) {
	a, s, err := m.view(ctx, "GetSnapshot", id)
	if err != nil {
		return v1.Snapshot{}, err
	}
	for _, v := range s.Snapshots {
		if v.SnapshotUUID == snapshotID && visibleSnapshot(a, v) {
			return v, nil
		}
	}
	return v1.Snapshot{}, NotFound
}
