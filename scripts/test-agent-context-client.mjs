// Offline HTTP recordings and authenticated realtime subscription harness.
import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { createRequire } from 'node:module'

const require = createRequire(new URL('../skeleton/web-admin/nuxt/package.json', import.meta.url))
const { build } = require('esbuild')

const fixtures = 'framework/backend/go/runtime/agentcontext/testdata/'
const sample = async (name) => JSON.parse(await readFile(fixtures + name + '.json', 'utf8'))
const bundle = await build({
  stdin: {
    contents:
      "export * from './agent-context';export * from './agent-context-events';export * from './agent-context-actions';export {matchesRule} from './agent-context-wire';export {httpMethods} from './agent-context-http'",
    resolveDir: process.cwd() + '/framework/frontend/nuxt/framework-client',
  },
  bundle: true,
  platform: 'node',
  format: 'esm',
  write: false,
})
const sdk = await import(
  'data:text/javascript;base64,' + Buffer.from(bundle.outputFiles[0].contents).toString('base64')
)
const http = await sample('http')
let current,
  calls = 0
const client = sdk.createAgentContextClient(async (path, options) => {
  ++calls
  assert.equal(path, current.path)
  assert.equal(options.method, current.method)
  for (const [k, v] of Object.entries(current.headers)) assert.equal(options.headers[k], v)
  assert.deepEqual(options.body, current.body)
  if (options.body) assert.equal(options.headers['Content-Type'], 'application/json')
  return current.response
})
assert.deepEqual(Object.keys(client).sort(), Object.keys(http).sort())
for (const [id, entry] of Object.entries(http)) {
  current = entry
  const args = entry.path.split('/').filter((s) => s.length === 36)
  if (entry.body) args.push(entry.headers['Idempotency-Key'], entry.body)
  assert.deepEqual(await client[id](...args), entry.response.data)
}
assert.equal(calls, 23)
assert.equal(sdk.schemaVersion, '1.0.2')
const zero = await sample('revision-zero')
const reply = (data) =>
  sdk.createAgentContextClient(async () => ({ ...http.DecideChange.response, data }))
const decide = (response, request, key) =>
  reply(response).DecideChange(
    zero.first.response.context_uuid,
    zero.first.response.change_uuid,
    key,
    request,
  )
const unknownWrite = (error) => error.reason === 'AUTHORITY_UNAVAILABLE'
const attempt = (response, request = zero.reject_some.request) =>
  decide(response, request, zero.reject_some.idempotency_key)
