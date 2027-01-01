import {
  ContextError,
  uuid,
  matchesReceipt,
  type Action,
  type ChangeSet,
  type Receipt,
  type Evidence,
} from '../agent-context'
import {
  createAgentContextActions,
  type ContextActionOptions,
  type ContextIntent,
} from '../agent-context-actions'
import { httpMethods, rules } from '../agent-context-http'
import { matchesRule } from '../agent-context-wire'
import type { ContextView, Permission } from './projection'
import type { PanelView } from './messages'
import { PanelError } from './wire'

export type Result = Receipt | ChangeSet
export type Perform = (
  viewId: string,
  panelId: string,
  intent: ContextIntent,
  key: string,
  signal: AbortSignal,
) => Promise<Result>
export type ReadSources = (
  viewId: string,
  panelId: string,
  ids: string[],
  signal: AbortSignal,
) => Promise<Evidence[]>

/** The host supplies an already scoped 034 client. No URL or principal comes from the panel. */
export function bindContextActions(
  scope: (
    viewId: string,
    panelId: string,
    signal: AbortSignal,
  ) => Promise<Omit<ContextActionOptions, 'signal' | 'readBack'>>,
): { perform: Perform; readSources: ReadSources } {
  return {
    async perform(viewId, panelId, intent, key, signal) {
      const options = await scope(viewId, panelId, signal)
      let result: Result | undefined
      await createAgentContextActions({
        ...options,
        signal,
        readBack: async (value) => {
          result = value
        },
      }).perform(intent, key)
      if (!result) throw new ContextError('AUTHORITY_UNAVAILABLE')
      return result
    },
    async readSources(viewId, panelId, ids, signal) {
      const options = await scope(viewId, panelId, signal)
      return createAgentContextActions({
        ...options,
        signal,
        readBack: async () => {
          throw new ContextError('FORBIDDEN')
        },
      }).readSources(ids, signal)
    },
  }
}

