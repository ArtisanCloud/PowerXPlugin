// Compile the shipped SFCs in memory and mount them in an intercepted origin.
// No project service, login, port, persisted business data or network calls.
import assert from 'node:assert/strict'
import fs from 'node:fs'
import { dirname, resolve } from 'node:path'
import { createRequire } from 'node:module'

// Keep the compiler, browser and native esbuild binary on the same Skeleton lock.
const require = createRequire(new URL('../skeleton/web-admin/nuxt/package.json', import.meta.url))
const { build } = require('esbuild')
const { chromium } = require('@playwright/test')
const { parse, compileScript } = require('@vue/compiler-sfc')
const root = resolve('framework/frontend/nuxt/framework-admin/layer/app/components/powerx/agent-context')
const load = (p) => JSON.parse(fs.readFileSync(p, 'utf8'))
const data = (n) => load('framework/backend/go/runtime/agentcontext/testdata/' + n + '.json')
const http = data('http')
const response = (n) => structuredClone(http[n].response.data)
const cn = load(root + '/zh.json'),
  en = load(root + '/en.json')
assert.deepEqual(Object.keys(cn).sort(), Object.keys(en).sort())
const script = await build({
  stdin: {
    contents: `
    import { createApp, reactive, h } from 'vue'
    import Panel from './PXAgentContext.vue'
    import { createAgentContextClient } from 'context-client/agent-context'
    import { createAgentContextActions } from 'context-client/agent-context-actions'
    const state = reactive(window.fixture)
    const requests=[]
    window.recorded=requests
    window.state=state
    async function perform(intent,key){
      requests.push(JSON.parse(JSON.stringify({intent,key})))
      if (state.reject) throw {reason: state.reject}
      if (state.decision) {
        const client = createAgentContextClient(async () => state.decision)
        const actions = createAgentContextActions({
          client, contextUUID: state.view.context.context_uuid,
          signal: new AbortController().signal,
          async readBack(result) {
            state.readBack = result
            state.view.changes = [result.change]
          }
        })
        return actions.perform(intent,key)
      }
      if (intent.type==='edit') {
        const c=state.view.changes[0];c.version++
        c.items.find(i=>i.item_uuid===intent.body.item_uuid).operation=intent.body.operation
      }
    }
    createApp({setup:()=>()=>h(Panel,{
      view:state.view,theme:state.theme,locale:state.locale,loading:state.loading,failure:state.failure,
      perform,readSources:async(ids)=>state.evidence.filter(e=>ids.includes(e.evidence_uuid)),
      onReload:()=>{state.failure=undefined}, onRevoked:()=>state.revoked=true
    })}).mount('#app')
  `,
    loader: 'ts',
    resolveDir: root,
  },
  define: {
    'process.env.NODE_ENV': '"production"',
    __VUE_OPTIONS_API__: 'true',
    __VUE_PROD_DEVTOOLS__: 'false',
    __VUE_PROD_HYDRATION_MISMATCH_DETAILS__: 'false',
  },
  bundle: true,
  write: false,
  format: 'iife',
  platform: 'browser',
  alias: {
    'context-client': resolve('framework/frontend/nuxt/framework-client'),
    vue: require.resolve('vue/dist/vue.runtime.esm-bundler.js'),
  },
  plugins: [
    {
      name: 'sfc',
      setup(b) {
        b.onLoad({ filter: /\.vue$/ }, ({ path }) => {
          const { descriptor, errors } = parse(fs.readFileSync(path, 'utf8'), { filename: path })
          assert.deepEqual(errors, [])
          const compiled = compileScript(descriptor, {
            id: path,
            inlineTemplate: true,
            fs: { fileExists: fs.existsSync, readFile: (p) => fs.readFileSync(p, 'utf8') },
          })
          return { contents: compiled.content, loader: 'ts', resolveDir: dirname(path) }
        })
      },
    },
  ],
})
const font = process.env.PX_CONTEXT_FONT
const fontCSS = font
  ? `@font-face{font-family:TestCJK;src:url(data:font/woff2;base64,${fs.readFileSync(resolve(font, 'files/noto-sans-sc-chinese-simplified-400-normal.woff2')).toString('base64')})}body{font-family:TestCJK,system-ui}`
  : ''
