import type {
  DataView,
  PanelView,
  Projection,
  Rows,
  Prepared,
} from '@artisan-cloud/plugin-framework-client/agent-panel'
import {
  checkPanelView,
  checkRows,
  checkPrepared,
  validate,
  contract,
} from '@artisan-cloud/plugin-framework-client/agent-panel'
import en from './en.json'
import zh from './zh.json'
export type Theme = 'light' | 'dark' | 'auto'
export type Locale = 'zh' | 'en'
export type Messages = typeof zh
export function messages(locale: Locale): Messages {
  return locale === 'zh' ? zh : en
}

export function display(value: unknown, t: Messages): string {
  if (value == null) return t.missing
  if (typeof value === 'boolean') return value ? t.yes : t.no
  if (typeof value === 'number' && Number.isFinite(value)) return String(value)
  if (
    typeof value !== 'string' ||
    /^[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$/i.test(value.trim())
  )
    return t.hidden
  return value
}
export type ResultMap = Readonly<Record<string, Rows | Prepared>>
export function cell(v: Rows['rows'][number], col: DataView['columns'][number], t: Messages) {
  return display(Object.hasOwn(v, col.key) ? v[col.key] : undefined, t)
}
export function results(viewId: string, panel: PanelView, replies: ResultMap) {
  validate('UUID', viewId)
  checkPanelView(panel)
  const data = new Map<string, Rows>()
  const plans = new Set<string>()
  for (const [id, out] of Object.entries(replies)) {
    const input = { contract, view_id: viewId, panel_id: panel.id, item_id: id }
    const target: Pick<Projection, 'view_id' | 'panels'> = { view_id: viewId, panels: [panel] }
    if ('rows' in out) data.set(id, checkRows(out, { ...input, kind: 'read' }, target))
    else {
      checkPrepared(out, { ...input, kind: 'prepare' }, target)
      plans.add(id)
    }
  }
  return { data, plans }
}
