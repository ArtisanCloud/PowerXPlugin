import { ContextError } from '../agent-context'
import type { ContextIntent } from '../agent-context-actions'
import type { RealtimeClient } from '../realtime'
import { validateAgentContextEvent } from '../agent-context-events'
import {
  contract,
  type Resolve,
  type Projection,
  type Layout,
  type Intent,
  type Rows,
  type Prepared,
  type Failure,
} from './messages'
import {
  bindView,
  checkIntent,
  checkPrepared,
  checkProjection,
  checkRows,
  same,
  type ContextView,
} from './projection'
import { fail, PanelError, PanelIssue, validate } from './wire'
import {
  checkWrite,
  checkResult,
  requireKey,
  sourceRefs,
  checkEvidence,
  type ReadSources,
  type Perform,
  type Result,
} from './actions'

export interface Lifecycle {
  disconnected: () => void
  revoked: () => void
  error: (error: unknown) => void
}
export type Subscribe = (viewId: string, invalidate: () => void, lifecycle: Lifecycle) => () => void
export interface Bindings {
  resolve: (request: Resolve, signal: AbortSignal) => Promise<Projection>
  readContext: (viewId: string, panelId: string, signal: AbortSignal) => Promise<ContextView>
  perform?: Perform
  readSources?: ReadSources
  read?: (intent: Intent, signal: AbortSignal) => Promise<Rows>
  prepare?: (intent: Intent, signal: AbortSignal) => Promise<Prepared>
  loadLayout?: (request: Resolve, layer: Layout['layer'], signal: AbortSignal) => Promise<Layout>
  saveLayout?: (
    request: Resolve,
    layout: Layout,
    key: string,
    signal: AbortSignal,
  ) => Promise<Layout>
  subscribe?: Subscribe
}

export function panelError(err: unknown): Failure['code'] {
  if (err instanceof PanelIssue)
    return err.reason === 'stale'
      ? 'stale_view'
      : err.reason === 'unsupported_contract'
        ? 'unsupported_contract'
        : 'invalid_panel'
  if (err instanceof PanelError) return err.code
  if (err instanceof ContextError) {
    switch (err.reason) {
      case 'VERSION_CONFLICT':
      case 'IMPACT_CHANGED':
      case 'EVIDENCE_STALE':
      case 'SLOT_LOCKED':
      case 'IDEMPOTENCY_CONFLICT':
      case 'CHANGE_EXPIRED':
      case 'INVALID_STATE':
      case 'REVIEW_REQUIRED':
        return 'conflict'
      case 'DEFINITION_CHANGED':
      case 'BINDING_CONFLICT':
      case 'PROJECT_ARCHIVED':
        return 'stale_view'
      case 'UNSUPPORTED_CONTRACT':
        return 'unsupported_contract'
      case 'INVALID_VALUE':
        return 'incomplete_input'
      case 'INVALID_REQUEST':
        return 'invalid_panel'
      case 'POLICY_DENIED':
      case 'FORBIDDEN':
      case 'NOT_FOUND':
      case 'UNAUTHENTICATED':
        return 'forbidden'
    }
  }
  if (err && typeof err === 'object' && 'contract' in err && err.contract === contract) {
    try {
      return validate('Error', err).code
    } catch {
      return 'invalid_panel'
    }
  }
  return 'unavailable'
}
function stale(): never {
  throw new PanelError('stale_view')
}
function denied(): never {
  throw new PanelError('forbidden')
}
function unavailable(): never {
  throw new PanelError('unavailable')
}
function current(signal: AbortSignal) {
  if (signal.aborted) stale()
}
function requestOK(r: Resolve) {
  validate('Resolve', r)
  if ((r.session_kind === undefined) !== (r.session_uuid === undefined))
    fail('/session_kind', 'schema')
}
/** Existing authenticated WS/SSE bridge. Forward invalidation only, never
 * an event value. Recovery and gaps force the very same authorized read. */
