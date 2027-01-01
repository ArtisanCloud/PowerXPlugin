import { httpMethods, resources } from './agent-context-http'
import { matchesRule } from './agent-context-wire'
export { schemaVersion } from './agent-context-http'

/** PowerX 034 object-scope v1. The embedding app owns authentication and grants. */
export const contract = 'powerx.agent-context/v1' as const
export type Value = string | number | boolean
export type Source =
  | { kind: 'manual'; reason: string }
  | { kind: 'conversation'; session_uuid: string; message_uuid: string }
  | { kind: 'attachment'; attachment_uuid: string; file_revision: number; locator: string }
  | { kind: 'adapter'; record_ref: string; record_version: string }
export interface Evidence {
  evidence_uuid: string
  context_uuid: string
  source: Source
  captured_at: string
  visibility: 'private' | 'shared'
  captured_by: string
}
export interface Policy {
  editable: boolean
  clearable: boolean
  removable: boolean
  lockable: boolean
  confirmation: 'manual_save' | 'review'
  sources: Source['kind'][]
}
export interface Definition {
  key: string
  label: string
  labels?: string[]
  group: string
  group_label: string
  type: 'string' | 'boolean' | 'integer' | 'number'
  required: boolean
  depends_on?: string[]
  policy: Policy
  unit?: string
  minimum?: number
  maximum?: number
  options?: string[]
}
export interface Manifest {
  contract: typeof contract
  definition_revision: string
  allow_dynamic: boolean
  validator_capability?: string
  slots: Definition[]
}
export interface BusinessRef {
  plugin_id: string
  object_type: string
  object_id: string
}
export interface ProjectInput {
  name: string
  description?: string
  business_ref?: BusinessRef
}
export interface Project extends ProjectInput {
  project_uuid: string
  tenant_uuid: string
  owner_uuid: string
  version: number
  status: 'active' | 'archived'
  created_at: string
  updated_at: string
}
export interface Session {
  session_kind: 'chat' | 'service'
  session_uuid: string
}
export interface Binding extends Session {
  project_uuid: string
  version: number
}
export type Owner =
  | { scope: 'object'; project_uuid: string }
  | ({ scope: 'session' } & Session)
  | { scope: 'user'; project_uuid: string; user_uuid: string }
  | { scope: 'scenario'; project_uuid: string; scenario_uuid: string }
  | { scope: 'run'; run_uuid: string; parent_context_uuid: string }
export type ObjectContext = Context & { owner: Extract<Owner, { scope: 'object' }> }
export interface Context {
  tenant_uuid: string
  context_uuid: string
  owner: Owner
  authority: 'core' | 'plugin'
  revision: number
  definition_revision: string
  skill_id: string
  skill_version: string
}
export interface Slot {
  slot_uuid: string
  context_uuid: string
  definition: Definition
  origin: 'skill' | 'dynamic'
  state: 'missing' | 'confirmed' | 'removed'
  locked: boolean
  version: number
  value?: Value
  evidence_uuids: string[]
  updated_at: string
}
export type Operation = { slot_key: string; expected_version: number; evidence_uuids: string[] } & (
  | { action: 'set'; value: Value; unit?: string; definition?: Definition }
  | { action: 'update'; value: Value; unit?: string }
  | { action: 'clear' | 'remove' | 'lock' | 'unlock' }
  | { action: 'restore'; revision_uuid: string }
)
export type Action = Operation['action'] | 'confirm' | 'reject'
export interface Proposal {
  expected_revision: number
  definition_revision: string
  operations: Operation[]
}
export interface Item {
  item_uuid: string
  operation: Operation
  previous_value?: Value
  impacts: string[]
  status: 'pending' | 'confirmed' | 'rejected' | 'expired' | 'conflicted'
}
export interface ChangeSet {
  change_uuid: string
  context_uuid: string
  owner_uuid: string
  version: number
  base_revision: number
  definition_revision: string
  expires_at: string
  origin: Source['kind']
  items: Item[]
}
export interface ChangeVersion {
  expected_revision: number
  expected_change_version: number
}
export interface Decision extends ChangeVersion {
  action: 'confirm' | 'reject'
  item_uuids: string[]
}
export interface Edit extends ChangeVersion {
  item_uuid: string
  operation: Operation
}
export interface Receipt {
  context_uuid: string
  revision: number
  receipt_uuid: string
  revision_uuids: string[]
  change?: ChangeSet
}
export interface Revision {
  revision_uuid: string
  context_uuid: string
  revision: number
  actor_uuid: string
  committed_at: string
  action: Operation['action']
  change_uuid?: string
  item_uuid?: string
  restored_from?: string
  slot: Slot
  evidence_uuids: string[]
}
export interface Freeze {
  expected_revision: number
  definition_revision: string
  slot_keys: string[]
  run_uuid: string
}
export interface Snapshot {
  snapshot_uuid: string
  context_uuid: string
  run_uuid: string
  definition_revision: string
  revision: number
  frozen_at: string
  slots: Slot[]
}
export interface Page<T> {
  items: T[]
  next_cursor?: string
}
export interface PageQuery {
  cursor?: string
  limit?: number
}
export type Reason =
  | 'INVALID_REQUEST'
  | 'UNAUTHENTICATED'
  | 'FORBIDDEN'
  | 'NOT_FOUND'
  | 'VERSION_CONFLICT'
  | 'IDEMPOTENCY_CONFLICT'
  | 'BINDING_CONFLICT'
  | 'PROJECT_ARCHIVED'
  | 'DEFINITION_CHANGED'
  | 'INVALID_STATE'
  | 'CHANGE_EXPIRED'
  | 'EVIDENCE_STALE'
  | 'IMPACT_CHANGED'
  | 'INVALID_VALUE'
  | 'POLICY_DENIED'
  | 'REVIEW_REQUIRED'
  | 'SLOT_LOCKED'
  | 'UNSUPPORTED_CONTRACT'
  | 'AUTHORITY_UNAVAILABLE'
