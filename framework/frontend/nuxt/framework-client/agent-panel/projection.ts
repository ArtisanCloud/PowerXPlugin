import type { Layout, PanelView, Projection, Intent, Rows, Prepared } from './messages'
import { contract } from './messages'
import { claim, fail, validate } from './wire'
import { checkLayout, translate, widgetFor, type LayoutPanel } from './catalog'
import type * as AC from '../agent-context'
import { isContextManifest } from '../agent-context'
import { matchesRule } from '../agent-context-wire'
import { httpMethods, rules as contextRules } from '../agent-context-http'

export type Permission = AC.Action | 'read' | 'source' | 'history' | 'edit' | 'propose' | 'save'
export interface ContextView {
  identity: string
  project: string
  manifest: AC.Manifest
  context: AC.Context
  slots: AC.Slot[]
  changes: AC.ChangeSet[]
  revisions: AC.Revision[]
  grants: Readonly<Record<string, readonly Permission[]>>
  display: {
    units?: Record<string, string>
    options?: Record<string, Record<string, string>>
    impacts?: Record<string, string>
    evidence?: Record<string, string>
    actors?: Record<string, string>
  }
  readOnly?: boolean
  archived?: boolean
}
export type AuthorizedContext = Pick<
  ContextView,
  'context' | 'slots' | 'changes' | 'revisions' | 'grants' | 'readOnly'
>
export type Presentation = Pick<ContextView, 'identity' | 'project' | 'display' | 'archived'> & {
  allowDynamic: boolean
}
/** Adapt the Go PanelHost.ReadContext subset. The presentation callback is
 * trusted and scoped to this identity. Never send the full skill or panel manifest. */
export function presentContext(view: AuthorizedContext, presentation: Presentation): ContextView {
  const { allowDynamic, ...labels } = presentation
  if (!labels.identity || !labels.project || typeof allowDynamic !== 'boolean')
    fail('/identity', 'authority')
  return {
    ...view,
    ...labels,
    manifest: {
      contract: 'powerx.agent-context/v1',
      definition_revision: view.context.definition_revision,
      allow_dynamic: allowDynamic,
      slots: view.slots.filter((s) => s.origin === 'skill').map((s) => s.definition),
    },
  }
}
function validManifest(v: ContextView) {
  if (isContextManifest(v.manifest)) return true
  // A projected subset may contain only dynamic fields after filtering.
  const m: AC.Manifest = v.manifest
  return (
    !!m &&
    m.contract === 'powerx.agent-context/v1' &&
    m.allow_dynamic === true &&
    m.slots?.length === 0 &&
    v.slots.length > 0 &&
    v.slots.every((s) => s.origin === 'dynamic')
  )
}
export type SectionView = PanelView['sections'][number]
export type DataView = PanelView['data'][number]
export type ActionView = PanelView['actions'][number]

export function checkPanelView(panel: PanelView) {
  validate('PanelView', panel)
  if (!panel.sections.length && !panel.data.length && !panel.actions.length)
    fail('/sections', 'empty')
  if (panel.scope === 'run' && panel.actions.length) fail('/actions', 'snapshot')
  const sections = new Set<string>(),
    keys = new Set<string>(),
    ids = new Set<string>(),
    slots = new Set<string>()
  for (const [i, g] of panel.sections.entries()) {
    const path = '/sections/' + i
    claim(sections, g.id, path + '/id')
    if (g.collapsed && !g.collapsible) fail(path + '/collapsed', 'section')
    for (const [j, f] of g.fields.entries()) {
      const ptr = path + '/fields/' + j
      claim(keys, f.bind, ptr + '/bind')
      claim(slots, f.slot_uuid, ptr + '/slot_uuid')
      if ((panel.scope === 'run' || f.widget === 'readonly') && !f.read_only)
        fail(ptr + '/read_only', 'authority')
    }
  }
  for (const [i, d] of panel.data.entries()) {
    claim(ids, d.id, '/data/' + i + '/id')
    const cols = new Set<string>()
    for (const [j, c] of d.columns.entries())
      claim(cols, c.key, '/data/' + i + '/columns/' + j + '/key')
  }
  for (const [i, a] of panel.actions.entries()) claim(ids, a.id, '/actions/' + i + '/id')
  return panel
}

