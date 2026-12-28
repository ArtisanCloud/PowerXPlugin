import { lstat, mkdir, readFile, realpath } from 'node:fs/promises'
import { userInfo } from 'node:os'
import { dirname, isAbsolute, join, normalize } from 'node:path'
import { PublisherProxyError } from './proxy'

const invalid = (): never => { throw new PublisherProxyError('PUBLISHER_BUILD_SCHEDULE_FAILED', 503) }
const absolute = (p: string) => isAbsolute(p) && normalize(p) === p && !p.endsWith('/') && !/[\r\n\0]/.test(p)

// Keep in sync with tools/cli/internal/buildjob/policy.go. A workspace cannot
// supply policy or redirect node discovery through HOME or XDG_CONFIG_HOME.
export const policyKeys = [
  'PX_PLUGIN_SCHEDULER', 'PX_PLUGIN_BUILD_ROOT', 'PX_PLUGIN_GO_CACHE', 'PX_PLUGIN_NPM_CACHE',
  'PX_PLUGIN_XDOCKER_RUNNER', 'PX_PLUGIN_XDOCKER_RESOURCE_CLI', 'XDOCKER_RESOURCE_CLI', 'XDOCKER_JOB_ID',
]

async function config(path: string, keys: string[]): Promise<Record<string, string> | undefined> {
  const info = await lstat(path).catch((e: NodeJS.ErrnoException) => {
    if (e.code !== 'ENOENT') invalid()
    return undefined
  })
  if (!info) return
  if (!info.isFile() || info.size > 65536 || info.uid !== process.getuid?.() || (info.mode & 0o022) || await realpath(path) !== path)
    return invalid()
  const data = JSON.parse(await readFile(path, 'utf8')) as Record<string, string>
  if (!data || typeof data !== 'object' || Array.isArray(data) || Object.entries(data).some(([k, v]) => !keys.includes(k) || typeof v !== 'string'))
    return invalid()
  return data
}

export async function workstation(home = userInfo().homedir, env = process.env) {
  try {
    const uid = process.getuid?.()
    if (uid === undefined || !absolute(home)) return invalid()
    const node = await config(join(home, '.config/xdocker/build-node.json'), ['state', 'runtime'])
    const local = await config(join(home, '.config/px-plugin/workstation.json'), ['scheduler', 'build_root', 'go_cache', 'npm_cache', 'runner', 'resource_cli'])
    if (local && !local.scheduler) return invalid()
    if (node && (!node.runtime || !node.state || !absolute(node.state) || local?.scheduler === 'none')) return invalid()
    const policy = local?.scheduler || (node ? 'xdocker' : '')
    if (policy && env.PX_PLUGIN_SCHEDULER && env.PX_PLUGIN_SCHEDULER !== policy) return invalid()
    const mode = policy || env.PX_PLUGIN_SCHEDULER || 'none'
    if (mode !== 'none' && mode !== 'xdocker') return invalid()
    const expand = (s = '') => s.replaceAll('{uid}', String(uid))
    const setting = (name: string, saved?: string) => {
      const value = expand(env[name]) || expand(saved)
      if (saved && value !== expand(saved)) return invalid()
      if (value && !absolute(value)) return invalid()
      return value
    }
    const base = setting('PX_PLUGIN_BUILD_ROOT', local?.build_root || node?.runtime)
    const go = setting('PX_PLUGIN_GO_CACHE', local?.go_cache)
    setting('PX_PLUGIN_NPM_CACHE', local?.npm_cache)
    setting('PX_PLUGIN_XDOCKER_RESOURCE_CLI', local?.resource_cli)
    const entry = node?.state?.endsWith('/data/native-admin/workstation')
      ? join(dirname(dirname(dirname(node.state))), 'scripts/workstation-run.py') : ''
    const runner = setting('PX_PLUGIN_XDOCKER_RUNNER', local?.runner || entry)
    if (node && base !== expand(node.runtime)) return invalid()
    if (mode === 'xdocker' && (!base || !runner)) return invalid()
    const root = base || join(home, '.cache/px-plugin/builds')
    return { required: mode === 'xdocker', runner, state: node?.state, root, goCache: go || join(root, 'go-cache') }
  } catch { return invalid() }
}

export async function prepareDirectory(path: string, required: boolean) {
  if (!absolute(path)) return invalid()
  if (!required) {
    let ancestor = path
    for (;;) {
      const info = await lstat(ancestor).catch((e: NodeJS.ErrnoException) => {
        if (e.code !== 'ENOENT') invalid()
        return undefined
      })
      if (info) {
        if (!info.isDirectory() || await realpath(ancestor) !== ancestor) return invalid()
        break
      }
      if (dirname(ancestor) === ancestor) return invalid()
      ancestor = dirname(ancestor)
    }
    await mkdir(path, { recursive: true, mode: 0o700 })
  }
  const info = await lstat(path).catch(invalid)
  if (!info.isDirectory() || info.uid !== process.getuid?.() || (info.mode & 0o077) || await realpath(path) !== path)
    return invalid()
}

// Verify admission in the child too, before invoking the compiler. Calling
// a configured launcher is not by itself proof of a scheduler grant.
const checkedBuild = `
  const id = process.env.XDOCKER_JOB_ID || ''
  const group = '/xdockerwork.slice/xdjob-' + id + '.scope'
  if (!/^[a-f0-9]{32}$/.test(id) ||
      !require('node:fs').readFileSync('/proc/self/cgroup', 'utf8').split('\\n').some(l => l.endsWith(group))) process.exit(125)
  const r = require('node:child_process').spawnSync('go', process.argv.slice(1), { stdio: 'inherit' })
  process.exit(r.status ?? 1)
`

export async function compilerCommand(args: string[], policy: Awaited<ReturnType<typeof workstation>>, id: string, groups: string) {
  if (id || groups.includes('/xdockerwork.slice/xdjob-')) {
    if (!/^[a-f0-9]{32}$/.test(id) || !groups.split('\n').some(line => line.endsWith(`/xdockerwork.slice/xdjob-${id}.scope`)))
      return invalid()
    return { program: 'go', args }
  }
  if (!policy.required) return { program: 'go', args }
  const info = await lstat(policy.runner).catch(invalid)
  if (!info.isFile() || (info.mode & 0o022) || (info.uid !== 0 && info.uid !== process.getuid?.()) || await realpath(policy.runner) !== policy.runner)
    return invalid()
  const state = policy.state ? ['--state', policy.state] : []
  return { program: 'python3', args: ['-IB', policy.runner, ...state, '--project', 'PowerXPlugin', '--kind', 'build', '--source', 'publisher-bootstrap', '--wait', '120', '--', process.execPath, '-e', checkedBuild, '--', ...args] }
}
