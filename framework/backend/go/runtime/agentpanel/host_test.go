package agentpanel

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	acm "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext"
	ac "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/contract"
	"github.com/stretchr/testify/require"
)

func ports(s *Snapshot) Bindings {
	return Bindings{
		Load:  func(context.Context, Resolve) (Snapshot, error) { return *s, nil },
		Human: func(context.Context, Identity) bool { return true },
		Manager: func(context.Context, Identity, string) (acm.ContextManager, error) {
			return nil, failure("unavailable")
		},
		Query:  func(context.Context, Identity, QueryRequest) ([]Row, bool, error) { return nil, false, nil },
		Review: func(context.Context, Identity, PlanInput) (string, error) { return uid(34), nil },
	}
}
func TestAuthorityFailureMapping(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code string
	}{
		{acm.Unauthenticated, "forbidden"},
		{acm.PolicyDenied, "forbidden"},
		{acm.NotFound, "forbidden"},
		{acm.DefinitionChanged, "stale_view"},
		{acm.BindingConflict, "stale_view"},
		{acm.Archived, "stale_view"},
		{acm.EvidenceStale, "conflict"},
		{acm.SlotLocked, "conflict"},
		{acm.Expired, "conflict"},
		{&acm.Conflict{Reason: acm.VersionConflict, Revision: 2}, "conflict"},
		{&ac.Failure{Code: 412, Data: ac.ErrorData{Reason: "IMPACT_CHANGED"}}, "conflict"},
		{&ac.Failure{Code: 403, Data: ac.ErrorData{Reason: "FORBIDDEN"}}, "forbidden"},
		{acm.Unsupported, "unsupported_contract"},
		{acm.InvalidValue, "incomplete_input"},
		{acm.InvalidRequest, "invalid_panel"},
		{acm.Unavailable, "unavailable"},
		{&Failure{Contract, "conflict"}, "conflict"},
	} {
		require.Equal(t, Failure{Contract, tc.code}, AsFailure(fmt.Errorf("authority: %w", tc.err)))
	}
	for _, create := range []func(Bindings) (*Host, error){NewHosted, NewStandalone} {
		s, r, p := shop(t)
		ctx := t.Context()
		b := ports(&s)
		var denied error
		b.Load = func(context.Context, Resolve) (Snapshot, error) { return s, denied }
		h, err := create(b)
		require.NoError(t, err)
		for _, reason := range []error{acm.Forbidden, acm.DefinitionChanged, &ac.Failure{Code: 403, Data: ac.ErrorData{Reason: "FORBIDDEN"}}} {
			v, err := h.Resolve(ctx, r)
			require.NoError(t, err)
			denied = reason
			_, err = h.ReadContext(ctx, v.ViewID, p.Panels[0].ID)
			require.ErrorIs(t, err, reason)
			denied = nil
			_, err = h.ReadContext(ctx, v.ViewID, p.Panels[0].ID)
			require.Equal(t, "stale_view", AsFailure(err).Code)
		}
	}
}