for (const name of ['reject_all', 'reject_some', 'replay', 'reject_existing']) {
  const { response, request, idempotency_key } = zero[name]
  assert.deepEqual(await decide(response, request, idempotency_key), response)
  await assert.rejects(
    reply(response).SaveManual(response.context_uuid, idempotency_key, http.SaveManual.body),
    unknownWrite,
  )
}
for (const bad of zero.invalid) await assert.rejects(attempt(bad), unknownWrite)
const partial = zero.reject_some.response
await assert.rejects(attempt(partial, { ...zero.reject_some.request, action: 'confirm' }), unknownWrite)
await assert.rejects(attempt(partial, zero.reject_all.request), unknownWrite)
// A structurally valid receipt may still describe a different decision.
await assert.rejects(attempt(zero.reject_all.response), unknownWrite)
const nil = '00000000-0000-0000-0000-000000000000'
await assert.rejects(attempt({ ...partial, receipt_uuid: nil }), unknownWrite)
const acceptRest = {
  action: 'confirm',
  expected_change_version: partial.change.version,
  expected_revision: 0,
  item_uuids: [partial.change.items[0].item_uuid],
}
const accepted = structuredClone(partial)
accepted.change.items[0].status = 'confirmed'
accepted.change.version++
accepted.revision = 1
accepted.receipt_uuid = http.DecideChange.response.data.receipt_uuid
accepted.revision_uuids = http.DecideChange.response.data.revision_uuids
const nextKey = http.DecideChange.headers['Idempotency-Key']
assert.deepEqual(await decide(accepted, acceptRest, nextKey), accepted)
assert.deepEqual(await attempt(partial), partial)
for (const bad of [
  { ...accepted, revision: 2 },
  { ...accepted, revision_uuids: [nil] },
  { ...accepted, change: { ...accepted.change, base_revision: 1 } },
]) await assert.rejects(decide(bad, acceptRest, nextKey), unknownWrite)
const overreach = structuredClone(accepted)
overreach.change.items[1].status = 'confirmed'
await assert.rejects(decide(overreach, acceptRest, nextKey), unknownWrite)
for (const change of [
  { ...partial.change, version: 3 },
  { ...partial.change, items: [partial.change.items[1], partial.change.items[1]] },
]) await assert.rejects(attempt({ ...partial, change }), unknownWrite)
const states = ['pending', 'confirmed', 'rejected', 'expired', 'conflicted']
let allowed = 0
for (const first of states) {
  for (const second of states) {
    const receipt = structuredClone(partial)
    const { items } = receipt.change
    items[0].status = first
    items[1].status = second
    const selected = items.filter((i) => i.status === 'rejected').map((i) => i.item_uuid)
    const good = selected.length > 0 && items.every((i) => ['pending', 'rejected'].includes(i.status))
    const request = selected.length
      ? { ...zero.reject_some.request, item_uuids: selected }
      : zero.reject_some.request
    // Exercise the generated response rule independently of the request/receipt checks.
    assert.equal(
      sdk.matchesRule(sdk.httpMethods.DecideChange.response, { ...http.DecideChange.response, data: receipt }),
      good,
    )
    if (good) {
      ++allowed
      assert.deepEqual(await attempt(receipt, request), receipt)
    } else await assert.rejects(attempt(receipt, request), unknownWrite)
  }
}
assert.equal(allowed, 3)
for (const bad of [
  { ...http.SaveManual.response.data, revision: 0 },
  { ...http.SaveManual.response.data, revision: http.SaveManual.body.expected_revision + 2 },
  { ...http.SaveManual.response.data, revision_uuids: [nil] },
  { ...http.SaveManual.response.data, revision_uuids: [partial.receipt_uuid, partial.context_uuid] },
  { ...http.SaveManual.response.data, revision_uuids: [] },
  { ...http.SaveManual.response.data, change: partial.change },
]) {
  await assert.rejects(
    reply(bad).SaveManual(bad.context_uuid, zero.reject_some.idempotency_key, http.SaveManual.body),
    unknownWrite,
  )
}
console.log('034', sdk.schemaVersion, 'DecideChange', states.length ** 2, allowed, 'invalid', zero.invalid.length)
for (const domain of ['airside', 'media']) {
  const value = await sample(domain)
  assert.equal(sdk.isContextManifest(value), true)
  assert.equal(sdk.isContextManifest({ ...value, actor_uuid: value.definition_revision }), false)
}
const invalid = (e) => e.reason === 'INVALID_REQUEST'
const proposal = http.ProposeChange.body
const scope = http.GetContext.response.data.context_uuid
const key = http.ProposeChange.headers['Idempotency-Key']
await assert.rejects(client.ProposeChange(scope, key, { ...proposal, actor_uuid: scope }), invalid)
await assert.rejects(
  client.ProposeChange(scope, key, {
    ...proposal,
    operations: [{ ...proposal.operations[0], confirmed: true }],
  }),
  invalid,
)
await assert.rejects(
  client.ProposeChange(scope, key, {
    ...proposal,
    operations: [{ ...proposal.operations[0], value: Infinity }],
  }),
  invalid,
)
await assert.rejects(client.ListProjects({ cursor: '' }), invalid)
await assert.rejects(client.ListProjects({ pending_only: true }), invalid)
assert.equal(calls, 23)
for (const bad of [
  { ...http.GetContext.response, extra: true },
  { ...http.GetContext.response, data: { ...http.GetContext.response.data, context_uuid: key } },
]) {
  const c = sdk.createAgentContextClient(async () => bad)
  await assert.rejects(c.GetContext(scope), (e) => e.reason === 'INVALID_STATE')
}
const uncertain = sdk.createAgentContextClient(async () => ({ code: 200, data: {} }))
await assert.rejects(
  uncertain.ProposeChange(scope, key, proposal),
  (e) => e.reason === 'AUTHORITY_UNAVAILABLE',
)
assert.throws(() => client.GetContext('../'), sdk.ContextError)
await assert.rejects(client.ListProjects({ limit: 101 }), sdk.ContextError)
for (const error of await sample('errors')) {
  const c = sdk.createAgentContextClient(async () => error)
  await assert.rejects(c.ListProjects(), (e) => e.reason === error.data.reason)
}
// Simulate a committed manual write followed by an interrupted read-back.
const save = http.SaveManual
const contextUUID = save.response.data.context_uuid
const actor = new AbortController()
const keys = [],
  readbacks = []