export function bindPanelEvents(
  realtime: Pick<RealtimeClient, 'subscribe'>,
  topics: (viewId: string) => readonly string[],
): Subscribe {
  return (view, invalidate, life) => {
    let stopped = false
    const refresh = () => {
      if (!stopped) invalidate()
    }
    const sub = realtime.subscribe({
      topics: topics(view),
      onEvent(message) {
        if (stopped) return
        try {
          validateAgentContextEvent(message.payload)
        } catch (err) {
          life.error(err)
          return
        }
        refresh()
      },
      onRecovered: async (s) => {
        if (!s.aborted) refresh()
      },
      onRecoveryRequired: async (s) => {
        if (!s.aborted) refresh()
      },
      onPermissionDenied() {
        if (!stopped) life.revoked()
      },
      onDisconnected() {
        if (!stopped) life.disconnected()
      },
      onError(e) {
        if (!stopped) life.error(e)
      },
    })
    return () => {
      stopped = true
      sub.dispose()
    }
  }
}
export interface PanelState {
  projection: Projection
  views: ReadonlyMap<string, ContextView>
}
export interface Observer {
  apply: (state: PanelState) => void
  clear: () => void
  error: (error: unknown) => void
  loading?: (pending: boolean) => void
}

/** One instance per mounted surface. Re-authorization and short-lived IDs
 * are enforced by the injected authority, including in standalone mode. */
export function createPanelHost(bindings: Bindings) {
  return buildHost('hosted', bindings)
}
export function createStandalonePanelHost(bindings: Bindings) {
  return buildHost('standalone', bindings)
}
export type PanelHost = ReturnType<typeof createPanelHost>
function buildHost(mode: 'hosted' | 'standalone', port: Bindings) {
  async function resolve(request: Resolve, signal: AbortSignal) {
    current(signal)
    requestOK(request)
    const v = await port.resolve(request, signal)
    current(signal)
    checkProjection(v)
    if (!request.session_uuid && v.mode !== 'empty') denied()
    return v
  }
  async function readContext(v: Projection, id: string, signal: AbortSignal) {
    const p = v.panels.find((p) => p.id === id) ?? denied()
    current(signal)
    const model = await port.readContext(v.view_id, id, signal)
    current(signal)
    return bindView(p, model, !!port.perform, !!port.readSources)
  }
  async function read(v: Projection, intent: Intent, signal: AbortSignal) {
    current(signal)
    checkIntent(intent, v)
    if (intent.kind !== 'read') denied()
    const data = await (port.read ?? unavailable)(intent, signal)
    current(signal)
    return checkRows(data, intent, v)
  }
  async function prepare(v: Projection, intent: Intent, signal: AbortSignal) {
    current(signal)
    checkIntent(intent, v)
    if (intent.kind !== 'prepare') denied()
    const out = await (port.prepare ?? unavailable)(intent, signal)
    current(signal)
    return checkPrepared(out, intent, v)
  }
  async function perform(
    state: PanelState,
    id: string,
    intent: ContextIntent,
    key: string,
    signal: AbortSignal,
  ) {
    current(signal)
    const p = state.projection.panels.find((p) => p.id === id) ?? denied()
    const model = state.views.get(id) ?? denied()
    checkWrite(model, intent, key)
    const out = await (port.perform ?? denied)(state.projection.view_id, id, intent, key, signal)
    current(signal)
    const checked = checkResult(p, intent, out)
    if (intent.type === 'decide' && 'receipt_uuid' in checked) {
      const before = model.changes.find((c) => c.change_uuid === intent.change_uuid)
      const after = checked.change?.items
      if (
        !before ||
        !after ||
        before.items.length !== after.length ||
        before.items.some(
          (i) =>
            !after.some(
              (j) => j.item_uuid === i.item_uuid && j.operation.slot_key === i.operation.slot_key,
            ),
        )
      )
        throw new ContextError('AUTHORITY_UNAVAILABLE')
    }
    return checked
  }
  async function readSources(state: PanelState, id: string, ids: string[], signal: AbortSignal) {
    current(signal)
    const model = state.views.get(id) ?? denied()
    const allowed = sourceRefs(model)
    if (!ids.length || ids.some((ref) => !allowed.has(ref))) denied()
    const out = await (port.readSources ?? denied)(state.projection.view_id, id, ids, signal)
    current(signal)
    return checkEvidence(model, ids, out)
  }
  async function loadLayout(request: Resolve, layer: Layout['layer'], signal: AbortSignal) {
    current(signal)
    requestOK(request)
    if (layer !== 'tenant' && layer !== 'user') fail('/layer', 'schema')
    const layout = await (port.loadLayout ?? unavailable)(request, layer, signal)
    current(signal)
    validate('Layout', layout)
    if (layout.layer !== layer) denied()
    return layout
  }
  async function saveLayout(request: Resolve, input: Layout, key: string, signal: AbortSignal) {
    current(signal)
    requestOK(request)
    requireKey(key)
    validate('Layout', input)
    const out = await (port.saveLayout ?? denied)(request, input, key, signal)
    current(signal)
    validate('Layout', out)
    if (!same(out, { ...input, expected_version: input.expected_version + 1 }))
      throw new PanelError('conflict')
    return out
  }
  function subscribe(viewId: string, notify: () => void, life: Lifecycle) {
    validate('UUID', viewId)
    return (port.subscribe ?? unavailable)(viewId, notify, life)
  }
  return {
    mode,
    resolve,
    readContext,
    perform,
    read,
    prepare,
    readSources,
    loadLayout,
    saveLayout,
    subscribe,
    hasEvents: !!port.subscribe,
    hasQuery: !!port.read,
    hasPrepare: !!port.prepare,
    hasWriter: !!port.perform,
  }
}

