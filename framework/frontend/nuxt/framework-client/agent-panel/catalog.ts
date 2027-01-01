import type { Definition, Manifest as ContextManifest } from '../agent-context'
import { isContextManifest, schemaVersion } from '../agent-context'
import type { Action, Label, Layout, Manifest, Panel, Source, Widget } from './messages'
import { claim, decode, digest, fail, parseStrict, validate } from './wire'

export interface QueryLock {
  installation: string
  version: string
  permission: string
  readonly: boolean
  columns: readonly string[]
}
export interface ActionLock {
  installation: string
  version: string
  permission: string
  kind: Action['kind']
  target: string
  action: string
  args: Readonly<Record<string, { type: Definition['type']; unit?: string }>>
  required: readonly string[]
}
export interface SkillLock {
  installation: string
  source: Source
  declaration: Uint8Array
  digest: string
  queries: Readonly<Record<string, QueryLock>>
  actions: readonly ActionLock[]
}
export interface Catalog {
  installation: string
  skills: readonly SkillLock[]
}
export interface Publication {
  manifest: Manifest
  digest: string
  installation: string
}
export const compatible = (a: Source, b: Source) =>
  a.skill_id === b.skill_id &&
  a.skill_version === b.skill_version &&
  a.definition_revision === b.definition_revision
export function translate(label: Label, locale: string) {
  for (const k of [locale, locale.split('-')[0]!, 'en', ...Object.keys(label).sort()])
    if (Object.hasOwn(label, k)) return label[k]!
  return fail('', 'schema')
}
// Exhaustive widget allowlist. Manifest strings are never component names.
export function widgetFor(
  d: Definition,
  widget: Widget = 'auto',
  path = '',
): Exclude<Widget, 'auto'> {
  const items: Exclude<Widget, 'auto'>[] =
    d.type === 'boolean'
      ? ['switch']
      : d.type === 'integer' || d.type === 'number'
        ? ['number']
        : d.type === 'string'
          ? d.options?.length
            ? ['select', 'radio']
            : ['text', 'textarea']
          : []
  if (!items.length) fail(path, 'widget')
  if (widget === 'auto') return items[0]!
  if (widget === 'readonly' || items.includes(widget)) return widget
  return fail(path, 'widget')
}
function checkDependency(s: SkillLock, ctx: ContextManifest, installation: string) {
  validate('Source', s.source)
  if (s.installation !== installation) fail('', 'installation')
  if (
    s.source.definition_revision === '00000000-0000-0000-0000-000000000000' ||
    schemaVersion !== '1.0.2' ||
    s.source.definition_revision !== ctx.definition_revision
  )
    fail('', 'revision')
  const ids = new Set<string>()
  for (const d of ctx.slots) {
    validate('Id', d.key)
    if (
      d.key.split('.').some((k) => !k || /^[0-9]+$/.test(k)) ||
      [...ids].some((k) => k.startsWith(d.key + '.') || d.key.startsWith(k + '.')) ||
      (d.minimum !== undefined && d.maximum !== undefined && d.minimum > d.maximum)
    )
      fail('/slots', 'binding')
    claim(ids, d.key, '/slots')
    if (d.key === 'custom' || d.key.startsWith('custom.')) fail('/slots', 'binding')
  }
  const visited = new Set<string>(),
    stack = new Set<string>()
  function visit(k: string) {
    if (visited.has(k)) return
    const item = ctx.slots.find((d) => d.key === k)
    if (!item || stack.has(k)) fail('/slots', 'binding')
    stack.add(k)
    for (const dep of item.depends_on ?? []) visit(dep)
    stack.delete(k)
    visited.add(k)
  }
  for (const k of ids) visit(k)
  for (const [id, q] of Object.entries(s.queries)) {
    if (q.installation !== installation) fail('', 'installation')
    validate('Id', id)
    validate('Source', { ...s.source, skill_version: q.version })
    if (!q.permission) fail('', 'query')
  }
  const actions = new Set<string>()
  for (const a of s.actions) {
    if (a.installation !== installation) fail('', 'installation')
    validate('Source', { ...s.source, skill_version: a.version })
    if (!a.permission) fail('', 'target')
    claim(actions, JSON.stringify([a.kind, a.target, a.action]), '')
  }
}
function checkPanel(p: Panel, skill: SkillLock, m: ContextManifest, path: string) {
  if (p.scope === 'run' && p.actions?.length) fail(path + '/actions', 'snapshot')
  const sections = new Set<string>(),
    fields = new Set<string>(),
    ids = new Set<string>()
  const byKey = new Map(m.slots.map((d) => [d.key, d]))
  p.sections.forEach((section, i) => {
    const loc = path + '/sections/' + i
    claim(sections, section.id, loc + '/id')
    section.fields.forEach((field, j) => {
      const pos = loc + '/fields/' + j
      claim(fields, field.bind, pos + '/bind')
      const d = byKey.get(field.bind)
      if (!d) fail(pos + '/bind', 'binding')
      widgetFor(d, field.widget, pos + '/widget')
    })
  })
  p.data?.forEach((d, i) => {
    const pos = path + '/data/' + i,
      q = skill.queries[d.capability]
    claim(ids, d.id, pos + '/id')
    if (!Object.hasOwn(skill.queries, d.capability) || !q?.readonly)
      fail(pos + '/capability', 'query')
    const used = new Set<string>()
    d.columns.forEach((col, j) => {
      const loc = pos + '/columns/' + j + '/key'
      claim(used, col.key, loc)
      if (!q.columns.includes(col.key)) fail(loc, 'column')
    })
  })
  p.actions?.forEach((a, i) => {
    const pos = path + '/actions/' + i
    claim(ids, a.id, pos + '/id')
    const t = skill.actions.find(
      (x) => x.kind === a.kind && x.target === a.target && x.action === a.action,
    )
    if (!t) fail(pos + '/target', 'target')
    const used = new Set<string>()
    a.inputs.forEach((b, j) => {
      const loc = pos + '/inputs/' + j
      claim(used, b.arg, loc + '/arg')
      const d = byKey.get(b.bind),
        arg = t.args[b.arg]
      if (
        !fields.has(b.bind) ||
        !d ||
        !Object.hasOwn(t.args, b.arg) ||
        !arg ||
        d.type !== arg.type ||
        (d.unit ?? '') !== (arg.unit ?? '')
      )
        fail(loc + '/bind', 'mapping')
    })
    if (!t.required.every((k) => used.has(k))) fail(pos + '/inputs', 'mapping')
  })
}

