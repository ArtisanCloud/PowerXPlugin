// Package agentcontext implements the v1 object-scope state machine. It owns
// neither user sessions nor business storage. A trusted adapter authorizes every
// operation, including retries. All domain checks must be side-effect free.
package agentcontext

import (
	"context"
	"time"

	v1 "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/contract"
)

type ContextManager interface {
	GetContext(context.Context, string) (v1.Context, error)
	ListSlots(context.Context, string, PageRequest) (v1.Page[v1.Slot], error)
	GetSlot(context.Context, string, string) (v1.Slot, error)
	RegisterEvidence(context.Context, string, string, v1.Register) (v1.Evidence, error)
	GetEvidence(context.Context, string, string) (v1.Evidence, error)
	ProposeChange(context.Context, string, string, v1.Proposal) (v1.ChangeSet, error)
	ListChanges(context.Context, string, PageRequest, bool) (v1.Page[v1.ChangeSet], error)
	GetChange(context.Context, string, string) (v1.ChangeSet, error)
	EditChange(context.Context, string, string, string, v1.Edit) (v1.ChangeSet, error)
	DecideChange(context.Context, string, string, string, v1.Decision) (v1.Receipt, error)
	SaveManual(context.Context, string, string, v1.Manual) (v1.Receipt, error)
	ListRevisions(context.Context, string, PageRequest, string) (v1.Page[v1.Revision], error)
	GetRevision(context.Context, string, string) (v1.Revision, error)
	FreezeRun(context.Context, string, string, v1.Freeze) (v1.Snapshot, error)
	GetSnapshot(context.Context, string, string) (v1.Snapshot, error)
}

type PageRequest struct {
	Cursor string
	Limit  int
}

// Target is resolved from an authenticated directory, never a business DTO.
// BusinessRef and InstallationUUID are also checked on every plugin invocation.
type Target struct {
	TenantUUID, Env, ProjectUUID, ContextUUID string
	Authority, InstallationUUID               string
	BusinessRef                               v1.BusinessRef
}

type Principal struct {
	Kind, UUID               string
	SessionKind, SessionUUID string
}

type Scope struct {
	Target
	Principal
	ActorUUID string
}

type Access struct {
	Scope
	Archived bool
	// Allows is a current per-field grant for read, set, update, clear, remove,
	// lock, unlock, restore, confirm, reject or execute. It must not infer rights
	// from the manifest, UI state, model output or the request body.
	Allows func(key, action string) bool
	// Origin is verified by the adapter for new proposals and manual requests.
	Origin string
	// Explicit is proof of an authenticated human interaction for this request.
	Explicit bool
	// Manual proof for an edit is supplied by the trusted interaction layer,
	// not by the model and not by extending the v1 Edit DTO.
	EditSource *v1.Source
	// Extra domain approval is distinct from the user's selection of items.
	Approve func(context.Context, v1.ChangeSet, v1.Decision, Impact) error
	// AuthorizeRun checks the exact approved input set, run ID and revision.
	AuthorizeRun func(context.Context, v1.Freeze) error
}

type Authorizer func(ctx context.Context, operation, contextUUID string) (Access, error)

type Definition struct {
	SkillID, SkillVersion string
	Manifest              v1.Manifest
}

type DefinitionResolver func(ctx context.Context, scope Scope, skillID string) (Definition, error)

// Stores return detached views. Transact must lock the record, execute fn once,
// commit all its changes atomically or roll back, including receipts/outbox.
// An absent record is initialized only by OpenContext with a reserved UUID.
type ContextStore interface {
	Read(context.Context, Scope, string, *int64) (*State, error)
	Transact(ctx context.Context, scope Scope, contextUUID, idempotencyKey, requestDigest string, fn func(*State) error) error
}

type DomainPolicy interface {
	Validate(context.Context, Scope, v1.Context, []v1.Operation, map[string]v1.Slot) error
	Impact(context.Context, Scope, v1.Context, map[string]v1.Slot) (Impact, error)
}

type Impact struct {
	BusinessVersion string
	// Attach each consequence to the selected operation(s) that cause it.
	// Never report a stale impact map for a different selection.
	ByKey          map[string][]string
	ReviewRequired bool
}

type Resolution struct {
	// Fingerprint identifies an immutable source revision. Shared requires the
	// source itself to be shared and readable by the current principal.
	Fingerprint string
	Shared      bool
}

type EvidenceResolver interface {
	Resolve(context.Context, Scope, v1.Source) (Resolution, error)
}

type Delivery struct {
	Target    Target
	PrivateTo *Principal
	Event     v1.Event
}

type EventSink interface {
	Publish(context.Context, Delivery) error
}

// A remote adapter must hold a verified one-shot project permit until fn's
// transaction ends. It must reconcile uncertain outcomes with the original key.
type Fence func(ctx context.Context, scope Scope, op, key, digest string, fn func() error) error

type Options struct {
	Store       ContextStore
	Authorize   Authorizer
	Definitions DefinitionResolver
	Evidence    EvidenceResolver
	Domain      DomainPolicy
	Fence       Fence
	Now         func() time.Time
	CursorKey   []byte
}

type Manager struct{ opts Options }

var _ ContextManager = (*Manager)(nil)
