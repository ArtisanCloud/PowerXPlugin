import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import {
  read,
  sample,
  catalog,
  id,
  projection,
  model,
  resolve,
} from './testing/agent-panel-samples.mjs'
const require = createRequire(new URL('../skeleton/web-admin/nuxt/package.json', import.meta.url))
const bundle = await require('esbuild').build({
  stdin: {
    contents:
      "export * from './agent-panel/index';export {ContextError,schemaVersion as contextVersion} from './agent-context';export {checkResult} from './agent-panel/actions'",
    resolveDir: process.cwd() + '/framework/frontend/nuxt/framework-client',
  },
  platform: 'node',
  format: 'esm',
  bundle: true,
  write: false,
})
const sdk = await import(
  'data:text/javascript;base64,' + Buffer.from(bundle.outputFiles[0].contents).toString('base64')
)
// Avoid dumping an inlined bundle when an assertion fails in CI.
process.on('uncaughtException', (e) => {
  console.error(String(e.stack).replace(/data:text\/javascript;base64,[^:]+/g, 'sdk'))
  process.exitCode = 1
})
const cat = await catalog(sdk)
assert.equal(sdk.contextVersion, '1.0.2')
for (const [code, reasons] of Object.entries({
  forbidden: ['UNAUTHENTICATED', 'FORBIDDEN', 'NOT_FOUND', 'POLICY_DENIED'],
  stale_view: ['BINDING_CONFLICT', 'DEFINITION_CHANGED', 'PROJECT_ARCHIVED'],
  conflict: [
    'VERSION_CONFLICT',
    'IMPACT_CHANGED',
    'EVIDENCE_STALE',
    'SLOT_LOCKED',
    'IDEMPOTENCY_CONFLICT',
    'CHANGE_EXPIRED',
    'INVALID_STATE',
    'REVIEW_REQUIRED',
  ],
  unsupported_contract: ['UNSUPPORTED_CONTRACT'],
  incomplete_input: ['INVALID_VALUE'],
  invalid_panel: ['INVALID_REQUEST'],
  unavailable: ['AUTHORITY_UNAVAILABLE'],
})) {
  for (const reason of reasons) assert.equal(sdk.panelError(new sdk.ContextError(reason)), code)
}
const names = {
  commerce: 'Manifest',
  media: 'Manifest',
  auto: 'Manifest',
  tenant: 'Layout',
  user: 'Layout',
  projection: 'Projection',
  empty: 'Projection',
  resolve: 'Resolve',
  read: 'Intent',
  prepare: 'Intent',
  rows: 'Rows',
  prepared: 'Prepared',
  error: 'Error',
}
const bytes = (v) => new TextEncoder().encode(typeof v === 'string' ? v : JSON.stringify(v))
const released = sample('commerce')
async function verify(name, raw) {
  const kind = names[name],
    v = sdk.decode(kind, raw)
  switch (kind) {
    case 'Manifest':
      return sdk.importPanel(v.agent_key, raw, cat)
    case 'Projection':
      return sdk.checkProjection(v, sample(name))
    case 'Layout':
      return sdk.checkLayout(v, projection.manifest_digest, released.panels)
    case 'Intent':
      return sdk.checkIntent(v, projection)
    case 'Rows':
      return sdk.checkRows(v, sample('read'), projection, 5)
    case 'Prepared':
      return sdk.checkPrepared(v, sample('prepare'), projection)
  }
}
for (const name in names) await verify(name, read(name))
for (const [name, path, value, reason] of sample('invalid')) {
  const obj = sample(name),
    keys = path.split('.'),
    last = keys.pop()
  keys.reduce((target, k) => target[k], obj)[last] = value
  await assert.rejects(verify(name, bytes(obj)), (e) => {
    assert.equal(e.reason, reason, name + '.' + path)
    assert.match(e.pointer, /^\//)
    console.log('reject', name, e.pointer, e.reason)
    return true
  })
}
const pub = await verify('commerce', read('commerce'))
assert.equal(pub.digest, projection.manifest_digest)
const entry = ['agent-panels/' + released.agent_key + '.json', read('commerce')]
const products = new Map([[released.agent_key, cat]])
assert.equal((await sdk.discoverPanels([entry], products)).size, 1)
await assert.rejects(sdk.discoverPanels([entry, entry], products), { reason: 'duplicate' })
await assert.rejects(sdk.discoverPanels([['agent-panels/../a.json', entry[1]]], products))
await assert.rejects(sdk.importPanel(released.agent_key, bytes(released), cat, pub), {
  reason: 'immutable',
})
const changed = structuredClone(cat)
changed.skills[0].installation = id(42)
await assert.rejects(sdk.importPanel(released.agent_key, entry[1], changed), {
  reason: 'installation',
})
for (const raw of [
  bytes('{"a":1,"\\u0061":2}'),
  bytes('{"constructor":0}'),
  bytes('{"key":"\\ud800"}'),
  Uint8Array.of(0xff),
  new Uint8Array(256 * 1024 + 1),
]) {
  assert.throws(() => sdk.decode('Manifest', raw), sdk.PanelIssue)
}
const tenant = sample('tenant'),
  user = sample('user')
const preview = sdk.previewLayout(projection, released.panels, tenant, user)
assert.equal(preview.panels[0].sections[0].collapsed, false)
const closed = structuredClone(user)
closed.items[0].collapsed_sections = [projection.panels[0].sections[0].id]
assert.equal(
  sdk.previewLayout(projection, released.panels, tenant, closed).panels[0].sections[0].collapsed,
  true,
)
assert.ok(
  preview.panels.every(
    (p) => p.actions.length === 0 && p.sections.every((s) => s.fields.every((f) => f.read_only)),
  ),
)
assert.equal(
  sdk.previewLayout(
    projection,
    released.panels,
    { ...tenant, items: [{ ...tenant.items[0], enabled: false }] },
    user,
  ).mode,
  'empty',
)
assert.throws(
  () =>
    sdk.checkRows({ ...sample('rows'), rows: [{ name: '<b></b>' }] }, sample('read'), projection),
  { reason: 'text' },
)
assert.throws(() => sdk.checkRows(sample('rows'), sample('read'), projection, 0), {
  reason: 'limit',
})
const p = projection.panels[0],
  view = model()
const wrong = structuredClone(view)
wrong.slots[0].slot_uuid = id(84)
assert.throws(() => sdk.bindView(p, wrong, true), { reason: 'stale' })
const leaked = structuredClone(view)
leaked.manifest.slots.push(sample('commerce-context').slots.at(-1))
assert.throws(() => sdk.bindView(p, leaked, true), { reason: 'hidden' })
assert.equal(sdk.bindView(p, view, false).readOnly, true)
const locked = sdk.bindView(p, view, true)
assert.deepEqual(locked.grants[p.sections[0].fields[1].bind], ['read'])
const first = sample('revision-zero', true)
for (const item of Object.values(first).filter(
  (x) => x.request?.action === 'reject' && x.request.expected_change_version === 1,
)) {
  const a = first.first.response,
    slots = a.items.map((i) => ({ bind: i.operation.slot_key }))
  const panel = {
    context_uuid: a.context_uuid,
    definition_revision: a.definition_revision,
    sections: [{ fields: slots }],
  }
  const intent = { type: 'decide', body: item.request, change_uuid: a.change_uuid }
  assert.equal(
    sdk.checkResult(panel, intent, item.response).revision,
    item.request.expected_revision,
  )
  assert.throws(() => sdk.checkResult(panel, intent, { ...item.response, change: undefined }), {
    reason: 'AUTHORITY_UNAVAILABLE',
  })
}
console.log('contract ok', Object.keys(names).length, sample('invalid').length)
const tick = () => new Promise((r) => setImmediate(r))
for (const create of [sdk.createPanelHost, sdk.createStandalonePanelHost]) {
  let revoked = false,
    listener,
    life,
    rows = 0,
    plans = 0,
    reads = 0,
    exits = 0,
    writes = 0,
    releases = 0,
    state,
    err,
    delayed,
    change = false
  const reason = sample('commerce').panels[0].title.en
  const token = id(71),
    proof = id(72)
  const intent = {
    type: 'save',
    reason,
    operation: {
      slot_key: view.slots[0].definition.key,
      action: 'update',
      expected_version: 1,
      value: 12,
    },
    expected_revision: 1,
    definition_revision: p.definition_revision,
    evidenceKey: proof,
  }
  const actions = sdk.bindContextActions(async (v, k) => {
    assert.equal(v, projection.view_id)
    assert.equal(k, p.id)
    return {
      contextUUID: p.context_uuid,
      client: {
        async RegisterEvidence(ctx, key, body) {
          assert.equal(key, proof)
          assert.equal(ctx, p.context_uuid)
          return { ...body, context_uuid: ctx, evidence_uuid: id(73) }
        },
        async SaveManual(ctx, key, b) {
          assert.equal(key, token)
          assert.deepEqual(b.operations[0].evidence_uuids, [id(73)])
          ++writes
          if (writes === 1) throw new sdk.ContextError('AUTHORITY_UNAVAILABLE')
          if (writes === 3) throw new sdk.ContextError('VERSION_CONFLICT', 2, 2)
          change = true
          return { context_uuid: ctx, receipt_uuid: id(74), revision: 2, revision_uuids: [id(75)] }
        },
      },
    }
  })
  const host = create({
    async resolve(r) {
      assert.deepEqual(r, resolve)
      if (revoked) throw new sdk.PanelError('forbidden')
      return projection
    },
    async readContext(v, k) {
      assert.equal(v, projection.view_id)
      assert.equal(k, p.id)
      ++reads
      const m = model()
      if (change) {
        m.context.revision++
        m.slots[0].version++
        m.slots[0].value = 12
      }
      return m
    },
    ...actions,
    async read(i) {
      ++rows
      assert.deepEqual(i, sample('read'))
      if (delayed) await delayed
      return sample('rows')
    },
    async prepare(i) {
      ++plans
      assert.deepEqual(i, sample('prepare'))
      return sample('prepared')
    },
    async loadLayout(r, l) {
      assert.deepEqual(r, resolve)
      return sample(l)
    },
    async saveLayout(r, input, key) {
      assert.deepEqual(r, resolve)
      assert.equal(key, id(82))
      assert.deepEqual(user, input)
      return { ...input, expected_version: 1 }
    },
    subscribe(v, notify, l) {
      listener = notify
      life = l
      return () => {
        ++exits
      }
    },
  })
  const session = sdk.openPanelSession(host, resolve, view.identity, {
    apply(s) {
      state = s
    },
    clear() {
      state = undefined
      ++releases
    },
    error(e) {
      err = e
    },
  })
  await session.refresh()
  assert.deepEqual(state.projection, projection)
  assert.equal(plans + rows + writes, 0)
  const panel = p.id,
    query = p.data[0].id,
    plan = p.actions[0].id
  assert.deepEqual(await session.read(panel, query), sample('rows'))
  await assert.rejects(
    host.prepare(
      projection,
      { ...sample('prepare'), item_id: query },
      new AbortController().signal,
    ),
    { reason: 'intent' },
  )
  assert.equal(plans, 0)
  assert.deepEqual(await session.prepare(panel, plan), sample('prepared'))
  assert.equal(plans, 1)
  const scope = new AbortController()
  assert.deepEqual(await host.loadLayout(resolve, 'tenant', scope.signal), tenant)
  assert.equal((await host.saveLayout(resolve, user, id(82), scope.signal)).expected_version, 1)
  await assert.rejects(session.perform(panel, intent, token), { reason: 'AUTHORITY_UNAVAILABLE' })
  assert.equal(reads, 1)
  assert.equal((await session.perform(panel, intent, token)).revision, 2)
  assert.equal(reads, 2)
  assert.equal(state.views.get(panel).slots[0].value, 12)
  await assert.rejects(session.perform(panel, intent, token), { reason: 'VERSION_CONFLICT' })
  assert.equal(reads, 3)
  let release
  delayed = new Promise((r) => (release = r))
  const pending = session.read(panel, query)
  listener()
  await tick()
  release()
  await assert.rejects(pending, { code: 'stale_view' })
  assert.equal(reads, 4)
  life.disconnected()
  assert.equal(state.views.get(panel).context.revision, 2)
  assert.equal(sdk.panelError(err), 'unavailable')
  await assert.rejects(session.read(panel, query), { code: 'stale_view' })
  listener()
  await tick()
  assert.equal(reads, 5)
  revoked = true
  listener()
  await tick()
  assert.equal(state, undefined)
  assert.equal(sdk.panelError(err), 'forbidden')
  assert.ok(session.closed && releases > 0 && exits > 0)
  await assert.rejects(session.refresh(), { code: 'stale_view' })
  assert.equal(writes, 3)
  const ro = create({ resolve: async () => projection, readContext: async () => model() })
  assert.ok((await ro.readContext(projection, p.id, scope.signal)).readOnly)
  await assert.rejects(
    ro.resolve({ ...resolve, session_kind: undefined, session_uuid: undefined }, scope.signal),
  )
  await assert.rejects(
    ro.resolve(
      { contract: resolve.contract, agent_uuid: resolve.agent_uuid, locale: resolve.locale },
      scope.signal,
    ),
    { code: 'forbidden' },
  )
  await assert.rejects(ro.resolve({ ...resolve, extra: null }, scope.signal), { reason: 'schema' })
  // Two visible panels may share facts. Discard the whole response on a torn read.
  const second = { ...p, id: 'another' }
  for (const mismatch of ['revision', 'value', 'none']) {
    let applied = 0,
      cleared = 0
    const pair = create({
      resolve: async () => ({ ...projection, panels: [p, second] }),
      readContext: async (_view, key) => {
        const fresh = model()
        if (key === second.id) {
          if (mismatch === 'revision') fresh.context.revision++
          if (mismatch === 'value') fresh.slots[0].value = 12
        }
        return fresh
      },
    })
    const observer = sdk.openPanelSession(pair, resolve, view.identity, {
      apply(s) {
        assert.equal(s.views.size, 2)
        applied++
      },
      clear() {
        cleared++
      },
      error(e) {
        assert.equal(sdk.panelError(e), 'stale_view')
      },
    })
    if (mismatch === 'none') {
      await observer.refresh()
      assert.equal(applied, 1)
    } else {
      await assert.rejects(observer.refresh(), { code: 'stale_view' })
      assert.equal(applied, 0)
      assert.equal(cleared, 1)
    }
    observer.dispose()
  }
  console.log('session', host.mode, reads, rows, plans, writes)
}
let bus,
  notifications = 0,
  denials = 0,
  disposed = 0
const subscribe = sdk.bindPanelEvents(
  {
    subscribe(o) {
      bus = o
      return {
        dispose() {
          ++disposed
        },
      }
    },
  },
  () => ['context.changed'],
)
const unbind = subscribe(
  projection.view_id,
  (...args) => {
    assert.deepEqual(args, [])
    ++notifications
  },
  {
    revoked() {
      denials++
    },
    disconnected() {},
    error(e) {
      throw e
    },
  },
)
const msg = {
  contract: 'powerx.agent-context/v1',
  event_uuid: id(85),
  occurred_at: '2026-12-31T01:00:00Z',
  type: 'context.committed',
  context_uuid: p.context_uuid,
  revision: 2,
}
bus.onEvent({ payload: msg })
bus.onEvent({ payload: { ...msg, revision: 9, event_uuid: id(86) } })
await bus.onRecovered(new AbortController().signal)
await bus.onRecoveryRequired(new AbortController().signal)
bus.onPermissionDenied()
unbind()
bus.onEvent({ payload: msg })
assert.deepEqual([notifications, denials, disposed], [4, 1, 1])
console.log('events ok')

if (process.env.PX_PANEL_EXCHANGE) {
  const { readFileSync } = await import('node:fs')
  for (const domain of ['commerce', 'media', 'auto']) {
    const raw = JSON.parse(
      readFileSync(process.env.PX_PANEL_EXCHANGE + '/' + domain + '.json', 'utf8'),
    )
    const v = sdk.checkProjection(raw.projection)
    const p = v.panels[0]
    const visible = sdk.presentContext(raw.view, {
      identity: id(33),
      project: p.title,
      display: {},
      allowDynamic: raw.allowDynamic,
    })
    const host = sdk.createStandalonePanelHost({
      resolve: async () => v,
      readContext: async () => visible,
    })
    const result = await host.readContext(v, p.id, new AbortController().signal)
    assert.equal(result.context.context_uuid, p.context_uuid)
    assert.equal(result.slots.length, p.sections.flatMap((g) => g.fields).length)
    assert.equal(result.readOnly, true)
    console.log('Go -> TS', domain, v.mode, result.slots.length)
  }
}
