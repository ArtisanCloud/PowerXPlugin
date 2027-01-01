package agentpanel

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"sync"
	"time"

	domain "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext"
	"github.com/google/uuid"
)

// PanelHost is a logical SDK. Authentication lives in ctx, never inside
// Intent. Subscribe signals invalidation only. There is no execution method.
type PanelHost interface {
	Resolve(context.Context, Resolve) (Projection, error)
	ReadContext(context.Context, string, string) (ContextView, error)
	Perform(context.Context, string, string, Command) (Result, error)
	Read(context.Context, Intent) (Rows, error)
	Prepare(context.Context, Intent) (Prepared, error)
	LoadLayout(context.Context, Resolve, string) (Layout, error)
	SaveLayout(context.Context, Resolve, Layout, string) (Layout, error)
	Subscribe(context.Context, string, func()) (func(), error)
}

// Bindings are registered by a trusted host or standalone composition root.
// Load must return a fresh snapshot authorized for the calling principal.
// Manager must repeat 034 authorization and hold its transaction fence.
// Query is a read-only capability. Review creates a plan reference only.
type Bindings struct {
	Load    func(context.Context, Resolve) (Snapshot, error)
	Manager func(context.Context, Identity, string) (domain.ContextManager, error)
	Human   func(context.Context, Identity) bool
	Query   func(context.Context, Identity, QueryRequest) ([]Row, bool, error)
	Review  func(context.Context, Identity, PlanInput) (string, error)
	Events  func(context.Context, Identity, func()) (func(), error)
	Layouts LayoutStore
}
type lease struct {
	request                           Resolve
	identity                          Identity
	release, dependencies, projection string
	deadline                          time.Time
}
type Host struct {
	port  Bindings
	mu    sync.Mutex
	views map[string]lease
	now   func() time.Time
}

var _ PanelHost = (*Host)(nil)

func NewHosted(b Bindings) (*Host, error) {
	if b.Load == nil {
		return nil, failure("unavailable")
	}
	return &Host{port: b, views: map[string]lease{}, now: time.Now}, nil
}

// NewStandalone deliberately uses the same enforcement as a hosted adapter.
// Supplying a local manager does not grant any permissions.
func NewStandalone(b Bindings) (*Host, error) { return NewHosted(b) }

func (h *Host) load(ctx context.Context, r Resolve) (Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	if r.Contract != Contract {
		return Snapshot{}, failure("unsupported_contract")
	}
	if validate("Resolve", r) != nil {
		return Snapshot{}, failure("invalid_panel")
	}
	s, err := h.port.Load(ctx, r)
	if err != nil {
		return Snapshot{}, err
	}
	if !s.identityOK(r) {
		return Snapshot{}, failure("forbidden")
	}
	// Capabilities can only narrow grants. Do not mutate host-owned maps.
	contexts := make(map[string]ContextView, len(s.Contexts))
	for k, v := range s.Contexts {
		if h.port.Manager == nil || h.port.Human == nil {
			v.ReadOnly = true
		}
		contexts[k] = v
	}
	s.Contexts = contexts
	panels := make(map[string]PanelGrant, len(s.Panels))
	for k, g := range s.Panels {
		if h.port.Query == nil {
			g.Columns = nil
		}
		if h.port.Review == nil {
			g.Inputs = nil
		}
		panels[k] = g
	}
	s.Panels = panels
	if h.port.Layouts != nil {
		for _, layer := range []string{"tenant", "user"} {
			v, err := h.port.Layouts.Load(ctx, layoutKey(s, layer))
			if err != nil {
				return Snapshot{}, err
			}
			if v == nil {
				continue
			}
			if v.Layer != layer {
				return Snapshot{}, failure("invalid_panel")
			}
			if layer == "tenant" {
				s.Tenant = v
			} else {
				s.User = v
			}
		}
	}
	return s, ctx.Err()
}
func shape(v Projection) string {
	b, _ := json.Marshal(v)
	return DigestBytes(b)
}
func (h *Host) Resolve(ctx context.Context, r Resolve) (Projection, error) {
	s, err := h.load(ctx, r)
	if err != nil {
		return Projection{}, err
	}
	id := uuid.NewString()
	v, err := Project(r, id, s)
	if err != nil {
		return Projection{}, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	for k, l := range h.views {
		if !l.deadline.After(now) {
			delete(h.views, k)
		}
	}
	if len(h.views) >= 4096 {
		return Projection{}, failure("unavailable")
	}
	h.views[id] = lease{r, s.Identity, s.Release.Digest, s.Release.DependencyDigest, shape(v), now.Add(5 * time.Minute)}
	return v, nil
}
func (h *Host) Invalidate(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.views, id)
}

type selection struct {
	request    Resolve
	snap       Snapshot
	projection Projection
	render     *rendered
}

// A denied or superseded authority binding cannot become valid again by
// retrying the old view after access has been restored.
func (h *Host) authorityError(id string, err error) error {
	switch AsFailure(err).Code {
	case "forbidden", "stale_view", "unsupported_contract":
		h.Invalidate(id)
	}
	return err
}

