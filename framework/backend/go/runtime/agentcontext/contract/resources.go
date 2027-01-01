package contract

// All identifiers crossing v1 boundaries are UUIDs except opaque business
// references, versioned skill IDs and stable definition keys.
type BusinessRef struct {
	PluginID   string `json:"plugin_id"`
	ObjectType string `json:"object_type"`
	ObjectID   string `json:"object_id"`
}

type Project struct {
	ProjectUUID string       `json:"project_uuid"`
	TenantUUID  string       `json:"tenant_uuid"`
	OwnerUUID   string       `json:"owner_uuid"`
	Name        string       `json:"name"`
	Description *string      `json:"description,omitempty"`
	BusinessRef *BusinessRef `json:"business_ref,omitempty"`
	Status      string       `json:"status"`
	Version     int64        `json:"version"`
	CreatedAt   string       `json:"created_at"`
	UpdatedAt   string       `json:"updated_at"`
}

type Bind struct {
	SessionKind            string `json:"session_kind"`
	SessionUUID            string `json:"session_uuid"`
	ExpectedBindingVersion int64  `json:"expected_binding_version"`
}

type Binding struct {
	SessionKind string `json:"session_kind"`
	SessionUUID string `json:"session_uuid"`
	ProjectUUID string `json:"project_uuid"`
	Version     int64  `json:"version"`
}

type Context struct {
	TenantUUID         string `json:"tenant_uuid"`
	ContextUUID        string `json:"context_uuid"`
	Owner              Owner  `json:"owner"`
	Authority          string `json:"authority"`
	Revision           int64  `json:"revision"`
	DefinitionRevision string `json:"definition_revision"`
	SkillID            string `json:"skill_id"`
	SkillVersion       string `json:"skill_version"`
}

type Owner struct {
	Scope             string `json:"scope"`
	ProjectUUID       string `json:"project_uuid,omitempty"`
	SessionKind       string `json:"session_kind,omitempty"`
	SessionUUID       string `json:"session_uuid,omitempty"`
	UserUUID          string `json:"user_uuid,omitempty"`
	ScenarioUUID      string `json:"scenario_uuid,omitempty"`
	RunUUID           string `json:"run_uuid,omitempty"`
	ParentContextUUID string `json:"parent_context_uuid,omitempty"`
}

type Open struct {
	SkillID            string `json:"skill_id"`
	DefinitionRevision string `json:"definition_revision"`
}

type Slot struct {
	SlotUUID      string     `json:"slot_uuid"`
	ContextUUID   string     `json:"context_uuid"`
	Definition    Definition `json:"definition"`
	Origin        string     `json:"origin"`
	State         string     `json:"state"`
	Version       int64      `json:"version"`
	Locked        bool       `json:"locked"`
	Value         any        `json:"value,omitempty"`
	EvidenceUUIDs []string   `json:"evidence_uuids"`
	UpdatedAt     string     `json:"updated_at"`
}

type Source struct {
	Kind           string `json:"kind"`
	SessionUUID    string `json:"session_uuid,omitempty"`
	MessageUUID    string `json:"message_uuid,omitempty"`
	AttachmentUUID string `json:"attachment_uuid,omitempty"`
	FileRevision   int64  `json:"file_revision,omitempty"`
	Locator        string `json:"locator,omitempty"`
	Reason         string `json:"reason,omitempty"`
	RecordRef      string `json:"record_ref,omitempty"`
	RecordVersion  string `json:"record_version,omitempty"`
}

type Register struct {
	Source Source `json:"source"`
}

type Evidence struct {
	EvidenceUUID string `json:"evidence_uuid"`
	ContextUUID  string `json:"context_uuid"`
	Source       Source `json:"source"`
	CapturedAt   string `json:"captured_at"`
	Visibility   string `json:"visibility"`
	CapturedBy   string `json:"captured_by"`
}

type ChangeSet struct {
	ChangeUUID         string `json:"change_uuid"`
	ContextUUID        string `json:"context_uuid"`
	OwnerUUID          string `json:"owner_uuid"`
	Version            int64  `json:"version"`
	BaseRevision       int64  `json:"base_revision"`
	DefinitionRevision string `json:"definition_revision"`
	ExpiresAt          string `json:"expires_at"`
	Origin             string `json:"origin"`
	Items              []Item `json:"items"`
}

type Item struct {
	ItemUUID      string    `json:"item_uuid"`
	Operation     Operation `json:"operation"`
	Status        string    `json:"status"`
	Impacts       []string  `json:"impacts"`
	PreviousValue any       `json:"previous_value,omitempty"`
}

