import { rules } from './agent-context-http'

// Only the closed set emitted from the pinned 034 contract is supported.
// No runtime schema loading, code evaluation or implicit input coercion.
export interface WireRule {
  type?: 'object' | 'array' | 'integer' | 'number' | 'string' | 'boolean'
  const?: unknown
  enum?: readonly unknown[]
  minimum?: number
  maximum?: number
  minLength?: number
  maxLength?: number
  pattern?: string
  format?: 'uuid' | 'date-time'
  properties?: Record<string, number>
  required?: readonly string[]
  additionalProperties?: false
  items?: number
  minItems?: number
  maxItems?: number
  uniqueItems?: boolean
  oneOf?: readonly number[]
  allOf?: readonly number[]
  if?: number
  then?: number
  else?: number
  not?: number
}

function isUTC(value: string) {
  if (!/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?Z$/.test(value)) return false
  const date = new Date(value)
  return Number.isFinite(date.valueOf()) && date.toISOString().slice(0, 19) === value.slice(0, 19)
}

function canonical(value: unknown): string {
  if (Array.isArray(value)) return '[' + value.map(canonical).join(',') + ']'
  if (value && typeof value === 'object') {
    const v = value as Record<string, unknown>
    return (
      '{' +
      Object.keys(v)
        .sort()
        .map((k) => JSON.stringify(k) + ':' + canonical(v[k]))
        .join(',') +
      '}'
    )
  }
  return JSON.stringify(value)
}

const patterns = rules.map((rule) => (rule.pattern ? new RegExp(rule.pattern, 'u') : undefined))
export function matchesRule(index: number, value: unknown): boolean {
  const rule = rules[index]
  if (!rule) return false
  if (
    (Object.hasOwn(rule, 'const') && rule.const !== value) ||
    (rule.enum && !rule.enum.includes(value))
  )
    return false
  if (
    rule.type === 'integer'
      ? !Number.isSafeInteger(value)
      : rule.type === 'array'
        ? !Array.isArray(value)
        : rule.type === 'object'
          ? !value || typeof value !== 'object' || Array.isArray(value)
          : rule.type && typeof value !== rule.type
  )
    return false
  if (
    typeof value === 'number' &&
    (!Number.isFinite(value) ||
      Math.abs(value) > Number.MAX_SAFE_INTEGER ||
      (rule.minimum !== undefined && value < rule.minimum) ||
      (rule.maximum !== undefined && value > rule.maximum))
  )
    return false
  if (typeof value === 'string') {
    const length = Array.from(value).length
    if (
      (rule.minLength !== undefined && length < rule.minLength) ||
      (rule.maxLength !== undefined && length > rule.maxLength) ||
      (rule.format === 'date-time' && !isUTC(value)) ||
      (rule.pattern && !patterns[index]!.test(value))
    )
      return false
  }
  if (Array.isArray(value)) {
    if (
      (rule.minItems !== undefined && value.length < rule.minItems) ||
      (rule.maxItems !== undefined && value.length > rule.maxItems)
    )
      return false
    if (rule.items !== undefined)
      for (const item of value) if (!matchesRule(rule.items, item)) return false
    if (rule.uniqueItems && new Set(value.map(canonical)).size !== value.length) return false
  } else if (value && typeof value === 'object') {
    const obj = value as Record<string, unknown>
    if (rule.required?.some((k) => !Object.hasOwn(obj, k))) return false
    if (rule.properties) {
      if (rule.additionalProperties === false) {
        const prototype = Object.getPrototypeOf(value)
        if (prototype !== Object.prototype && prototype !== null) return false
        if (Object.keys(value).some((k) => !Object.hasOwn(rule.properties!, k))) return false
      }
      for (const [key, child] of Object.entries(rule.properties))
        if (Object.hasOwn(obj, key) && !matchesRule(child, obj[key])) return false
    }
  }
  if (rule.allOf && !rule.allOf.every((child) => matchesRule(child, value))) return false
  if (rule.oneOf && rule.oneOf.filter((child) => matchesRule(child, value)).length !== 1) return false
  if (rule.not !== undefined && matchesRule(rule.not, value)) return false
  if (rule.if !== undefined) {
    const next = matchesRule(rule.if, value) ? rule.then : rule.else
    if (next !== undefined && !matchesRule(next, value)) return false
  }
  return true
}