func (h *Host) check(ctx context.Context, id, panel string) (selection, error) {
	h.mu.Lock()
	l, ok := h.views[id]
	h.mu.Unlock()
	if !ok || !l.deadline.After(h.now()) {
		return selection{}, failure("stale_view")
	}
	s, err := h.load(ctx, l.request)
	if err != nil {
		return selection{}, h.authorityError(id, err)
	}
	if s.Identity != l.identity || s.Release.Digest != l.release || s.Release.DependencyDigest != l.dependencies {
		h.Invalidate(id)
		return selection{}, failure("stale_view")
	}
	projection, views, err := s.projection(l.request, id)
	if err != nil {
		return selection{}, err
	}
	if shape(projection) != l.projection {
		h.Invalidate(id)
		return selection{}, failure("stale_view")
	}
	if panel != "" && views[panel] == nil {
		return selection{}, failure("forbidden")
	}
	h.mu.Lock()
	_, ok = h.views[id]
	h.mu.Unlock()
	if !ok || !l.deadline.After(h.now()) {
		return selection{}, failure("stale_view")
	}
	return selection{l.request, s, projection, views[panel]}, ctx.Err()
}
func (h *Host) selectPanel(ctx context.Context, id, panel string) (selection, error) {
	if panel == "" {
		return selection{}, failure("forbidden")
	}
	return h.check(ctx, id, panel)
}
func (h *Host) ReadContext(ctx context.Context, id, panel string) (ContextView, error) {
	v, err := h.selectPanel(ctx, id, panel)
	if err != nil {
		return ContextView{}, err
	}
	// The authority may share a snapshot with other panels. Keep it immutable.
	data, err := json.Marshal(v.render.model)
	if err != nil {
		return ContextView{}, failure("unavailable")
	}
	var out ContextView
	if json.Unmarshal(data, &out) != nil {
		return ContextView{}, failure("unavailable")
	}
	return out, nil
}
func (h *Host) target(ctx context.Context, in Intent, kind string) (selection, error) {
	if in.Kind != kind || validate("Intent", in) != nil {
		return selection{}, failure("invalid_panel")
	}
	v, err := h.selectPanel(ctx, in.ViewID, in.PanelID)
	if err != nil {
		return selection{}, err
	}
	if CheckIntent(in, v.projection) != nil {
		return selection{}, failure("forbidden")
	}
	return v, nil
}
func (h *Host) Read(ctx context.Context, in Intent) (Rows, error) {
	if h.port.Query == nil {
		return Rows{}, failure("unavailable")
	}
	v, err := h.target(ctx, in, "read")
	if err != nil {
		return Rows{}, err
	}
	q, err := v.render.query(in.ItemID, v.snap.Release.catalog.lookup(v.render.panel.Source))
	if err != nil {
		return Rows{}, err
	}
	allowed := slices.Clone(q.Columns)
	rows, more, err := h.port.Query(ctx, v.snap.Identity, q)
	if err != nil {
		return Rows{}, h.authorityError(in.ViewID, err)
	}
	if _, err = h.target(ctx, in, "read"); err != nil {
		return Rows{}, err
	}
	result := Rows{Contract: Contract, ViewID: in.ViewID, PanelID: in.PanelID, ItemID: in.ItemID, Rows: []Row{}, More: more}
	for _, row := range rows {
		projected := Row{}
		for _, key := range allowed {
			if value, ok := row[key]; ok {
				projected[key] = value
			}
		}
		if len(projected) == 0 {
			continue
		}
		if int64(len(result.Rows)) >= q.Binding.Limit {
			result.More = true
			break
		}
		result.Rows = append(result.Rows, projected)
	}
	if CheckRows(result, in, v.projection, q.Binding.Limit) != nil {
		return Rows{}, failure("invalid_panel")
	}
	return result, nil
}
func (s selection) plan(in Intent) (PlanInput, error) {
	return s.render.plan(in.ItemID, s.snap.Release.catalog.lookup(s.render.panel.Source), s.snap.Panels[in.PanelID])
}
func (h *Host) Prepare(ctx context.Context, in Intent) (Prepared, error) {
	if h.port.Review == nil {
		return Prepared{}, failure("unavailable")
	}
	v, err := h.target(ctx, in, "prepare")
	if err != nil {
		return Prepared{}, err
	}
	args, err := v.plan(in)
	if err != nil {
		return Prepared{}, err
	}
	id, err := h.port.Review(ctx, v.snap.Identity, args)
	if err != nil {
		return Prepared{}, h.authorityError(in.ViewID, err)
	}
	latest, err := h.target(ctx, in, "prepare")
	if err != nil {
		return Prepared{}, err
	}
	current, err := latest.plan(in)
	if err != nil || !reflect.DeepEqual(args, current) {
		return Prepared{}, failure("conflict")
	}
	out := Prepared{Contract, in.ViewID, in.PanelID, in.ItemID, id}
	if CheckPrepared(out, in) != nil || id == uuid.Nil.String() {
		return Prepared{}, failure("invalid_panel")
	}
	return out, nil
}
func (h *Host) Subscribe(ctx context.Context, id string, notify func()) (func(), error) {
	if h.port.Events == nil || notify == nil {
		return nil, failure("unavailable")
	}
	v, err := h.check(ctx, id, "")
	if err != nil {
		return nil, err
	}
	sub, cancel := context.WithCancel(ctx)
	callback := sync.OnceFunc(func() {
		if sub.Err() != nil {
			return
		}
		h.Invalidate(id)
		notify()
	})
	stop, err := h.port.Events(sub, v.snap.Identity, callback)
	if err != nil || stop == nil {
		cancel()
		if err != nil {
			return nil, h.authorityError(id, err)
		}
		return nil, failure("unavailable")
	}
	done := sync.OnceFunc(func() { cancel(); stop() })
	context.AfterFunc(sub, done)
	return done, nil
}