func TestAuthority(t *testing.T) {
	for name, newHost := range map[string]func(Bindings) (*Host, error){"hosted": NewHosted, "standalone": NewStandalone} {
		t.Run(name, func(t *testing.T) {
			s, r, p := shop(t)
			ctx := t.Context()
			b := ports(&s)
			reads, reviews := 0, 0
			b.Query = func(ctx context.Context, id Identity, q QueryRequest) ([]Row, bool, error) {
				reads++
				require.Equal(t, s.Identity, id)
				require.Equal(t, []string{"name"}, q.Columns)
				require.True(t, q.Capability.ReadOnly)
				rows := fixture[Rows](t, "rows").Rows
				rows[0]["forbidden"] = true
				return rows, false, nil
			}
			b.Review = func(_ context.Context, id Identity, args PlanInput) (string, error) {
				reviews++
				require.Equal(t, s.Identity, id)
				require.Equal(t, map[string]any{"limit": float64(10), "state": "published"}, args.Arguments)
				require.Len(t, args.Versions, 2)
				return uid(98), nil
			}
			h, err := newHost(b)
			require.NoError(t, err)
			v, err := h.Resolve(ctx, r)
			require.NoError(t, err)
			p.ViewID = v.ViewID
			require.Equal(t, p, v)
			panel := v.Panels[0].ID
			q := fixture[Intent](t, "read")
			q.ViewID = v.ViewID
			a := fixture[Intent](t, "prepare")
			a.ViewID = v.ViewID
			m, err := h.ReadContext(ctx, v.ViewID, panel)
			require.NoError(t, err)
			require.Len(t, m.Slots, 2)
			data, _ := json.Marshal(m)
			require.NotContains(t, string(data), "in_stock")
			require.Equal(t, 0, reads+reviews)
			rows, err := h.Read(ctx, q)
			require.NoError(t, err)
			require.Equal(t, fixture[Rows](t, "rows").Rows, rows.Rows)
			plan, err := h.Prepare(ctx, a)
			require.NoError(t, err)
			require.Equal(t, uid(98), plan.PlanUUID)
			require.Equal(t, 1, reads)
			require.Equal(t, 1, reviews)
			_, err = h.Read(ctx, a)
			require.Error(t, err)
			_, err = h.ReadContext(ctx, v.ViewID, "other")
			require.Error(t, err)
			q.ItemID = a.ItemID
			_, err = h.Read(ctx, q)
			require.Error(t, err)
			original := s.Identity
			for _, mutate := range []func(*Identity){
				func(i *Identity) { i.SubjectUUID = uid(700) },
				func(i *Identity) { i.SessionUUID = uid(701) },
				func(i *Identity) { i.InstallationUUID = uid(702) },
				func(i *Identity) { i.TenantUUID = uid(703) },
				func(i *Identity) { i.Epoch = "2" },
			} {
				v, err = h.Resolve(ctx, r)
				require.NoError(t, err)
				mutate(&s.Identity)
				_, err = h.ReadContext(ctx, v.ViewID, panel)
				require.Error(t, err)
				s.Identity = original
				_, err = h.ReadContext(ctx, v.ViewID, panel)
				require.Error(t, err)
			}
			v, err = h.Resolve(ctx, r)
			require.NoError(t, err)
			h.now = func() time.Time { return time.Now().Add(6 * time.Minute) }
			_, err = h.ReadContext(ctx, v.ViewID, panel)
			require.Error(t, err)
		})
	}
}
func TestInvalidation(t *testing.T) {
	s, r, _ := shop(t)
	b := ports(&s)
	var signal func()
	var notified, unsubscribed int
	b.Events = func(ctx context.Context, _ Identity, fn func()) (func(), error) {
		signal = fn
		return func() { unsubscribed++ }, nil
	}
	h, err := NewHosted(b)
	require.NoError(t, err)
	ctx := t.Context()
	v, err := h.Resolve(ctx, r)
	require.NoError(t, err)
	stop, err := h.Subscribe(ctx, v.ViewID, func() { notified++ })
	require.NoError(t, err)
	signal()
	signal()
	stop()
	stop()
	signal()
	require.Equal(t, 1, notified)
	require.Equal(t, 1, unsubscribed)
	_, err = h.ReadContext(ctx, v.ViewID, v.DefaultPanel)
	require.Error(t, err)
	b.Query = func(ctx context.Context, _ Identity, q QueryRequest) ([]Row, bool, error) {
		s.Identity.Epoch = "changed"
		return []Row{{"name": "x"}}, false, nil
	}
	h, err = NewHosted(b)
	require.NoError(t, err)
	v, err = h.Resolve(ctx, r)
	require.NoError(t, err)
	q := fixture[Intent](t, "read")
	q.ViewID = v.ViewID
	rows, err := h.Read(ctx, q)
	require.Error(t, err)
	require.Empty(t, rows.Rows)
}
func TestDataAndPlan(t *testing.T) {
	s, r, p := shop(t)
	b := ports(&s)
	ctx := t.Context()
	key := p.Panels[0].ContextUUID
	b.Query = func(context.Context, Identity, QueryRequest) ([]Row, bool, error) {
		rows := []Row{}
		for i := 0; i < 8; i++ {
			rows = append(rows, Row{"name": i, "secret": false})
		}
		return rows, false, nil
	}
	h, _ := NewHosted(b)
	v, err := h.Resolve(ctx, r)
	require.NoError(t, err)
	q := fixture[Intent](t, "read")
	q.ViewID = v.ViewID
	rows, err := h.Read(ctx, q)
	require.NoError(t, err)
	require.Len(t, rows.Rows, 5)
	require.True(t, rows.More)
	b.Review = func(context.Context, Identity, PlanInput) (string, error) {
		m := s.Contexts[key]
		m.Context.Revision++
		s.Contexts[key] = m
		return uid(44), nil
	}
	h, _ = NewHosted(b)
	v, err = h.Resolve(ctx, r)
	require.NoError(t, err)
	a := fixture[Intent](t, "prepare")
	a.ViewID = v.ViewID
	_, err = h.Prepare(ctx, a)
	require.EqualError(t, err, "conflict")
	model := s.Contexts[key]
	model.Slots[0].State = "missing"
	model.Slots[0].Value = nil
	model.Grants["limit"] = append(model.Grants["limit"], "set")
	model.Changes = []ac.ChangeSet{{Items: []ac.Item{{Operation: ac.Operation{SlotKey: "limit", Value: 20}, Status: "pending"}}}}
	s.Contexts[key] = model
	v, err = h.Resolve(ctx, r)
	require.NoError(t, err)
	a.ViewID = v.ViewID
	_, err = h.Prepare(ctx, a)
	require.EqualError(t, err, "incomplete_input")
	s.Tenant.Items[0].HiddenFields = []string{"limit", "in_stock"}
	v, err = h.Resolve(ctx, r)
	require.NoError(t, err)
	require.Empty(t, v.Panels[0].Actions)
	b.Manager = nil
	b.Review = nil
	b.Query = nil
	h, _ = NewStandalone(b)
	v, err = h.Resolve(ctx, r)
	require.NoError(t, err)
	require.Empty(t, v.Panels[0].Data)
	require.True(t, v.Panels[0].Sections[0].Fields[0].ReadOnly)
	_, err = h.Perform(ctx, v.ViewID, v.DefaultPanel, Command{})
	require.EqualError(t, err, "forbidden")
}
func TestLayers(t *testing.T) {
	s, r, p := shop(t)
	b := ports(&s)
	b.Layouts = &MemoryLayouts{}
	h, _ := NewStandalone(b)
	ctx := t.Context()
	initial, err := h.LoadLayout(ctx, r, "user")
	require.NoError(t, err)
	next := initial
	next.Items[0].CollapsedSections = []string{"filters"}
	first, err := h.SaveLayout(ctx, r, next, uid(31))
	require.NoError(t, err)
	require.Equal(t, int64(1), first.ExpectedVersion)
	replayed, err := h.SaveLayout(ctx, r, next, uid(31))
	require.NoError(t, err)
	require.Equal(t, first, replayed)
	other := next
	other.DefaultPanel = p.DefaultPanel
	_, err = h.SaveLayout(ctx, r, other, uid(31))
	require.EqualError(t, err, "conflict")
	_, err = h.SaveLayout(ctx, r, next, uid(32))
	require.EqualError(t, err, "conflict")
	v, err := h.Resolve(ctx, r)
	require.NoError(t, err)
	require.True(t, v.Panels[0].Sections[0].Collapsed)
	s.MayConfigure["tenant"] = false
	_, err = h.SaveLayout(ctx, r, *s.Tenant, uid(33))
	require.EqualError(t, err, "forbidden")
	require.Zero(t, s.Contexts[p.Panels[0].ContextUUID].Context.Revision)
	var wg sync.WaitGroup
	ch := make(chan error, 2)
	for _, i := range []int{34, 35} {
		wg.Add(1)
		go func() { defer wg.Done(); _, err := h.SaveLayout(ctx, r, first, uid(i)); ch <- err }()
	}
	wg.Wait()
	close(ch)
	counts := 0
	for err := range ch {
		if err == nil {
			counts++
		} else {
			require.EqualError(t, err, "conflict")
		}
	}
	require.Equal(t, 1, counts)
}