/** Publication tooling only. The renderer accepts Projection, not a release catalog. */
export async function importPanel(
  agentKey: string,
  bytes: Uint8Array,
  catalog: Catalog,
  prior?: Publication,
): Promise<Publication> {
  const raw = new Uint8Array(bytes)
  const manifest = decode('Manifest', raw)
  if (manifest.agent_key !== agentKey) fail('/agent_key', 'agent')
  const installation = validate('UUID', catalog.installation)
  if (installation === '00000000-0000-0000-0000-000000000000') fail('', 'installation')
  if (prior && (prior.installation !== installation || prior.manifest.agent_key !== agentKey))
    fail('/agent_key', 'installation')
  // Copy inputs before digest awaits so that callers cannot replace bytes while validating.
  const skills = structuredClone(catalog.skills)
  const sum = await digest(raw)
  if (prior && prior.manifest.version === manifest.version && prior.digest !== sum)
    fail('/version', 'immutable')
  const dependencies = new Map<SkillLock, ContextManifest>()
  for (const s of skills) {
    if ((await digest(s.declaration)) !== s.digest) fail('', 'revision')
    let value: unknown
    try {
      value = parseStrict(
        new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(s.declaration),
      )
    } catch {
      return fail('', 'revision')
    }
    if (!isContextManifest(value)) fail('', 'revision')
    if ([...dependencies.keys()].some((e) => compatible(s.source, e.source))) fail('', 'duplicate')
    checkDependency(s, value, installation)
    dependencies.set(s, value)
  }
  const ids = new Set<string>()
  manifest.panels.forEach((panel, i) => {
    const path = '/panels/' + i
    claim(ids, panel.id, path + '/id')
    const skill = skills.find((x) => compatible(x.source, panel.source))
    if (!skill) fail(path + '/source', 'revision')
    checkPanel(panel, skill, dependencies.get(skill)!, path)
  })
  return { manifest, digest: sum, installation }
}
export async function discoverPanels(
  files: Iterable<readonly [string, Uint8Array]>,
  catalogs: ReadonlyMap<string, Catalog>,
  prior?: ReadonlyMap<string, Publication>,
) {
  const result = new Map<string, Publication>()
  for (const [key, bytes] of files) {
    if (!key.startsWith('agent-panels/')) continue
    if (!key.endsWith('.json')) fail('', 'path')
    const agent = validate('Id', key.slice('agent-panels/'.length, -5))
    const catalog = catalogs.get(agent)
    if (!catalog) fail('/agent_key', 'agent')
    if (result.has(agent)) fail('/agent_key', 'duplicate')
    result.set(agent, await importPanel(agent, bytes, catalog, prior?.get(agent)))
  }
  return result
}
/** Only authorized layout metadata is needed in an administrative preview. */
export type LayoutPanel = Pick<Panel, 'id' | 'order'> & {
  sections: ReadonlyArray<{
    id: string
    collapsible?: boolean
    fields: ReadonlyArray<{ bind: string }>
  }>
}
export function checkLayout(layer: Layout, digest: string, panels: readonly LayoutPanel[]) {
  validate('Layout', layer)
  if (layer.manifest_digest !== digest) fail('/manifest_digest', 'stale')
  const list = new Map(panels.map((p) => [p.id, p]))
  if (layer.default_panel && !list.has(layer.default_panel)) fail('/default_panel', 'default')
  const ids = new Set<string>()
  for (const [i, item] of layer.items.entries()) {
    const path = '/items/' + i
    claim(ids, item.id, path + '/id')
    const p = list.get(item.id)
    if (!p) fail(path + '/id', 'panel')
    if ('hidden_fields' in item)
      item.hidden_fields?.forEach((key, j) => {
        if (!p.sections.some((g) => g.fields.some((f) => f.bind === key)))
          fail(path + '/hidden_fields/' + j, 'binding')
      })
    if ('collapsed_sections' in item)
      item.collapsed_sections.forEach((key, j) => {
        if (!p.sections.some((g) => g.id === key && g.collapsible))
          fail(path + '/collapsed_sections/' + j, 'section')
      })
  }
  return layer
}
