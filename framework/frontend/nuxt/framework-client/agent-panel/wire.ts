import { definitions, type Messages, type Failure, contract } from './messages'
export const maxManifestBytes = 256 * 1024
export class PanelIssue extends Error {
  constructor(
    readonly pointer: string,
    readonly reason: string,
  ) {
    super('panel.' + reason)
  }
}
export function fail(pointer: string, reason: string): never {
  throw new PanelIssue(pointer, reason)
}
export class PanelError extends Error {
  readonly contract = contract
  constructor(readonly code: Failure['code']) {
    super(code)
  }
}
const reserved = (id: string) =>
  id.split('.').some((p) => ['__proto__', 'prototype', 'constructor'].includes(p))
const escape = (s: string) => s.replaceAll('~', '~0').replaceAll('/', '~1')

// JSON.parse alone would lose duplicate members. Walk the grammar first
// and compare decoded object keys, including their escaped spellings.
export function parseStrict(text: string): unknown {
  let pos = 0
  function space() {
    while (pos < text.length && ' \r\n\t'.includes(text[pos]!)) pos++
  }
  function take(c: string) {
    space()
    if (text[pos] !== c) return false
    pos++
    return true
  }
  function str(path: string): string {
    space()
    const start = pos
    if (text[pos++] !== '"') fail(path, 'json')
    while (pos < text.length) {
      const char = text[pos++]
      if (char === '"') {
        const s: string = JSON.parse(text.slice(start, pos))
        if (/[\uD800-\uDFFF]/u.test(s)) fail(path, 'json')
        return s
      }
      if (char === '\\') pos++
    }
    return fail(path, 'json')
  }
  function walk(path: string, depth: number) {
    if (depth > 64) fail(path, 'json')
    if (take('{')) {
      if (take('}')) return
      const keys = new Set<string>()
      do {
        const key = str(path),
          p = path + '/' + escape(key)
        if (keys.has(key)) fail(p, 'duplicate')
        if (reserved(key)) fail(p, 'reserved')
        keys.add(key)
        if (!take(':')) fail(p, 'json')
        walk(p, depth + 1)
      } while (take(','))
      if (!take('}')) fail(path, 'json')
    } else if (take('[')) {
      if (take(']')) return
      let i = 0
      do {
        walk(path + '/' + i++, depth + 1)
      } while (take(','))
      if (!take(']')) fail(path, 'json')
    } else if (text[pos] === '"') str(path)
    else {
      const start = pos
      while (pos < text.length && !',]} \r\n\t'.includes(text[pos]!)) pos++
      if (start === pos) fail(path, 'json')
    }
  }
  try {
    walk('', 0)
    space()
    if (pos !== text.length) fail('', 'json')
    return JSON.parse(text)
  } catch (e) {
    if (e instanceof PanelIssue) throw e
    return fail('', 'json')
  }
}