type Operation struct {
	Action          string      `json:"action"`
	SlotKey         string      `json:"slot_key"`
	ExpectedVersion int64       `json:"expected_version"`
	EvidenceUUIDs   []string    `json:"evidence_uuids"`
	Value           any         `json:"value,omitempty"`
	Unit            string      `json:"unit,omitempty"`
	Definition      *Definition `json:"definition,omitempty"`
	RevisionUUID    string      `json:"revision_uuid,omitempty"`
}

type Proposal struct {
	ExpectedRevision   int64       `json:"expected_revision"`
	DefinitionRevision string      `json:"definition_revision"`
	Operations         []Operation `json:"operations"`
}

type Manual struct {
	Proposal
	Acknowledged bool `json:"acknowledged"`
}

type Edit struct {
	ExpectedChangeVersion int64     `json:"expected_change_version"`
	ExpectedRevision      int64     `json:"expected_revision"`
	ItemUUID              string    `json:"item_uuid"`
	Operation             Operation `json:"operation"`
}

type Decision struct {
	Action                string   `json:"action"`
	ItemUUIDs             []string `json:"item_uuids"`
	ExpectedChangeVersion int64    `json:"expected_change_version"`
	ExpectedRevision      int64    `json:"expected_revision"`
}

type Revision struct {
	RevisionUUID  string   `json:"revision_uuid"`
	ContextUUID   string   `json:"context_uuid"`
	Revision      int64    `json:"revision"`
	ActorUUID     string   `json:"actor_uuid"`
	Action        string   `json:"action"`
	ChangeUUID    string   `json:"change_uuid,omitempty"`
	ItemUUID      string   `json:"item_uuid,omitempty"`
	RestoredFrom  string   `json:"restored_from,omitempty"`
	Slot          Slot     `json:"slot"`
	EvidenceUUIDs []string `json:"evidence_uuids"`
	CommittedAt   string   `json:"committed_at"`
}

type Receipt struct {
	ContextUUID   string     `json:"context_uuid"`
	Revision      int64      `json:"revision"`
	ReceiptUUID   string     `json:"receipt_uuid"`
	RevisionUUIDs []string   `json:"revision_uuids"`
	Change        *ChangeSet `json:"change,omitempty"`
}

type Freeze struct {
	RunUUID            string   `json:"run_uuid"`
	ExpectedRevision   int64    `json:"expected_revision"`
	DefinitionRevision string   `json:"definition_revision"`
	SlotKeys           []string `json:"slot_keys"`
}

type Snapshot struct {
	SnapshotUUID       string `json:"snapshot_uuid"`
	ContextUUID        string `json:"context_uuid"`
	Revision           int64  `json:"revision"`
	RunUUID            string `json:"run_uuid"`
	DefinitionRevision string `json:"definition_revision"`
	FrozenAt           string `json:"frozen_at"`
	Slots              []Slot `json:"slots"`
}

type Event struct {
	Contract      string `json:"contract"`
	EventUUID     string `json:"event_uuid"`
	Type          string `json:"type"`
	ContextUUID   string `json:"context_uuid,omitempty"`
	Revision      int64  `json:"revision,omitempty"`
	ChangeUUID    string `json:"change_uuid,omitempty"`
	ChangeVersion int64  `json:"change_version,omitempty"`
	ProjectUUID   string `json:"project_uuid,omitempty"`
	Version       int64  `json:"version,omitempty"`
	OccurredAt    string `json:"occurred_at"`
}

type Page[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"next_cursor,omitempty"`
}

type Failure struct {
	Code    int       `json:"code"`
	Message string    `json:"message"`
	Data    ErrorData `json:"data"`
}

type ErrorData struct {
	Reason          string `json:"reason"`
	TraceID         string `json:"trace_id"`
	CurrentRevision *int64 `json:"current_revision,omitempty"`
	CurrentVersion  *int64 `json:"current_version,omitempty"`
}

func (f *Failure) Error() string { return f.Data.Reason }

type ModelOutput struct {
	Intent      string       `json:"intent"`
	Proposal    *Proposal    `json:"proposal,omitempty"`
	SlotKeys    []string     `json:"slot_keys,omitempty"`
	Assumptions []Assumption `json:"assumptions,omitempty"`
}

type Assumption struct {
	SlotKey string `json:"slot_key"`
	Value   any    `json:"value"`
	Unit    string `json:"unit,omitempty"`
}
