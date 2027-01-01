import type { AgentContext as AC, AgentPanel as AP } from '@artisan-cloud/plugin-framework-client'
import type zh from './zh.json'
export type Messages = typeof zh
export type Locale = 'zh' | 'en'
export type Permission = AC.Action | 'read' | 'source' | 'history' | 'edit' | 'propose' | 'save'
export type Grants = Readonly<Record<string, readonly Permission[]>>
export interface Presentation {
  /** Display labels come from the host's authorized, localized read model. */
  units?: Record<string, string>
  options?: Record<string, Record<string, string>>
  impacts?: Record<string, string>
  evidence?: Record<string, string>
  actors?: Record<string, string>
}
export type View = (
  | { context: AC.ObjectContext; panel?: undefined }
  | { context: AC.Context; panel: AP.PanelView }
) & {
  identity: string
  project: string
  manifest: AC.Manifest
  slots: AC.Slot[]
  changes: AC.ChangeSet[]
  revisions: AC.Revision[]
  grants: Grants
  display: Presentation
  readOnly?: boolean
  archived?: boolean
}
export type {
  ContextIntent as Intent,
  OperationDraft,
} from '@artisan-cloud/plugin-framework-client'
export interface Editing {
  slot: AC.Slot
  action: AC.Operation['action']
  revision?: AC.Revision
  item?: AC.Item
  change?: AC.ChangeSet
  repropose?: boolean
  baseline: number
}
export function formatValue(t: Messages, display: Presentation, d: AC.Definition, v?: AC.Value) {
  if (v === undefined) return t.missing
  if (typeof v === 'boolean') return v ? t.yes : t.no
  const labels = display.options?.[d.key]
  const label = labels && Object.hasOwn(labels, String(v)) ? labels[String(v)] : String(v)
  return label + (d.unit ? ' ' + (display.units?.[d.unit] ?? d.unit) : '')
}
export function allowed(view: View, key: string, action: Permission) {
  if ((view.readOnly || view.archived) && action !== 'history' && action !== 'source') return false
  return view.grants[key]?.includes(action) === true
}
export function canWriteManually(view: View, d: AC.Definition, action: AC.Operation['action']) {
  return (
    d.policy.sources.includes('manual') &&
    allowed(view, d.key, action) &&
    (allowed(view, d.key, 'propose') ||
      (d.policy.confirmation === 'manual_save' && allowed(view, d.key, 'save')))
  )
}
export function messageFor(err: unknown, t: Messages) {
  const reason = (err as { reason?: string })?.reason
  switch (reason) {
    case 'VERSION_CONFLICT':
    case 'IMPACT_CHANGED':
      return t.conflict
    case 'DEFINITION_CHANGED':
      return t.invalidDefinition
    case 'CHANGE_EXPIRED':
      return t.expiredHint
    case 'PROJECT_ARCHIVED':
      return t.archived
    case 'REVIEW_REQUIRED':
      return t.reviewRequired
    case 'UNAUTHENTICATED':
    case 'NOT_FOUND':
    case 'FORBIDDEN':
      return t.lost
    case 'EVIDENCE_STALE':
      return t.stale
    case 'INVALID_VALUE':
      return t.invalid
    case 'SLOT_LOCKED':
      return t.helpLock
    case 'AUTHORITY_UNAVAILABLE':
      return t.offline
    default:
      return t.error
  }
}