/** Validate wire shape and, when supplied, the trusted expected scope. */
export function checkProjection(v: Projection, expected?: Projection) {
  validate('Projection', v)
  if ((v.mode === 'empty') !== !v.panels.length || (v.mode === 'auto' && v.panels.length !== 1))
    fail('/mode', 'mode')
  if (
    v.panels.length
      ? !v.panels.some((p) => p.id === v.default_panel)
      : v.default_panel !== undefined
  )
    fail('/default_panel', 'default')
  if (
    expected &&
    (expected.view_id !== v.view_id || expected.manifest_digest !== v.manifest_digest)
  )
    fail('/view_id', 'stale')
  const ids = new Set<string>()
  for (const [i, p] of v.panels.entries()) {
    const base = '/panels/' + i
    claim(ids, p.id, base + '/id')
    checkPanelView(p)
    if (!expected) continue
    const old = expected.panels.find((q) => q.id === p.id)
    if (
      !old ||
      old.scope !== p.scope ||
      old.context_uuid !== p.context_uuid ||
      old.definition_revision !== p.definition_revision
    )
      fail(base, 'revision')
    for (const [j, g] of p.sections.entries())
      for (const [k, f] of g.fields.entries()) {
        const path = base + '/sections/' + j + '/fields/' + k
        const d = old.sections.find((x) => x.id === g.id)?.fields.find((x) => x.bind === f.bind)
        if (!d) fail(path + '/bind', 'hidden')
        if (d.slot_uuid !== f.slot_uuid || d.widget !== f.widget || d.read_only !== f.read_only)
          fail(path + '/read_only', 'authority')
      }
  }
  if (expected && !same(v, expected)) fail('', 'authority')
  return v
}

export function same(a: unknown, b: unknown): boolean {
  if (a === b) return true
  if (
    !a ||
    !b ||
    typeof a !== 'object' ||
    typeof b !== 'object' ||
    Array.isArray(a) !== Array.isArray(b)
  )
    return false
  const left = Object.entries(a)
  return (
    left.length === Object.keys(b).length &&
    left.every(([k, v]) => Object.hasOwn(b, k) && same(v, (b as Record<string, unknown>)[k]))
  )
}
type IntentScope = Pick<Projection, 'view_id' | 'panels'>
export function checkIntent(i: Intent, v: IntentScope) {
  validate('Intent', i)
  if (i.view_id !== v.view_id) fail('/view_id', 'stale')
  const panel = v.panels.find((p) => p.id === i.panel_id)
  if (!panel) fail('/panel_id', 'panel')
  if (!(i.kind === 'read' ? panel.data : panel.actions).some((d) => d.id === i.item_id))
    fail('/item_id', 'intent')
  return panel
}
export function checkRows(out: Rows, i: Intent, v: IntentScope, limit = 50) {
  validate('Rows', out)
  const p = checkIntent(i, v)
  if (
    i.kind !== 'read' ||
    out.view_id !== i.view_id ||
    out.panel_id !== i.panel_id ||
    out.item_id !== i.item_id
  )
    fail('/view_id', 'stale')
  const cols = p.data.find((d) => d.id === i.item_id)!.columns.map((c) => c.key)
  if (out.rows.length > limit) fail('/rows', 'limit')
  for (const [index, row] of out.rows.entries())
    for (const [key, val] of Object.entries(row)) {
      const path = '/rows/' + index + '/' + key
      if (!cols.includes(key)) fail(path, 'column')
      if (typeof val === 'string' && val.includes('<') && val.includes('>')) fail(path, 'text')
    }
  return out
}
export function checkPrepared(out: Prepared, i: Intent, v: IntentScope) {
  validate('Prepared', out)
  checkIntent(i, v)
  if (
    i.kind !== 'prepare' ||
    out.view_id !== i.view_id ||
    out.panel_id !== i.panel_id ||
    out.item_id !== i.item_id
  )
    fail('/view_id', 'stale')
  return out
}