// Do not let two tabs present conflicting facts from a split read.
function verifySharedReads(state: PanelState) {
  const facts = new Map<string, string>(),
    versions = new Map<string, string>()
  for (const v of state.views.values()) {
    const id = v.context.context_uuid
    const version = JSON.stringify([
      v.context.tenant_uuid,
      v.context.owner,
      v.context.revision,
      v.context.definition_revision,
      v.context.skill_id,
      v.context.skill_version,
    ])
    if (versions.has(id) && versions.get(id) !== version) stale()
    versions.set(id, version)
    for (const slot of v.slots) {
      const key = JSON.stringify([id, slot.definition.key])
      const value = JSON.stringify([
        slot.slot_uuid,
        slot.state,
        slot.value,
        slot.locked,
        slot.version,
      ])
      if (facts.has(key) && facts.get(key) !== value) stale()
      facts.set(key, value)
    }
  }
}

/** A guarded session for an embedded renderer. Changes never patch local
 * facts. Receipt -> fresh resolve -> full authorized read -> UI commit.
 * A different identity must open a new session and dispose this one. */
export function openPanelSession(
  host: PanelHost,
  request: Resolve,
  identity: string,
  observer: Observer,
) {
  if (!identity) denied()
  requestOK(request)
  const scope = { ...request }
  let epoch = new AbortController(),
    closed = false,
    state: PanelState | undefined
  let off: (() => void) | undefined,
    writing = false,
    dirty = false
  function stop() {
    off?.()
    off = undefined
  }
  function dispose() {
    if (closed) return
    closed = true
    epoch.abort()
    stop()
    state = undefined
    observer.clear()
    observer.loading?.(false)
  }
  function report(error: unknown) {
    if (closed) return
    const code = panelError(error)
    if (code === 'forbidden' || code === 'invalid_panel' || code === 'unsupported_contract')
      dispose()
    observer.error(error)
  }
  const life: Lifecycle = {
    revoked() {
      report(new PanelError('forbidden'))
    },
    disconnected() {
      if (!closed) {
        epoch.abort()
        state = undefined
        observer.loading?.(false)
        observer.error(new PanelError('unavailable'))
      }
    },
    error: report,
  }
  function invalidate() {
    if (closed) return
    if (writing) {
      dirty = true
      return
    }
    void refresh().catch(() => {
      /* already reported by refresh */
    })
  }
  async function refresh(check?: (next: PanelState) => void): Promise<PanelState> {
    if (closed) stale()
    epoch.abort()
    const signal = (epoch = new AbortController()).signal
    state = undefined
    stop()
    observer.loading?.(true)
    try {
      const projection = await host.resolve({ ...scope }, signal)
      current(signal)
      if (host.hasEvents) {
        const cancel = host.subscribe(projection.view_id, invalidate, life)
        if (signal.aborted) {
          cancel()
          stale()
        }
        off = cancel
      }
      const entries = await Promise.all(
        projection.panels
          .filter((p) => p.sections.length)
          .map(async (p) => {
            const model = await host.readContext(projection, p.id, signal)
            if (model.identity !== identity) denied()
            if (
              model.context.owner.scope === 'session' &&
              (model.context.owner.session_uuid !== scope.session_uuid ||
                model.context.owner.session_kind !== scope.session_kind)
            )
              denied()
            return [p.id, model] as const
          }),
      )
      current(signal)
      const next = { projection, views: new Map(entries) }
      verifySharedReads(next)
      check?.(next)
      state = next
      observer.apply(state)
      return state
    } catch (err) {
      if (!signal.aborted) {
        stop()
        if (panelError(err) === 'stale_view') observer.clear()
        report(err)
      }
      throw err
    } finally {
      if (!signal.aborted) observer.loading?.(false)
    }
  }
  async function guard<T>(fn: (s: PanelState, signal: AbortSignal) => Promise<T>): Promise<T> {
    const snapshot = state ?? stale(),
      signal = epoch.signal
    current(signal)
    try {
      const result = await fn(snapshot, signal)
      current(signal)
      return result
    } catch (err) {
      if (signal.aborted) stale()
      const code = panelError(err)
      if (code === 'forbidden' || code === 'invalid_panel' || code === 'unsupported_contract')
        report(err)
      if (code === 'stale_view' || code === 'conflict') {
        await refresh()
        if (err instanceof ContextError) throw err
        throw new ContextError(code === 'conflict' ? 'VERSION_CONFLICT' : 'DEFINITION_CHANGED')
      }
      throw err
    }
  }
  async function perform(id: string, intent: ContextIntent, key: string): Promise<Result> {
    if (writing) throw new ContextError('INVALID_STATE')
    writing = true
    try {
      const result = await guard((s, signal) => host.perform(s, id, intent, key, signal))
      dirty = false
      await refresh((next) => {
        const needed = 'revision' in result ? result.revision : result.base_revision
        for (const model of next.views.values()) {
          if (model.context.context_uuid !== result.context_uuid) continue
          if (model.context.revision < needed) throw new ContextError('AUTHORITY_UNAVAILABLE')
          const draft = 'change_uuid' in result ? result : result.change
          if (
            draft?.items.some((item) => item.status === 'pending') &&
            model === next.views.get(id) &&
            !model.changes.some(
              (c) => c.change_uuid === draft.change_uuid && c.version >= draft.version,
            )
          )
            throw new ContextError('AUTHORITY_UNAVAILABLE')
        }
      })
      return result
    } finally {
      writing = false
      if (dirty) {
        dirty = false
        invalidate()
      }
    }
  }
  function make(v: Projection, id: string, kind: Intent['kind'], itemId: string): Intent {
    return { contract, view_id: v.view_id, panel_id: id, kind, item_id: itemId }
  }
  function read(id: string, itemId: string) {
    return guard(({ projection: v }, signal) => host.read(v, make(v, id, 'read', itemId), signal))
  }
  function prepare(id: string, itemId: string) {
    return guard(({ projection: v }, signal) =>
      host.prepare(v, make(v, id, 'prepare', itemId), signal),
    )
  }
  function readSources(id: string, ids: string[], signal: AbortSignal) {
    return guard(async (s, active) => {
      const both = new AbortController()
      const abort = () => both.abort()
      current(signal)
      active.addEventListener('abort', abort, { once: true })
      signal.addEventListener('abort', abort, { once: true })
      try {
        return await host.readSources(s, id, ids, both.signal)
      } finally {
        active.removeEventListener('abort', abort)
        signal.removeEventListener('abort', abort)
      }
    })
  }
  return {
    refresh,
    perform,
    read,
    prepare,
    readSources,
    dispose,
    get closed() {
      return closed
    },
  }
}
export type PanelSession = ReturnType<typeof openPanelSession>