export function requireKey(key: string) {
  if (uuid(key) === '00000000-0000-0000-0000-000000000000')
    throw new ContextError('INVALID_REQUEST')
  return key
}
function allowed(v: ContextView, k: string, op: Permission) {
  return Object.hasOwn(v.grants, k) && v.grants[k]?.includes(op) === true
}
function canOperate(v: ContextView, k: string, action: Action, mode: Permission) {
  const slot = v.slots.find((s) => s.definition.key === k)
  if (!slot || !allowed(v, k, mode) || !allowed(v, k, action)) return false
  const d = slot.definition,
    pol = d.policy
  if (!pol.sources.includes('manual') || (mode === 'save' && pol.confirmation !== 'manual_save'))
    return false
  if (slot.locked) return pol.lockable && action === 'unlock'
  switch (action) {
    case 'update':
    case 'set':
      return pol.editable
    case 'lock':
      return pol.lockable
    case 'clear':
      return pol.clearable
    case 'remove':
      return slot.origin === 'dynamic' && pol.removable && !d.required
    case 'restore':
      return allowed(v, k, 'history')
    default:
      return false
  }
}
// This is a local deny-list guard against mistaken bindings. A server MUST
// still authorize the exact operations, identity, versions, and evidence.
export function checkWrite(v: ContextView, i: ContextIntent, key: string) {
  if (v.archived || v.readOnly || v.context.owner.scope === 'run') throw new PanelError('forbidden')
  requireKey(key)
  if (i.type === 'decide' || i.type === 'edit') {
    const c = v.changes.find((c) => c.change_uuid === i.change_uuid)
    if (!c) throw new PanelError('forbidden')
    const fields = new Map(c.items.map((it) => [it.item_uuid, it.operation]))
    if (i.type === 'decide') {
      const d = i.body
      if (
        !matchesRule(httpMethods.DecideChange.body, d) ||
        d.item_uuids.some((id) => {
          const op = fields.get(id)
          return (
            !op ||
            !allowed(v, op.slot_key, d.action) ||
            (d.action === 'confirm' && !allowed(v, op.slot_key, op.action))
          )
        })
      )
        throw new PanelError('forbidden')
    } else {
      const b = i.body,
        op = b.operation
      if (
        !matchesRule(httpMethods.EditChange.body, b) ||
        fields.get(b.item_uuid)?.slot_key !== op.slot_key ||
        !canOperate(v, op.slot_key, op.action, 'edit')
      )
        throw new PanelError('forbidden')
    }
  } else {
    if (i.type !== 'propose' && i.type !== 'save') throw new PanelError('forbidden')
    if (requireKey(i.evidenceKey) === key) throw new ContextError('INVALID_REQUEST')
    if (i.definition_revision !== v.context.definition_revision)
      throw new ContextError('DEFINITION_CHANGED')
    if (
      'definition' in i.operation ||
      'evidence_uuids' in i.operation ||
      !canOperate(v, i.operation.slot_key, i.operation.action, i.type)
    )
      throw new PanelError('forbidden')
  }
}
function validData(method: keyof typeof httpMethods, v: unknown) {
  const index = rules[httpMethods[method].response]?.properties?.data
  return index !== undefined && matchesRule(index, v)
}
export function checkResult(p: PanelView, i: ContextIntent, result: Result) {
  const bad = () => {
    throw new ContextError('AUTHORITY_UNAVAILABLE')
  }
  if (!result || result.context_uuid !== p.context_uuid) return bad()
  const changeOK = (c: ChangeSet) =>
    c.definition_revision === p.definition_revision &&
    c.items.every((t) =>
      p.sections.some((s) => s.fields.some((f) => f.bind === t.operation.slot_key)),
    )
  if (i.type === 'save' || i.type === 'decide') {
    if (!('receipt_uuid' in result)) return bad()
    if (i.type === 'save') {
      if (
        !validData('SaveManual', result) ||
        !matchesReceipt(result, {
          expected_revision: i.expected_revision,
          definition_revision: i.definition_revision,
          operations: [{ ...i.operation, evidence_uuids: [] }],
        })
      )
        return bad()
    } else if (
      i.type !== 'decide' ||
      !validData('DecideChange', result) ||
      !matchesReceipt(result, i.body) ||
      !result.change ||
      !changeOK(result.change) ||
      result.change.change_uuid !== i.change_uuid
    )
      return bad()
  } else {
    if (!('change_uuid' in result) || !validData('GetChange', result) || !changeOK(result))
      return bad()
    if (i.type === 'edit') {
      if (
        result.change_uuid !== i.change_uuid ||
        result.version !== i.body.expected_change_version + 1
      )
        return bad()
    } else if (
      result.base_revision !== i.expected_revision ||
      result.version !== 1 ||
      result.items.length !== 1 ||
      result.items[0]?.operation.slot_key !== i.operation.slot_key
    )
      return bad()
  }
  return result
}
export function sourceRefs(v: ContextView) {
  const ids = new Set<string>()
  for (const s of v.slots)
    if (allowed(v, s.definition.key, 'source')) s.evidence_uuids.forEach((id) => ids.add(id))
  for (const c of v.changes)
    for (const { operation: o } of c.items)
      if (allowed(v, o.slot_key, 'source')) o.evidence_uuids.forEach((id) => ids.add(id))
  for (const r of v.revisions)
    if (allowed(v, r.slot.definition.key, 'source')) r.evidence_uuids.forEach((id) => ids.add(id))
  return ids
}
export function checkEvidence(v: ContextView, ids: string[], out: Evidence[]) {
  const want = new Set(ids)
  if (
    out.some(
      (e) =>
        !validData('GetEvidence', e) ||
        e.context_uuid !== v.context.context_uuid ||
        !want.delete(e.evidence_uuid),
    ) ||
    want.size
  )
    throw new PanelError('forbidden')
  return out
}
