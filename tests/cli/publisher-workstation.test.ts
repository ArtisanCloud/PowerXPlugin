import assert from 'node:assert/strict'
import { mkdir, mkdtemp, readFile, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { compilerCommand, workstation } from '../../framework/frontend/nuxt/framework-admin/publisher/workstation'

test('publisher workstations', async t => {
  const home = await mkdtemp(join(tmpdir(), 'publisher-policy-'))
  t.after(() => rm(home, { recursive: true, force: true }))
  const args = ['build', './cmd/px-plugin']
  const schedule = { code: 'PUBLISHER_BUILD_SCHEDULE_FAILED' }
  const runner = join(home, 'custom', 'scripts', 'workstation-run.py')
  const policy = join(home, '.config/px-plugin/workstation.json')
  const node = join(home, '.config/xdocker/build-node.json')
  const root = join(home, 'work')
  for (const d of ['custom/scripts', '.config/px-plugin', '.config/xdocker']) await mkdir(join(home, d), { recursive: true })
  const standalone = await workstation(home, { PX_PLUGIN_BUILD_ROOT: root, PX_PLUGIN_GO_CACHE: join(home, 'go') })
  assert.equal(standalone.root, root)
  assert.equal(standalone.goCache, join(home, 'go'))
  assert.deepEqual(await compilerCommand(args, standalone, '', ''), { program: 'go', args })
  await assert.rejects(workstation(home, { PX_PLUGIN_SCHEDULER: 'invalid' }), schedule)
  await assert.rejects(workstation(home, { PX_PLUGIN_BUILD_ROOT: 'relative' }), schedule)
  await writeFile(policy, JSON.stringify({ scheduler: 'xdocker', build_root: root, runner }), { mode: 0o600 })
  const configured = await workstation(home, {})
  await assert.rejects(compilerCommand(args, configured, '', ''), schedule)
  await writeFile(runner, '', { mode: 0o600 })
  const cmd = await compilerCommand(args, configured, '', '')
  assert.equal(cmd.program, 'python3')
  assert.equal(cmd.args[1], runner)
  const id = '1'.repeat(32)
  const groups = '0::/user.slice/xdockerwork.slice/xdjob-' + id + '.scope\n'
  assert.deepEqual(await compilerCommand(args, configured, id, groups), { program: 'go', args })
  for (const w of [configured, standalone]) {
    await assert.rejects(compilerCommand(args, w, '', groups), schedule)
    await assert.rejects(compilerCommand(args, w, id, ''), schedule)
    await assert.rejects(compilerCommand(args, w, '0'.repeat(32), groups), schedule)
  }
  await assert.rejects(workstation(home, { PX_PLUGIN_SCHEDULER: 'none' }), schedule)
  await rm(policy)
  await writeFile(node, JSON.stringify({ runtime: root, state: join(home, 'custom/data/native-admin/workstation') }), { mode: 0o600 })
  const enrolled = await workstation(home, { HOME: '/unused' })
  assert.equal(enrolled.runner, runner)
  assert.equal((await compilerCommand(args, enrolled, '', '')).program, 'python3')
  await assert.rejects(workstation(home, { PX_PLUGIN_SCHEDULER: 'none' }), schedule)
  await writeFile(policy, '{"scheduler":"none"}', { mode: 0o600 })
  await assert.rejects(workstation(home, {}), schedule)
  await writeFile(node, '{')
  await assert.rejects(workstation(home, {}), schedule)
})

test('reuse current admission when scheduled', async t => {
  const id = process.env.XDOCKER_JOB_ID
  if (!id) return t.skip('XDOCKER_JOB_ID')
  const w = await workstation()
  const groups = await readFile('/proc/self/cgroup', 'utf8')
  assert.equal((await compilerCommand(['build'], w, id, groups)).program, 'go')
})