export class ContextError extends Error {
  constructor(
    readonly reason: Reason,
    readonly currentRevision?: number,
    readonly currentVersion?: number,
  ) {
    super(reason)
  }
}
export function uuid(id: string): string {
  if (
    typeof id !== 'string' ||
    !/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/.test(id)
  )
    throw new ContextError('INVALID_REQUEST')
  return id
}
export type Request = (
  path: string,
  options: {
    method: 'GET' | 'POST' | 'PATCH'
    headers: Record<string, string>
    query?: PageQuery & { slot_uuid?: string; pending_only?: boolean }
    body?: unknown
    signal?: AbortSignal
  },
) => Promise<unknown>

type OperationID = keyof typeof httpMethods
type Query = PageQuery & { slot_uuid?: string; pending_only?: boolean }

export function isContextManifest(value: unknown): value is Manifest {
  return matchesRule(resources['skill-manifest'], value)
}

function matchesTarget(id: OperationID, ids: string[], data: unknown) {
  const fields = Array.from(httpMethods[id].path.matchAll(/\{(\w+)\}/g), (match) => match[1]!)
  const obj = data as Record<string, unknown>
  const entries = (Array.isArray(obj.items) && id.startsWith('List') ? obj.items : [obj]) as Record<
    string,
    unknown
  >[]
  return entries.every((row) => {
    for (const [i, field] of fields.entries()) {
      // Context ownership, revision slots and receipt changes are nested.
      const source =
        field === 'project_uuid' && row.owner
          ? row.owner
          : field === 'change_uuid' && id === 'DecideChange'
            ? row.change
            : row
      if (!source || (source as Record<string, unknown>)[field] !== ids[i]) return false
    }
    const context = row.context_uuid
    if (context) {
      if (row.slot && (row.slot as Slot).context_uuid !== context) return false
      if (row.change && (row.change as ChangeSet).context_uuid !== context) return false
      if (Array.isArray(row.slots) && row.slots.some((s) => s.context_uuid !== context)) return false
    }
    return true
  })
}

// Compare a replay with its original request, never the current fact watermark.
export function matchesReceipt(receipt: Receipt, request: Decision | Proposal) {
  const nil = '00000000-0000-0000-0000-000000000000'
  if (receipt.receipt_uuid === nil || receipt.revision_uuids.includes(nil)) return false
  if ('operations' in request)
    return (
      receipt.revision === request.expected_revision + 1 &&
      receipt.revision_uuids.length === request.operations.length
    )

  const change = receipt.change
  const adopting = request.action === 'confirm'
  const selected = new Set(request.item_uuids)
  if (
    !change ||
    change.base_revision !== request.expected_revision ||
    change.version !== request.expected_change_version + 1 ||
    receipt.revision !== request.expected_revision + (adopting ? 1 : 0) ||
    receipt.revision_uuids.length !== (adopting ? selected.size : 0)
  ) return false

  const seen = new Set<string>()
  for (const { item_uuid, status } of change.items) {
    if (item_uuid === nil || seen.has(item_uuid)) return false
    seen.add(item_uuid)
    if (selected.delete(item_uuid)) {
      if (status !== (adopting ? 'confirmed' : 'rejected')) return false
    } else if (status !== (adopting ? 'conflicted' : 'pending')) {
      // Only a later decision can preserve a previously rejected, unselected item.
      if (request.expected_change_version === 1 || status !== 'rejected') return false
    }
  }
  return selected.size === 0
}

function unwrap<T>(id: OperationID, ids: string[], value: unknown, body?: unknown): T {
  const method = httpMethods[id]
  const envelope = value as {
    code: number
    data: { reason: Reason; current_revision?: number; current_version?: number }
  }
  if (matchesRule(resources.error, value)) {
    const data = envelope.data
    throw new ContextError(data.reason, data.current_revision, data.current_version)
  }
  if (
    !matchesRule(method.response, value) ||
    !matchesTarget(id, ids, envelope.data) ||
    ((id === 'DecideChange' || id === 'SaveManual') &&
      !matchesReceipt(envelope.data as unknown as Receipt, body as Decision | Proposal))
  ) {
    // A malformed write response cannot establish whether the server committed.
    throw new ContextError(method.method === 'GET' ? 'INVALID_STATE' : 'AUTHORITY_UNAVAILABLE')
  }
  return envelope.data as T
}