type Rule = {
  $ref?: string
  type?: string
  const?: string
  enum?: readonly string[]
  properties?: Record<string, Rule>
  propertyNames?: Rule
  additionalProperties?: Rule | false
  required?: readonly string[]
  dependentRequired?: Record<string, readonly string[]>
  minProperties?: number
  maxProperties?: number
  items?: Rule
  minItems?: number
  maxItems?: number
  uniqueItems?: boolean
  minLength?: number
  maxLength?: number
  pattern?: string
  minimum?: number
  maximum?: number
  oneOf?: readonly Rule[]
}
type Name = keyof Messages
const rules: Readonly<Record<Name, Rule>> = definitions
const patterns = new Map<string, RegExp>()
function canonical(v: unknown): string {
  if (Array.isArray(v)) return '[' + v.map(canonical).join(',') + ']'
  if (v && typeof v === 'object')
    return (
      '{' +
      Object.keys(v)
        .sort()
        .map((k) => JSON.stringify(k) + ':' + canonical((v as Record<string, unknown>)[k]))
        .join(',') +
      '}'
    )
  return JSON.stringify(v)
}
function check(rule: Rule, v: unknown, path: string): void {
  if (rule.$ref) {
    check(rules[rule.$ref.slice(8) as Name], v, path)
    return
  }
  if (rule === rules.Id && typeof v === 'string' && reserved(v)) fail(path, 'reserved')
  if (rule.oneOf) {
    const candidates = rule.oneOf.filter((child) => {
      try {
        check(child, v, path)
        return true
      } catch (error) {
        if (!(error instanceof PanelIssue)) throw error
        return false
      }
    })
    if (candidates.length !== 1) {
      if (rule === rules.Layout && v && typeof v === 'object') {
        const layer = (v as { layer?: unknown }).layer
        const branch = rule.oneOf.find((child) => child.properties?.layer?.const === layer)
        if (branch) check(branch, v, path)
      }
      fail(path, 'schema')
    }
    return
  }
  if (rule.const !== undefined && rule.const !== v) fail(path, 'schema')
  if (rule.enum && (typeof v !== 'string' || !rule.enum.includes(v))) fail(path, 'schema')
  switch (rule.type) {
    case undefined:
      return
    case 'object': {
      if (
        !v ||
        typeof v !== 'object' ||
        Array.isArray(v) ||
        ![Object.prototype, null].includes(Object.getPrototypeOf(v))
      )
        fail(path, 'schema')
      const obj = v as Record<string, unknown>
      const keys = Object.keys(obj)
      if (keys.length < (rule.minProperties ?? 0) || keys.length > (rule.maxProperties ?? Infinity))
        fail(path, 'schema')
      for (const k of rule.required ?? [])
        if (!Object.hasOwn(obj, k)) fail(path + '/' + k, 'schema')
      for (const key of keys) {
        const p = path + '/' + escape(key)
        if (reserved(key)) fail(p, 'reserved')
        if (rule.propertyNames) check(rule.propertyNames, key, p)
        if (rule.properties && Object.hasOwn(rule.properties, key))
          check(rule.properties[key]!, obj[key], p)
        else if (rule.additionalProperties) check(rule.additionalProperties, obj[key], p)
        else fail(p, 'schema')
        for (const k of rule.dependentRequired?.[key] ?? [])
          if (!Object.hasOwn(obj, k)) fail(path + '/' + k, 'schema')
      }
      return
    }
    case 'array':
      if (
        !Array.isArray(v) ||
        v.length < (rule.minItems ?? 0) ||
        v.length > (rule.maxItems ?? Infinity)
      )
        fail(path, 'schema')
      for (let i = 0; i < v.length; i++) check(rule.items!, v[i], path + '/' + i)
      if (rule.uniqueItems && new Set(v.map(canonical)).size !== v.length) fail(path, 'schema')
      return
    case 'string': {
      if (typeof v !== 'string' || /[\uD800-\uDFFF]/u.test(v)) fail(path, 'schema')
      const n = Array.from(v).length
      if (n < (rule.minLength ?? 0) || n > (rule.maxLength ?? Infinity)) fail(path, 'schema')
      if (rule.pattern) {
        let re = patterns.get(rule.pattern)
        if (!re) {
          re = new RegExp(rule.pattern, 'u')
          patterns.set(rule.pattern, re)
        }
        if (!re.test(v)) fail(path, 'schema')
      }
      return
    }
    case 'integer':
    case 'number':
      if (
        typeof v !== 'number' ||
        !Number.isFinite(v) ||
        Math.abs(v) > Number.MAX_SAFE_INTEGER ||
        (rule.type === 'integer' && !Number.isSafeInteger(v)) ||
        v < (rule.minimum ?? -Infinity) ||
        v > (rule.maximum ?? Infinity)
      )
        fail(path, 'schema')
      return
    case 'boolean':
      if (typeof v !== 'boolean') fail(path, 'schema')
      return
    case 'null':
      if (v !== null) fail(path, 'schema')
      return
    default:
      fail(path, 'unsupported_contract')
  }
}

export function validate<K extends Name>(name: K, v: unknown): Messages[K] {
  if (!Object.hasOwn(rules, name)) fail('', 'message')
  check(rules[name], v, '')
  return v as Messages[K]
}
export function decode<K extends Name>(name: K, raw: Uint8Array): Messages[K] {
  if (name === 'Manifest' && raw.byteLength > maxManifestBytes) fail('', 'size')
  let text: string
  try {
    text = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(raw)
  } catch {
    return fail('', 'json')
  }
  return validate(name, parseStrict(text))
}
export async function digest(raw: Uint8Array): Promise<string> {
  const bytes = await crypto.subtle.digest('SHA-256', new Uint8Array(raw))
  return Array.from(new Uint8Array(bytes), (v) => v.toString(16).padStart(2, '0')).join('')
}
export function claim(seen: Set<string>, key: string, p: string) {
  if (seen.has(key)) fail(p, 'duplicate')
  seen.add(key)
}