/** Join by UUID and exact key. No unknown field, history or candidate item
 * may be passed down to the renderer, even while a tab is inactive. */
export function bindView(
  p: PanelView,
  v: ContextView,
  canPerform: boolean,
  canReadSources = true,
): ContextView {
  checkPanelView(p)
  const c = v.context
  const contextRule = contextRules[httpMethods.GetContext.response]?.properties?.data
  if (
    !v.identity ||
    contextRule == null ||
    !matchesRule(contextRule, c) ||
    !validManifest(v) ||
    c.owner.scope !== p.scope ||
    c.context_uuid !== p.context_uuid ||
    c.definition_revision !== p.definition_revision ||
    c.definition_revision !== v.manifest.definition_revision
  )
    fail('/context', 'stale')
  const byId = new Map(v.slots.map((s) => [s.slot_uuid, s]))
  const joined = p.sections.flatMap((g) => g.fields)
  if (byId.size !== joined.length || v.slots.length !== joined.length) fail('/slots', 'hidden')
  const grants: Record<string, Permission[]> = Object.create(null)
  const readonly = v.readOnly || v.archived || p.scope === 'run' || !canPerform
  const keys = new Set(joined.map((f) => f.bind))
  const visible = (k: string) => keys.has(k)
  const slots = joined.map((f) => {
    const s = byId.get(f.slot_uuid)
    if (
      !s ||
      s.definition.key !== f.bind ||
      s.context_uuid !== c.context_uuid ||
      s.state === 'removed'
    )
      fail('/slots', 'stale')
    const d = s.definition
    if (
      !Number.isSafeInteger(s.version) ||
      s.version < 1 ||
      !['skill', 'dynamic'].includes(s.origin) ||
      !['confirmed', 'missing'].includes(s.state) ||
      typeof s.locked !== 'boolean'
    )
      fail('/slots', 'revision')
    if (s.state === 'confirmed') {
      const value = s.value
      const valid =
        d.type === 'string'
          ? typeof value === 'string' && value.trim() && (!d.options || d.options.includes(value))
          : d.type === 'boolean'
            ? typeof value === 'boolean'
            : typeof value === 'number' &&
              Number.isFinite(value) &&
              Math.abs(value) <= Number.MAX_SAFE_INTEGER &&
              (d.type !== 'integer' || Number.isSafeInteger(value)) &&
              (d.minimum == null || value >= d.minimum) &&
              (d.maximum == null || value <= d.maximum)
      if (!valid) fail('/slots', 'value')
    } else if (s.value !== undefined) fail('/slots', 'value')
    if (s.origin === 'dynamic') {
      const slotIndex = contextRules[httpMethods.GetSlot.response]?.properties?.data
      const defIndex =
        slotIndex == null ? undefined : contextRules[slotIndex]?.properties?.definition
      if (defIndex == null || !matchesRule(defIndex, d) || !d.key.startsWith('custom.'))
        fail('/slots', 'revision')
    }
    widgetFor(d, f.widget)
    if (d.depends_on?.some((k) => !visible(k))) fail('/slots', 'hidden')
    const declared = v.manifest.slots.find((x) => x.key === d.key)
    if (
      (s.origin === 'skill' && (!declared || !same(d, declared))) ||
      (s.origin === 'dynamic' && (!v.manifest.allow_dynamic || declared))
    )
      fail('/slots', 'revision')
    const list = (v.grants[f.bind] ?? []).filter((k) => k !== 'source' || canReadSources)
    if (!list.includes('read')) fail('/grants', 'authority')
    if (!f.read_only && (s.locked || !d.policy.editable)) fail('/slots', 'authority')
    const blocked = readonly || f.read_only || s.locked || f.widget === 'readonly'
    const unlock =
      !readonly &&
      s.locked &&
      d.policy.lockable &&
      f.widget !== 'readonly' &&
      list.includes('unlock')
    grants[f.bind] = list.filter(
      (op) =>
        ['read', 'source', 'history'].includes(op) ||
        !blocked ||
        (unlock && ['unlock', 'propose', 'save'].includes(op)),
    )
    return { ...s, evidence_uuids: list.includes('source') ? s.evidence_uuids : [] }
  })
  if (
    v.manifest.slots.some((d) => !visible(d.key)) ||
    Object.keys(v.grants).some((k) => !visible(k))
  )
    fail('/manifest/slots', 'hidden')
  for (const item of v.changes) {
    if (
      item.context_uuid !== p.context_uuid ||
      item.definition_revision !== p.definition_revision ||
      item.items.some((i) => !visible(i.operation.slot_key))
    )
      fail('/changes', 'hidden')
  }
  for (const rev of v.revisions) {
    if (
      rev.context_uuid !== p.context_uuid ||
      rev.slot.context_uuid !== p.context_uuid ||
      byId.get(rev.slot.slot_uuid)?.definition.key !== rev.slot.definition.key ||
      !grants[rev.slot.definition.key]?.includes('history')
    )
      fail('/revisions', 'hidden')
  }
  const source = (key: string) => grants[key]?.includes('source')
  const changes = v.changes.map((c) => ({
    ...c,
    items: c.items.map((i) =>
      source(i.operation.slot_key)
        ? i
        : { ...i, operation: { ...i.operation, evidence_uuids: [] } },
    ),
  }))
  const revisions = v.revisions.map((r) =>
    source(r.slot.definition.key)
      ? r
      : { ...r, evidence_uuids: [], slot: { ...r.slot, evidence_uuids: [] } },
  )
  return { ...v, slots, grants, changes, revisions, readOnly: !!readonly }
}