const css = fontCSS + '\n' + fs.readFileSync(root + '/panel.css', 'utf8')
const labels = load('scripts/testing/agent-context-locales.json')
function fixture(domain, theme, locale) {
  const manifest = data(domain)
  const ctx = response('GetContext')
  const s = response('ListSlots').items
  const slots = domain === 'airside' ? s : [{ ...s[0], definition: manifest.slots[0], value: 60 }]
  if (locale === 'en')
    for (const slot of slots) {
      slot.definition.label = labels.en.fields[slot.definition.key]
      slot.definition.group_label = labels.en.groups[slot.definition.group]
    }
  const changes = domain === 'airside' ? [response('ProposeChange')] : []
  const current = { ...ctx, definition_revision: manifest.definition_revision }
  const revision = response('GetRevision')
  const revisions = [{ ...revision, slot: { ...slots[0], value: 45 } }]
  const grants = Object.fromEntries(
    slots.map((s) => [
      s.definition.key,
      [
        'set',
        'update',
        'lock',
        'unlock',
        'clear',
        'restore',
        'confirm',
        'reject',
        'edit',
        'source',
        'history',
        'propose',
        'save',
      ],
    ]),
  )
  const evidence = slots.map((s) => ({
    ...response('RegisterEvidence'),
    evidence_uuid: s.evidence_uuids[0],
  }))
  return {
    view: {
      context: current,
      manifest,
      project: locale === 'zh' ? response('GetProject').name : labels.en.project,
      identity: 'fixture',
      slots,
      changes,
      revisions,
      grants,
      display: labels[locale],
    },
    theme,
    locale,
    evidence,
  }
}
const browser = await chromium.launch()
const errors = []
async function mount(width, theme, locale, domain, input = fixture(domain, theme, locale)) {
  const page = await browser.newPage({
    viewport: { width, height: 820 },
    colorScheme: theme === 'dark' ? 'light' : 'dark',
  })
  page.setDefaultTimeout(3000)
  page.on('pageerror', (e) => errors.push(e.message))
  page.on('console', (msg) => {
    if (msg.type() === 'error') errors.push(msg.text())
  })
  await page.route('**/*', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'text/html',
      body: '<!doctype html><html><meta charset="utf-8"><style>body{font:16px system-ui;margin:12px}</style><div id="app"></div></html>',
    }),
  )
  await page.goto('https://framework.invalid/')
  await page.addStyleTag({ content: css })
  await page.evaluate((f) => (window.fixture = f), input)
  await page.addScriptTag({ content: script.outputFiles[0].text })
  await page.evaluate(async () => {
    await document.fonts.ready
  })
  if (font) assert.ok(await page.evaluate(() => document.fonts.check('16px TestCJK')))
  if (errors.length) throw Error(errors.join('\n'))
  return page
}
async function measure(page) {
  const stats = await page.evaluate(() => {
    const root = document.querySelector('.px-agent-context')
    const rgb = (c) =>
      c
        .match(/[0-9.]+/g)
        .slice(0, 3)
        .map(Number)
    function luminance(c) {
      const [r, g, b] = rgb(c)
        .map((v) => v / 255)
        .map((v) => (v <= 0.04045 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4)))
      return r * 0.2126 + g * 0.7152 + b * 0.0722
    }
    let min = 100
    const bad = []
    for (const el of root.querySelectorAll('*')) {
      if (!el.getClientRects().length || el.tagName === 'OPTION' || el.type === 'checkbox') continue
      if (
        !['INPUT', 'SELECT', 'TEXTAREA'].includes(el.tagName) &&
        !Array.from(el.childNodes).some((n) => n.nodeType === 3 && n.textContent.trim())
      )
        continue
      const fg = getComputedStyle(el).color
      let p = el,
        bg
      while (p) {
        bg = getComputedStyle(p).backgroundColor
        if (bg !== 'rgba(0, 0, 0, 0)' && bg !== 'transparent') break
        p = p.parentElement
      }
      const x = luminance(fg),
        y = luminance(bg),
        ratio = (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05)
      min = Math.min(min, ratio)
      if (ratio < 4.5) bad.push([el.tagName, fg, bg, ratio])
    }
    const box = (q) => root.querySelector(q)?.getBoundingClientRect()
    const header = box('header'),
      search = box('input[type=search]'),
      select = box('select'),
      first = box('[data-test=slot]')
    return {
      min,
      bad,
      overflow: document.documentElement.scrollWidth - innerWidth,
      background: getComputedStyle(root).backgroundColor,
      gap: search?.top - header?.bottom,
      first: first?.top,
      align: search?.height === select?.height && search?.top === select?.top,
    }
  })
  assert.deepEqual(stats.bad, [])
  assert.ok(stats.overflow <= 0, JSON.stringify(stats))
  return stats
}
const test = (page, id) => page.locator('[data-test="' + id + '"]:visible')
async function exercise(width, theme, locale) {
  const p = await mount(width, theme, locale, 'airside')
  const t = locale === 'zh' ? cn : en
  const by = (id) => test(p, id)
  const stats = await measure(p)
  if (process.env.PX_CONTEXT_SHOTS && locale === 'zh') {
    await p
      .locator('.px-agent-context')
      .screenshot({ path: resolve(process.env.PX_CONTEXT_SHOTS, width + '-' + theme + '.png') })
  }
  assert.ok(stats.first < 320 && stats.gap >= 0 && stats.gap < 80 && stats.align, JSON.stringify(stats))
  assert.equal(stats.background, theme === 'dark' ? 'rgb(16, 25, 35)' : 'rgb(255, 255, 255)')
  assert.equal(await by('slot').count(), 2)
  const group = data('airside').slots[0]
  assert.equal(
    await p.locator('.ac-group h3').innerText(),
    locale === 'zh' ? group.group_label : labels.en.groups[group.group],
  )
  assert.equal(
    await by('slot').first().locator('strong').innerText(),
    locale === 'zh' ? group.label : labels.en.fields[group.key],
  )
  await by('update').first().hover()
  await measure(p)
  await by('tab-slots').focus()
  await p.keyboard.press('ArrowRight')
  assert.equal(await by('tab-changes').getAttribute('aria-selected'), 'true')
  const picks = p.locator('[data-test=change]:visible input[type=checkbox]')
  assert.equal(await picks.count(), 2)
  assert.ok(await by('confirm').isDisabled())
  await measure(p)
  await picks.first().check()
  await by('edit-item').last().click()
  await by('value').fill('17')
  await by('reason').fill(t.reason)
  await by('tab-slots').click()
  await by('tab-changes').click()
  assert.equal(await by('value').inputValue(), '17')
  await by('submit').click()
  assert.equal(await p.evaluate(() => recorded.length), 0)
  await by('submit').click()
  await by('change')
    .waitFor()
    .catch(async (err) => {
      console.error(
        errors,
        await p.evaluate(() => ({
          actions: recorded.map((r) => r.intent.type),
          display: document.body.innerText,
        })),
      )
      throw err
    })
  assert.equal(await p.evaluate(() => recorded[0].intent.type), 'edit')
  assert.ok(!(await picks.first().isChecked()))
  await picks.first().check()
  await by('confirm').click()
  await by('confirm').click()
  assert.deepEqual(await p.evaluate(() => recorded[1].intent.body.item_uuids), [
    response('ProposeChange').items[0].item_uuid,
  ])
  assert.equal(await p.evaluate(() => state.view.slots[0].value), 120)
  await by('tab-slots').click()
  await by('search').fill(await p.evaluate(() => state.view.slots[0].definition.label))
  assert.equal(await by('slot').count(), 1)
  await by('sources').click()
  await by('close-source').click()
  assert.equal(await p.evaluate(() => document.activeElement.dataset.test), 'sources')
  await by('more').click()
  await by('records').click()
  await by('restore').first().click()
  await p.keyboard.press('Escape')
  await by('tab-slots').click()
  assert.equal(await by('slot').count(), 1)
  await by('search').fill('___')
  await p.getByRole('button', { name: t.reset }).click()
  await p.evaluate(() => {
    state.view.slots[0].locked = true
    state.view.slots[0].definition.label += ' '.repeat(3) + state.view.project.repeat(10)
  })
  assert.equal(await by('unlock').count(), 1)
  assert.equal(await by('update').count(), 1)
  await measure(p)
  await p.evaluate(() => (state.view.readOnly = true))
  assert.equal(await by('update').count(), 0)
  assert.equal(await by('unlock').count(), 0)
  await p.evaluate(() => {
    state.view.readOnly = false
    state.failure = 'AUTHORITY_UNAVAILABLE'
  })
  await p.getByRole('alert').waitFor()
  await measure(p)
  await p.getByRole('button', { name: t.retry, exact: true }).click()
  assert.equal(await p.getByRole('alert').count(), 0)
  await p.evaluate(() => {
    state.view.changes[0].items[1].status = 'conflicted'
  })
  await by('tab-changes').click()
  await p.getByRole('button', { name: t.repropose }).click()
  assert.equal(await by('value').inputValue(), '17')
  await p.evaluate(() => state.view.context.revision++)
  assert.ok(await by('submit').isDisabled())
  await measure(p)
  await p.getByRole('button', { name: t.compare }).click()
  assert.equal(await by('value').inputValue(), '17')
  await p.evaluate(() => (state.view.identity = 'new'))
  assert.equal(await by('editor').count(), 0)
  assert.ok(!/[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-/.test(await p.locator('body').innerText()))
  await p.close()
  console.log(JSON.stringify({ width, theme, locale, ...stats }))
}
async function manualActions(width, theme, locale) {
  const p = await mount(width, theme, locale, 'media')
  const t = locale === 'zh' ? cn : en
  const by = (id) => test(p, id)
  const stats = await measure(p)
  assert.ok(stats.first < 320 && stats.align && stats.gap >= 0 && stats.gap < 80)
  const field = data('media').slots[0]
  assert.equal(
    await by('slot').locator('strong').innerText(),
    locale === 'zh' ? field.label : labels.en.fields[field.key],
  )
  await by('more').click()
  await by('clear').click()
  await by('reason').fill(t.reason)
  await by('submit').click()
  assert.equal(await p.evaluate(() => recorded.length), 0)
  await p.getByRole('button', { name: t.cancel, exact: true }).click()
  await by('lock').click()
  await by('reason').fill(t.manual)
  await by('submit').click()
  await by('submit').click()
  const first = await p.evaluate(() => recorded[0])
  assert.equal(first.intent.operation.action, 'lock')
  assert.notEqual(first.intent.evidenceKey, first.key)
  assert.equal(await p.evaluate(() => state.view.slots[0].locked), false)
  await p.evaluate(() => {
    state.view.slots[0].locked = true
  })
  await by('unlock').click()
  await by('reason').fill(t.manual)
  await by('submit').click()
  await by('submit').click()
  assert.equal(await p.evaluate(() => recorded[1].intent.operation.action), 'unlock')
  await p.evaluate(() => {
    state.view.slots[0].locked = false
    state.view.slots[0].definition.policy.sources = ['attachment']
  })
  assert.equal(await by('update').count(), 0)
  await by('tab-history').click()
  assert.equal(await by('restore').count(), 0)
  await p.evaluate(() => {
    state.view.slots[0].definition.policy.sources = ['manual']
  })
  await by('restore').click()
  await by('reason').fill(t.manual)
  await by('submit').click()
  await by('submit').click()
  const restored = await p.evaluate(() => recorded[2].intent.operation)
  assert.equal(restored.action, 'restore')
  assert.equal(restored.revision_uuid, response('GetRevision').revision_uuid)
  assert.ok(!Object.hasOwn(restored, 'value'))
  await by('tab-slots').click()
  await p.evaluate(() => {
    state.view.slots = []
  })
  assert.ok(await p.getByText(t.empty, { exact: true }).isVisible())
  await measure(p)
  await p.close()
  console.log('media', width, theme, locale, 'actions OK')
}
async function rejectFirst(width, theme, locale, scenario) {
  const recordings = data('revision-zero')
  const entry = recordings[scenario]
  const view = fixture('airside', theme, locale)
  view.view.changes = [recordings.first.response]
  view.view.context.revision = 0
  view.view.revisions = []
  for (const slot of view.view.slots) {
    delete slot.value
    slot.evidence_uuids = []
    slot.state = 'missing'
    slot.version = 1
  }
  // Exercise a mismatched success envelope and idempotent recovery on narrow screens.
  const mismatched = scenario === 'reject_some' && width === 390
  view.decision = {
    ...http.DecideChange.response,
    data: mismatched ? recordings.reject_all.response : entry.response,
  }
  const page = await mount(width, theme, locale, 'airside', view)
  try {
    const by = (id) => test(page, id)
    await by('tab-changes').click()
    const checks = page.locator('[data-test=change]:visible input[type=checkbox]:enabled')
    assert.equal(await checks.count(), 2)
    if (scenario === 'reject_all') await checks.first().check()
    await checks.last().check()
    await by('reject').click()
    assert.equal(await page.evaluate(() => recorded.length), 0)
    await by('reject').click()
    if (mismatched) {
      await by('retry-submit').waitFor()
      assert.equal(await page.evaluate(() => window.state.readBack), undefined)
      assert.deepEqual(await page.evaluate(() => window.state.view.changes), view.view.changes)
      await page.evaluate((receipt) => {
        window.state.decision.data = receipt
      }, entry.response)
      await by('retry-submit').click()
    }
    await page.waitForFunction(() => window.state.readBack !== undefined)
    const result = await page.evaluate(() => ({
      calls: window.recorded,
      receipt: window.state.readBack,
      view: window.state.view,
    }))
    assert.equal(result.calls.length, mismatched ? 2 : 1)
    if (mismatched) assert.deepEqual(result.calls[0], result.calls[1])
    assert.deepEqual(result.calls[0].intent.body, entry.request)
    assert.deepEqual(result.receipt, entry.response)
    assert.deepEqual(result.view.changes, [entry.response.change])
    assert.deepEqual(result.view.slots, view.view.slots)
    assert.deepEqual(result.view.context, view.view.context)
    assert.deepEqual(result.view.revisions, [])
    const t = locale === 'zh' ? cn : en
    if (scenario === 'reject_some') {
      assert.equal(await checks.count(), 1)
      assert.ok(!(await checks.first().isChecked()))
      await checks.first().check()
      assert.ok(await by('confirm').isEnabled())
    } else {
      assert.ok(await page.getByText(t.noChanges, { exact: true }).isVisible())
    }
    await by('tab-history').click()
    assert.ok(await page.getByText(t.noHistory, { exact: true }).isVisible())
    assert.equal(await by('retry-submit').count(), 0)
    await by('tab-slots').click()
    assert.equal(await by('slot').count(), 2)
  } finally {
    await page.close()
  }
}
try {
  for (const width of [1280, 390])
    for (const theme of ['light', 'dark'])
      for (const locale of ['zh', 'en']) {
        await exercise(width, theme, locale)
        await manualActions(width, theme, locale)
        for (const scenario of ['reject_some', 'reject_all'])
          await rejectFirst(width, theme, locale, scenario)
      }
  console.log('revision-zero 16 OK')
  const p = await mount(360, 'dark', 'en', 'media')
  const by = (id) => test(p, id)
  await by('update').click()
  await by('value').fill('0')
  await by('submit').click()
  assert.equal(await p.getByRole('alert').count(), 2)
  await by('reason').fill(en.manual)
  await by('value').fill('45')
  await by('submit').click()
  await p.evaluate(() => (state.reject = 'AUTHORITY_UNAVAILABLE'))
  await by('submit').click()
  await by('retry-submit').waitFor()
  await p.evaluate(() => (state.reject = undefined))
  await by('retry-submit').click()
  await by('slot').waitFor()
  const calls = await p.evaluate(() => recorded)
  assert.equal(calls.length, 2)
  assert.deepEqual(calls[0], calls[1])
  assert.equal(calls[0].intent.type, 'save')
  assert.equal(calls[0].intent.operation.value, 45)
  await by('update').click()
  await by('value').fill('42')
  await p.evaluate(() => {
    state.view.slots = []
  })
  assert.equal(await by('editor').count(), 0)
  assert.equal(await p.evaluate(() => recorded.length), 2)
  await p.evaluate(() => (state.failure = 'FORBIDDEN'))
  assert.equal(await by('slot').count(), 0)
  assert.ok(await p.evaluate(() => state.revoked))
  assert.equal(await p.locator('.px-agent-context header').count(), 0)
  await p.close()
  assert.deepEqual(errors, [])
  console.log('media; retry; revocation OK')
} finally {
  await browser.close()
}