const manual = sdk.createAgentContextClient(async (path, options) => {
  keys.push(options.headers['Idempotency-Key'])
  if (path.endsWith('/evidence')) {
    return {
      ...http.RegisterEvidence.response,
      data: {
        ...http.RegisterEvidence.response.data,
        source: options.body.source,
        context_uuid: contextUUID,
        evidence_uuid: save.body.operations[0].evidence_uuids[0],
      },
    }
  }
  assert.equal(path, save.path)
  assert.deepEqual(options.body, save.body)
  return save.response
})
const actions = sdk.createAgentContextActions({
  client: manual,
  contextUUID,
  signal: actor.signal,
  readBack: async (result) => {
    readbacks.push(result)
    if (readbacks.length === 1) throw new Error('DISCONNECTED')
  },
})
const { evidence_uuids, ...draft } = save.body.operations[0]
const intent = {
  type: 'save',
  operation: draft,
  reason: 'spec.manual',
  evidenceKey: key,
  expected_revision: save.body.expected_revision,
  definition_revision: save.body.definition_revision,
}
const saveKey = save.headers['Idempotency-Key']
await assert.rejects(actions.perform(intent, saveKey), (e) => e.reason === 'AUTHORITY_UNAVAILABLE')
await actions.perform(intent, saveKey)
assert.deepEqual(keys, [key, saveKey, key, saveKey])
assert.deepEqual(readbacks, [save.response.data, save.response.data])
await assert.rejects(actions.perform({ type: 'edit' }, saveKey), (e) => e.reason === 'FORBIDDEN')
actor.abort()
await assert.rejects(actions.perform(intent, saveKey), (e) => e.reason === 'UNAUTHENTICATED')
assert.equal(keys.length, 4)

let subscription,
  disposed = 0,
  reset = 0
const fake = {
  subscribe(req) {
    subscription = req
    return {
      dispose() {
        disposed++
      },
    }
  },
}
const signals = await sample('signals')
const [committed, changed, project] = signals.events
const reads = [],
  applied = [],
  errors = []
const watch = sdk.subscribeAgentContext(fake, {
  topics: ['fixture'],
  contextUUID: committed.context_uuid,
  projectUUID: project.project_uuid,
  read: (signal, notification) =>
    new Promise((resolve, reject) => reads.push({ signal, notification, resolve, reject })),
  apply: (v) => applied.push(v),
  reset: () => reset++,
  onError: (e) => errors.push(e),
})
const notify = (payload) => subscription.onEvent({ payload })
notify(committed)
notify(committed)
notify({ ...committed, event_uuid: changed.event_uuid, revision: 1 })
notify({ ...committed, context_uuid: project.project_uuid })
assert.equal(reads.length, 1)
notify({ ...committed, event_uuid: project.event_uuid, revision: committed.revision + 2 })
assert.equal(reads[1].notification, undefined)
assert.equal(reads[0].signal.aborted, true)
reads[1].resolve(2)
reads[0].resolve(1)
await Promise.resolve()
assert.deepEqual(applied, [2])
notify(changed)
notify({ ...changed, value: 1 })
assert.equal(errors.length, 1)
const reconnect = new AbortController()
const done = subscription.onRecovered(reconnect.signal)
assert.equal(reads[2].signal.aborted, true)
assert.equal(reads[3].notification, undefined)
reads[3].resolve(3)
await done
assert.deepEqual(applied, [2, 3])
const failed = {
  ...committed,
  event_uuid: '00000000-0000-4000-8000-000000000100',
  revision: committed.revision + 3,
}
notify(failed)
reads[4].reject(new sdk.ContextError('AUTHORITY_UNAVAILABLE'))
await Promise.resolve()
notify(failed)
assert.equal(reads.length, 6)
reads[5].resolve(4)
await Promise.resolve()
notify(failed)
assert.equal(reads.length, 6)
const retry = watch.refresh()
subscription.onPermissionDenied(new sdk.ContextError('FORBIDDEN'))
assert.equal(disposed, 1)
reads[6].resolve(5)
await retry
assert.equal(reset, 1)
assert.deepEqual(applied, [2, 3, 4])
watch.dispose()
assert.equal(disposed, 1)
assert.equal(reset, 1)
console.log('HTTP', calls, 'events', signals.events.length, 'recovery', applied.length, 'reset', reset)