/** Preview can only remove or reorder an existing authorized projection.
 * No hidden field can be recovered from the release descriptor. */
export function previewLayout(
  base: Projection,
  panels: readonly LayoutPanel[],
  tenant?: Layout,
  user?: Layout,
  locale = 'en',
) {
  checkProjection(base)
  if ((tenant && tenant.layer !== 'tenant') || (user && user.layer !== 'user'))
    fail('/layer', 'schema')
  for (const layer of [tenant, user]) if (layer) checkLayout(layer, base.manifest_digest, panels)
  const ordered = base.panels
    .flatMap((p) => {
      const t = tenant?.layer === 'tenant' ? tenant.items.find((x) => x.id === p.id) : undefined
      const u = user?.layer === 'user' ? user.items.find((x) => x.id === p.id) : undefined
      const definition = panels.find((x) => x.id === p.id)
      if (!definition || t?.enabled === false) return []
      const sections = p.sections.flatMap((g) => {
        const fields = g.fields
          .filter((f) => !t?.hidden_fields?.includes(f.bind))
          .map((f) => ({ ...f, read_only: true }))
        return fields.length
          ? [
              {
                ...g,
                collapsed: u ? g.collapsible && u.collapsed_sections.includes(g.id) : g.collapsed,
                fields,
              },
            ]
          : []
      })
      if (!sections.length && !p.data.length) return []
      const panel = {
        ...p,
        sections,
        actions: [],
        title: t?.title ? translate(t.title, locale) : p.title,
      }
      return [{ panel, order: u?.order ?? t?.order ?? definition.order }]
    })
    .sort((a, b) => a.order - b.order || (a.panel.id < b.panel.id ? -1 : 1))
    .map((r) => r.panel)
  const next: Projection = {
    contract,
    panels: ordered,
    view_id: base.view_id,
    manifest_digest: base.manifest_digest,
    mode: ordered.length ? base.mode : 'empty',
  }
  if (ordered.length)
    next.default_panel = [user?.default_panel, tenant?.default_panel, ordered[0]!.id].find((k) =>
      ordered.some((p) => p.id === k),
    )!
  return checkProjection(next)
}
