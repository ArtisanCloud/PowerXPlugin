// Pinned synthetic sources only. No host credentials or services.
import { readFileSync } from 'node:fs'
export const read = (name, context = false) =>
  new Uint8Array(
    readFileSync(
      'framework/backend/go/runtime/' +
        (context ? 'agentcontext' : 'agentpanel') +
        '/testdata/' +
        name +
        '.json',
    ),
  )
export const sample = (name, context = false) =>
  JSON.parse(new TextDecoder().decode(read(name, context)))
export const id = (i) => '00000000-0000-4000-8000-' + String(i).padStart(12, '0')
export const resolve = sample('resolve'),
  projection = sample('projection')
export const dependencies = sample('dependencies')
export async function catalog(sdk) {
  const installation = id(101),
    meta = { installation, version: '1.0.0' },
    skills = []
  for (const [name, d] of Object.entries(dependencies)) {
    const declaration = name === 'media' ? read(name, true) : read('commerce-context')
    const queries = Object.fromEntries(
      Object.entries(d.data).map(([key, data]) => [
        key,
        { ...meta, ...data, permission: 'query.read' },
      ]),
    )
    const actions = d.actions.map((a) => ({
      ...meta,
      ...a,
      permission: 'plans.prepare',
      args: Object.fromEntries(Object.entries(a.args).map(([k, type]) => [k, { type }])),
    }))
    skills.push({
      installation,
      source: d.source,
      declaration,
      digest: await sdk.digest(declaration),
      queries,
      actions,
    })
  }
  return { installation, skills }
}
export function model(p = projection.panels[0], media = false) {
  const m = media ? sample('media', true) : sample('commerce-context')
  const base = media ? dependencies.media : dependencies.commerce
  const context_uuid = p.context_uuid
  const declared = p.sections.flatMap((g) => g.fields)
  const owner =
    p.scope === 'session'
      ? { scope: p.scope, session_uuid: resolve.session_uuid, session_kind: resolve.session_kind }
      : { scope: p.scope, project_uuid: id(32) }
  const context = {
    tenant_uuid: id(31),
    context_uuid,
    owner,
    authority: 'core',
    revision: 1,
    ...base.source,
  }
  const grants = {}
  const slots = declared.map(({ bind, slot_uuid, read_only }) => {
    const definition = m.slots.find((d) => d.key === bind)
    const locked = base.slots?.[bind]?.locked ?? false
    grants[bind] = read_only
      ? ['read']
      : [
          'read',
          'update',
          'clear',
          'propose',
          'save',
          'source',
          'confirm',
          'reject',
          'history',
          'lock',
        ]
    return {
      slot_uuid,
      context_uuid,
      definition,
      origin: 'skill',
      state: 'confirmed',
      locked,
      version: 1,
      value: definition.type === 'boolean' ? true : (definition.options?.[1] ?? 10),
      evidence_uuids: [],
      updated_at: '2026-12-31T01:00:00Z',
    }
  })
  m.slots = slots.map((s) => s.definition)
  return {
    identity: id(33),
    project: p.title,
    context,
    slots,
    manifest: m,
    grants,
    changes: [],
    revisions: [],
    display: {},
  }
}
