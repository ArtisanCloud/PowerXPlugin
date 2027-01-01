import { resources } from './agent-context-http'
import { matchesRule } from './agent-context-wire'
import { ContextError, contract, uuid } from './agent-context'
import type { RealtimeClient } from './realtime'

type Base = { contract: typeof contract; event_uuid: string; occurred_at: string }
export type AgentContextEvent = Base &
  (
    | { type: 'project.changed'; project_uuid: string; version: number }
    | { type: 'context.committed'; context_uuid: string; revision: number }
    | { type: 'changeset.changed'; context_uuid: string; change_uuid: string; change_version: number }
  )

export function validateAgentContextEvent(value: unknown): AgentContextEvent {
  if (!matchesRule(resources.events, value)) throw new ContextError('INVALID_REQUEST')
  return value as AgentContextEvent
}

export interface AgentContextSubscription<T> {
  topics: readonly string[]
  projectUUID: string
  contextUUID: string
  /** Reauthorize, read current details, lists and private drafts. Never patch from event payloads. */
  read: (signal: AbortSignal, notification?: AgentContextEvent) => Promise<T>
  apply: (authorized: T) => void
  reset: () => void
  onError: (err: unknown) => void
  onDisconnected?: () => void
}

// One subscription per identity. A newer read invalidates prior in-flight
// results. Reconnection is owned by RealtimeClient after all topics are acked.
export function subscribeAgentContext<T>(
  client: Pick<RealtimeClient, 'subscribe'>,
  options: AgentContextSubscription<T>,
) {
  const project = uuid(options.projectUUID),
    context = uuid(options.contextUUID)
  const versions = new Map<string, number>(),
    seen = new Set<string>()
  let current: AbortController | undefined
  let stopped = false
  let lease: ReturnType<RealtimeClient['subscribe']> | undefined
  // Keep pending notifications separate from the acknowledged watermark.
  // A failed read must not consume a notification that may be redelivered.
  const pending = new Map<string, { version: number; id: string }>()
  function clear() {
    if (stopped) return
    stopped = true
    current?.abort()
    seen.clear()
    versions.clear()
    pending.clear()
    lease?.dispose()
    options.reset()
  }
  async function refresh(signal?: AbortSignal, event?: AgentContextEvent) {
    if (stopped || signal?.aborted) return
    current?.abort()
    const active = new AbortController()
    current = active
    const cancel = () => active.abort()
    signal?.addEventListener('abort', cancel, { once: true })
    try {
      const view = await options.read(active.signal, event)
      if (!active.signal.aborted && !stopped) {
        options.apply(view)
        if (active.signal.aborted || stopped) return
        for (const [ref, notification] of pending) {
          seen.add(notification.id)
          if (seen.size > 512) seen.delete(seen.values().next().value!)
          versions.set(ref, notification.version)
          if (versions.size > 512) versions.delete(versions.keys().next().value!)
        }
        pending.clear()
      }
    } catch (err) {
      if (active.signal.aborted || stopped) return
      pending.clear()
      if (
        err instanceof ContextError &&
        ['UNAUTHENTICATED', 'FORBIDDEN', 'NOT_FOUND'].includes(err.reason)
      )
        clear()
      options.onError(err)
    } finally {
      signal?.removeEventListener('abort', cancel)
    }
  }
  lease = client.subscribe({
    topics: options.topics,
    onEvent(message) {
      if (stopped) return
      try {
        const e = validateAgentContextEvent(message.payload)
        if (e.type === 'project.changed' ? e.project_uuid !== project : e.context_uuid !== context)
          return
        if (seen.has(e.event_uuid) || [...pending.values()].some((p) => p.id === e.event_uuid)) return
        const ref = e.type === 'changeset.changed' ? e.change_uuid : e.type
        const version =
          e.type === 'project.changed'
            ? e.version
            : e.type === 'context.committed'
              ? e.revision
              : e.change_version
        const prior = pending.get(ref)?.version ?? versions.get(ref)
        if (prior !== undefined && version <= prior) return
        const superseding = pending.size > 0
        pending.set(ref, { version, id: e.event_uuid })
        if (pending.size > 512) pending.delete(pending.keys().next().value!)
        // A gap invalidates every current view. Ordinary changes also use an
        // authorized read, with the event as a hint only.
        void refresh(
          undefined,
          superseding || (prior !== undefined && version > prior + 1) ? undefined : e,
        )
      } catch (err) {
        options.onError(err)
      }
    },
    onRecovered: (signal) => refresh(signal),
    onRecoveryRequired: (signal) => refresh(signal),
    onDisconnected() {
      current?.abort()
      pending.clear()
      if (!stopped) options.onDisconnected?.()
    },
    onPermissionDenied(err) {
      if (!stopped) {
        clear()
        options.onError(err)
      }
    },
    onError(err) {
      if (!stopped) options.onError(err)
    },
  })
  if (stopped) lease.dispose()
  return { dispose: clear, refresh: () => refresh() }
}
