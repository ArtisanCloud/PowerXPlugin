import {
  ContextError,
  uuid,
  type Operation,
  type Decision,
  type Edit,
  type ChangeSet,
  type Receipt,
  type Client,
} from './agent-context'

type WithoutEvidence<T> = T extends Operation ? Omit<T, 'evidence_uuids'> : never
export type OperationDraft = WithoutEvidence<Operation>
export type ContextIntent =
  | {
      type: 'save' | 'propose'
      operation: OperationDraft
      reason: string
      evidenceKey: string
      expected_revision: number
      definition_revision: string
    }
  | { type: 'edit'; change_uuid: string; body: Edit; reason: string }
  | { type: 'decide'; change_uuid: string; body: Decision }

export interface ContextActionOptions {
  client: Pick<
    Client,
    'GetEvidence' | 'RegisterEvidence' | 'ProposeChange' | 'SaveManual' | 'DecideChange'
  >
  contextUUID: string
  /** One instance per verified user, tenant, session and object. Abort on identity change. */
  signal: AbortSignal
  readBack: (result: ChangeSet | Receipt, signal: AbortSignal) => Promise<void>
  /** The trusted interaction channel binds the manual reason to Access.EditSource.
   * Never append it to the closed v1 Edit JSON body. */
  editChange?: (
    contextUUID: string,
    changeUUID: string,
    key: string,
    body: Edit,
    reason: string,
  ) => Promise<ChangeSet>
}

export function createAgentContextActions(options: ContextActionOptions) {
  const { client, signal } = options
  const id = uuid(options.contextUUID)
  function requireActive() {
    if (signal.aborted) throw new ContextError('UNAUTHENTICATED')
  }
  async function readSources(ids: string[], readSignal: AbortSignal) {
    requireActive()
    const sources = await Promise.all(ids.map((ref) => client.GetEvidence(id, ref, readSignal)))
    requireActive()
    return sources
  }
  async function perform(intent: ContextIntent, requestKey: string): Promise<void> {
    requireActive()
    const key = uuid(requestKey)
    let result: ChangeSet | Receipt
    if (intent.type === 'edit') {
      if (!options.editChange) throw new ContextError('FORBIDDEN')
      result = await options.editChange(id, intent.change_uuid, key, intent.body, intent.reason)
      if (result.change_uuid !== intent.change_uuid) throw new ContextError('AUTHORITY_UNAVAILABLE')
    } else if (intent.type === 'decide') {
      result = await client.DecideChange(id, intent.change_uuid, key, intent.body)
    } else {
      const source = { kind: 'manual' as const, reason: intent.reason }
      if (intent.evidenceKey === key) throw new ContextError('INVALID_REQUEST')
      const proof = await client.RegisterEvidence(id, uuid(intent.evidenceKey), { source })
      requireActive()
      if (
        proof.context_uuid !== id ||
        proof.source.kind !== 'manual' ||
        proof.source.reason !== intent.reason
      )
        throw new ContextError('AUTHORITY_UNAVAILABLE')
      const body = {
        definition_revision: intent.definition_revision,
        expected_revision: intent.expected_revision,
        operations: [{ ...intent.operation, evidence_uuids: [proof.evidence_uuid] }],
      }
      result =
        intent.type === 'save'
          ? await client.SaveManual(id, key, { ...body, acknowledged: true })
          : await client.ProposeChange(id, key, body)
    }
    requireActive()
    if (result.context_uuid !== id) throw new ContextError('AUTHORITY_UNAVAILABLE')
    try {
      await options.readBack(result, signal)
    } catch (error) {
      if (
        error instanceof ContextError &&
        ['FORBIDDEN', 'UNAUTHENTICATED', 'NOT_FOUND'].includes(error.reason)
      )
        throw error
      // This write may already have committed. Reconcile only with the same key.
      throw new ContextError('AUTHORITY_UNAVAILABLE')
    }
  }
  return { readSources, perform }
}