// Paths include /api/v1. Supply a transport returning the original status
// envelope. Explicit keys are owned by the caller and reused after uncertainty.
export function createAgentContextClient(request: Request) {
  function path(op: OperationID, ids: string[]) {
    let i = 0
    return httpMethods[op].path.replace(/\{\w+\}/g, () => uuid(ids[i++]!))
  }
  const headers = { 'X-PowerX-Context-Contract': contract }
  function read<T>(op: OperationID, ids: string[], query?: Query, signal?: AbortSignal) {
    const method = httpMethods[op]
    const url = path(op, ids)
    if (method.method !== 'GET' || !matchesRule(method.query, query === undefined ? {} : query))
      return Promise.reject(new ContextError('INVALID_REQUEST'))
    return request(url, { method: method.method, headers: { ...headers }, query, signal }).then(
      (value) => unwrap<T>(op, ids, value),
    )
  }
  async function write<T>(op: OperationID, ids: string[], key: string, body: unknown) {
    const method = httpMethods[op]
    if (method.body === null || !matchesRule(method.body, body))
      throw new ContextError('INVALID_REQUEST')
    return unwrap<T>(
      op,
      ids,
      await request(path(op, ids), {
        method: method.method,
        headers: { ...headers, 'Content-Type': 'application/json', 'Idempotency-Key': uuid(key) },
        body,
      }),
      body,
    )
  }
  return {
    ListProjects: (q?: PageQuery, s?: AbortSignal) => read<Page<Project>>('ListProjects', [], q, s),
    CreateProject: (key: string, body: ProjectInput) => write<Project>('CreateProject', [], key, body),
    GetProject: (id: string, s?: AbortSignal) => read<Project>('GetProject', [id], undefined, s),
    SetProjectStatus: (
      id: string,
      key: string,
      body: { status: Project['status']; expected_version: number },
    ) => write<Project>('SetProjectStatus', [id], key, body),
    BindSession: (id: string, key: string, body: Session & { expected_binding_version: 0 }) =>
      write<Binding>('BindSession', [id], key, body),
    ListBindings: (id: string, q?: PageQuery, s?: AbortSignal) =>
      read<Page<Binding>>('ListBindings', [id], q, s),
    ListContexts: (id: string, q?: PageQuery, s?: AbortSignal) =>
      read<Page<Context>>('ListContexts', [id], q, s),
    OpenContext: (id: string, key: string, body: Pick<Context, 'skill_id' | 'definition_revision'>) =>
      write<Context>('OpenContext', [id], key, body),
    GetContext: (id: string, s?: AbortSignal) => read<Context>('GetContext', [id], undefined, s),
    ListSlots: (id: string, q?: PageQuery, s?: AbortSignal) => read<Page<Slot>>('ListSlots', [id], q, s),
    GetSlot: (id: string, ref: string, s?: AbortSignal) =>
      read<Slot>('GetSlot', [id, ref], undefined, s),
    RegisterEvidence: (id: string, key: string, body: { source: Source }) =>
      write<Evidence>('RegisterEvidence', [id], key, body),
    GetEvidence: (id: string, ref: string, s?: AbortSignal) =>
      read<Evidence>('GetEvidence', [id, ref], undefined, s),
    ProposeChange: (id: string, key: string, body: Proposal) =>
      write<ChangeSet>('ProposeChange', [id], key, body),
    ListChanges: (id: string, q?: PageQuery & { pending_only?: boolean }, s?: AbortSignal) =>
      read<Page<ChangeSet>>('ListChanges', [id], q, s),
    GetChange: (id: string, ref: string, s?: AbortSignal) =>
      read<ChangeSet>('GetChange', [id, ref], undefined, s),
    EditChange: (id: string, ref: string, key: string, body: Edit) =>
      write<ChangeSet>('EditChange', [id, ref], key, body),
    DecideChange: (id: string, ref: string, key: string, body: Decision) =>
      write<Receipt>('DecideChange', [id, ref], key, body),
    SaveManual: (id: string, key: string, body: Proposal & { acknowledged: true }) =>
      write<Receipt>('SaveManual', [id], key, body),
    ListRevisions: (id: string, q?: PageQuery & { slot_uuid?: string }, s?: AbortSignal) =>
      read<Page<Revision>>('ListRevisions', [id], q, s),
    GetRevision: (id: string, ref: string, s?: AbortSignal) =>
      read<Revision>('GetRevision', [id, ref], undefined, s),
    FreezeRun: (id: string, key: string, body: Freeze) => write<Snapshot>('FreezeRun', [id], key, body),
    GetSnapshot: (id: string, ref: string, s?: AbortSignal) =>
      read<Snapshot>('GetSnapshot', [id, ref], undefined, s),
  }
}
export type Client = ReturnType<typeof createAgentContextClient>
