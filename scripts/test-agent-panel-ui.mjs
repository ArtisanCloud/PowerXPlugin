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
const root = resolve(
  'framework/frontend/nuxt/framework-admin/layer/app/components/powerx/agent-panel',
)
const load = (p) => JSON.parse(fs.readFileSync(p, 'utf8'))
import {
  sample,
  model,
  projection,
  resolve as request,
  id,
} from './testing/agent-panel-samples.mjs'
const words = load('scripts/testing/agent-panel-locales.json')
const admin = load('scripts/testing/agent-context-locales.json')
const panelLabels = { zh: load(root + '/zh.json'), en: load(root + '/en.json') }
assert.deepEqual(Object.keys(panelLabels.zh).sort(), Object.keys(panelLabels.en).sort())
const script = await build({
  stdin: {
    contents: `
 import {createApp,h,ref} from 'vue'
 import {createPanelHost,createStandalonePanelHost,PanelError} from '@artisan-cloud/plugin-framework-client/agent-panel'
 import {ContextError} from '@artisan-cloud/plugin-framework-client'
 import Panel from './PXAgentPanel.vue'
 import Compact from './PXPanelRenderer.vue'
 import Preview from './PXPanelPreview.vue'
 const d=window.fixture
 const calls=window.calls=[]
 let life,notify
 const copy=structuredClone
 const host=(d.mode==='hosted'?createPanelHost:createStandalonePanelHost)({
 async resolve(req){
  calls.push({op:'resolve',req})
  if(d.crash){d.crash=false;throw new PanelError('unavailable')}
  if(d.forbidden)throw new PanelError('forbidden')
  return copy(d.projection)
 },
 async readContext(viewId,key){
  calls.push({op:'context',key})
  return copy(d.models[key])
 },
 async read(i){
  calls.push({op:'read',i})
  if(d.queryError){d.queryError=false;throw new PanelError('unavailable')}
  return {...d.rows,view_id:i.view_id,panel_id:i.panel_id,item_id:i.item_id}
 },
 async prepare(i){
  calls.push({op:'prepare',i})
  if(d.missing){d.missing=false;throw new PanelError('incomplete_input')}
  return {...d.plan,view_id:i.view_id,panel_id:i.panel_id,item_id:i.item_id}
 },
 ...(d.readOnly?{}:{
 async perform(viewId,k,b,key){
  calls.push({op:'write',b:copy(b),key})
  const m=d.models[k]
  if(d.offline){d.offline=false;throw new ContextError('AUTHORITY_UNAVAILABLE')}
  if(d.conflict){d.conflict=false;m.context.revision++;m.slots[0].version++;m.slots[0].value=19;throw new ContextError('VERSION_CONFLICT')}
  const s=m.slots.find(x=>x.definition.key===b.operation.slot_key)
  if(!s||b.expected_revision!==m.context.revision||b.operation.expected_version!==s.version||b.evidenceKey===key)throw new Error('INVALID_REQUEST')
  s.version++;s.value=b.operation.value
  m.context.revision++
  return {context_uuid:m.context.context_uuid,revision:m.context.revision,receipt_uuid:crypto.randomUUID(),revision_uuids:[crypto.randomUUID()]}
 }
 }),
 subscribe(viewId,cb,events){life=events;notify=cb;return ()=>{calls.push({op:'cancel'})}}
 })
 window.control={
 invalidate:()=>notify(),revoke:()=>life.revoked(),disconnect:()=>life.disconnected(),
 change:()=>{d.projection.view_id=crypto.randomUUID();notify()},
 }
 const root=ref(d.identity)
 window.control.replace=()=>{root.value=crypto.randomUUID();for(const m of Object.values(d.models))m.identity=root.value}
 const app=createApp({render(){
 const props={locale:d.locale,theme:d.theme}
 if(d.compact)return h(Compact,{...props,...d.compact,onRead:k=>calls.push({op:'read',k}),onPrepare:k=>calls.push({op:'prepare',k})})
 if(d.preview)return h(Preview,{...props,...d.preview})
 return h(Panel,{...props,request:d.request,identity:root.value,host,onPrepared:r=>calls.push({op:'review',ref:r}),onRevoked:()=>calls.push({op:'revoked'})})
 }})
 app.mount('#app')
 window.dispose=()=>app.unmount()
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
    '@artisan-cloud/plugin-framework-client/agent-panel': resolve(
      'framework/frontend/nuxt/framework-client/agent-panel/index.ts',
    ),
    '@artisan-cloud/plugin-framework-client': resolve(
      'framework/frontend/nuxt/framework-client/index.ts',
    ),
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
const css =
  fontCSS +
  '\n' +
  fs.readFileSync(root + '/../agent-context/panel.css', 'utf8') +
  '\n' +
  fs.readFileSync(root + '/tracking.css', 'utf8')

function fixture(domain, theme, locale, mode = 'hosted') {
  const media = domain === 'media',
    t = words[locale]
  const v = structuredClone(projection)
  const main = v.panels[0],
    n = sample(domain).panels[0],
    lang = locale === 'zh' ? 'zh-CN' : 'en'
  main.title = n.title[lang]
  const g = main.sections[0]
  g.title = n.sections[0].title[lang]
  if (media) {
    Object.assign(main, {
      scope: n.scope,
      id: n.id,
      definition_revision: n.source.definition_revision,
    })
    Object.assign(g, {
      layout: n.sections[0].layout,
      id: n.sections[0].id,
      collapsible: false,
      fields: [{ ...n.sections[0].fields[0], read_only: false, slot_uuid: id(91) }],
    })
    // Synthetic card list from an authorized read-only capability.
    main.data[0].widget = 'card_list'
    main.actions = []
  } else {
    main.actions[0].label = n.actions[0].label[lang]
  }
  main.data[0].title = t.summary
  main.data[0].columns[0].title = t.items
  v.default_panel = main.id
  const m = model(main, media)
  m.project = t.project
  for (const s of m.slots) s.definition.label = t.fields[s.definition.key]
  m.display = {
    units: admin[locale].units,
    options: {
      state: Object.fromEntries(
        (m.slots[1]?.definition.options ?? []).map((x, i) => [x, t.option[i]]),
      ),
    },
  }
  const rows = sample('rows')
  rows.rows[0].name = t.entry
  rows.more = true
  const result = {
    mode,
    locale,
    theme,
    request: { ...request, locale: lang },
    identity: m.identity,
    projection: v,
    models: { [main.id]: m },
    rows,
    plan: sample('prepared'),
  }
  return result
}
function variant(theme, locale) {
  const d = fixture('commerce', theme, locale, 'standalone')
  const p = d.projection.panels[0],
    g = p.sections[0],
    m = d.models[p.id]
  d.projection.mode = 'auto'
  const t = words[locale]
  g.layout = 'form'
  g.fields[0].widget = 'auto'
  g.fields[1].widget = 'radio'
  g.fields[1].read_only = false
  m.slots[1].locked = false
  m.grants[g.fields[1].bind] = [...m.grants[g.fields[0].bind]]
  for (const [key, type, widget] of [
    ['in_stock', 'boolean', 'auto'],
    ['note', 'string', 'text'],
    ['full', 'string', 'textarea'],
  ]) {
    const i = g.fields.length,
      slot_uuid = id(301 + i)
    const def = { ...m.slots[0].definition, key, type, label: t.fields[key] }
    delete def.minimum
    delete def.maximum
    g.fields.push({ bind: key, slot_uuid, widget, read_only: false })
    m.slots.push({
      ...m.slots[0],
      slot_uuid,
      definition: def,
      value: type === 'boolean' ? true : t.entry,
    })
    m.manifest.slots.push(def)
    m.grants[key] = [...m.grants[g.fields[0].bind]]
  }
  p.data = []
  p.actions = []
  return d
}
function multi(theme, locale) {
  const src = fixture('commerce', theme, locale)
  const extra = fixture('media', theme, locale)
  const p = extra.projection.panels[0]
  p.context_uuid = id(97)
  const v = extra.models[p.id]
  v.context.context_uuid = p.context_uuid
  v.slots[0].context_uuid = p.context_uuid
  Object.assign(src.models, extra.models)
  src.projection.panels.push(p)
  return src
}

const browser = await chromium.launch()
const errors = []
async function mount(width, theme, locale, domain, input = fixture(domain, theme, locale)) {
  const page = await browser.newPage({
    viewport: { width, height: 820 },
    colorScheme: theme === 'dark' ? 'light' : 'dark',
  })
  page.setDefaultTimeout(4200)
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
      if (
        el.type === 'radio' ||
        !el.getClientRects().length ||
        el.tagName === 'OPTION' ||
        el.type === 'checkbox'
      )
        continue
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
      gap: (box('.ap-tabs') ?? box('.ac-layout'))?.top - header?.bottom,
      mainGap: first?.top - header?.bottom,
      first: first?.top,
      align: search?.height === select?.height && search?.top === select?.top,
    }
  })
  assert.deepEqual(stats.bad, [])
  assert.ok(stats.overflow <= 0, JSON.stringify(stats))
  return stats
}
const test = (page, id) => page.locator('[data-test="' + id + '"]:visible')

const counts = async (p) => p.evaluate(() => window.calls.map((c) => c.op))
const $ = test
const minRatios = [],
  gaps = [],
  mainGaps = []
async function assess(page, first = false) {
  const out = await measure(page)
  minRatios.push(out.min)
  if (first) {
    assert.ok(out.first < 480 && out.gap <= 24 && out.gap >= 0, JSON.stringify(out))
    gaps.push(out.gap)
    mainGaps.push(out.mainGap)
  }
  assert.doesNotMatch(
    await page.locator('#app').innerText(),
    /[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}/i,
  )
  if (errors.length) throw Error(errors.join('\n'))
  return out
}
async function finish(page) {
  await page.evaluate(() => window.dispose())
  await page.close()
  assert.deepEqual(errors, [])
}
async function update(page, locale) {
  await $(page, 'update').first().click()
  await $(page, 'value').fill('12')
  await $(page, 'reason').fill(words[locale].reason)
  await $(page, 'submit').click()
  await $(page, 'submit').click()
}
async function exercise(width, theme, locale, domain, mode) {
  const d = fixture(domain, theme, locale, mode)
  d.offline = domain === 'commerce'
  const p = await mount(width, theme, locale, domain, d)
  const t = panelLabels[locale]
  await $(p, 'slot').first().waitFor()
  assert.deepEqual(await counts(p), ['resolve', 'context'])
  assert.equal(await $(p, 'slot').count(), domain === 'commerce' ? 2 : 1)
  assert.equal(await $(p, 'update').count(), 1)
  assert.equal(await p.getByText(words[locale].fields.in_stock, { exact: true }).count(), 0)
  const a = await assess(p, true)
  assert.equal(
    await p.locator('.px-agent-panel').evaluate((e) => getComputedStyle(e).colorScheme),
    theme,
  )
  await $(p, 'refresh').hover()
  await assess(p)
  await $(p, 'refresh').focus()
  await p.keyboard.press('Tab')
  await assess(p)
  if (process.env.PX_PANEL_SHOTS && mode === 'hosted') {
    await p.screenshot({
      path: resolve(process.env.PX_PANEL_SHOTS, [domain, width, theme, locale].join('-') + '.png'),
    })
  }
  if (domain === 'commerce') {
    await $(p, 'collapse').click()
    assert.equal(await $(p, 'slot').count(), 0)
    await $(p, 'collapse').press('Enter')
    await $(p, 'slot').first().waitFor()
  }
  await $(p, 'read').click()
  await p
    .locator(domain === 'commerce' ? 'tbody td' : '.ap-cards dd')
    .getByText(words[locale].entry)
    .or(p.getByText(words[locale].entry, { exact: true }))
    .first()
    .waitFor()
  assert.ok(await p.getByText(t.more, { exact: true }).isVisible())
  await assess(p)
  await $(p, 'read').click()
  if (domain === 'commerce') {
    await $(p, 'prepare').click()
    await $(p, 'prepared').waitFor()
    assert.equal((await counts(p)).filter((x) => x === 'review').length, 1)
    assert.deepEqual(
      await p.evaluate(() => window.calls.find((x) => x.op === 'prepare').i),
      sample('prepare'),
    )
  }
  await update(p, locale)
  if (domain === 'commerce') {
    await $(p, 'retry-submit').waitFor()
    await assess(p)
    await $(p, 'retry-submit').click()
  }
  await $(p, 'slot').first().waitFor()
  assert.match(await $(p, 'slot').first().innerText(), /12/)
  const log = await p.evaluate(() => window.calls)
  const writes = log.filter((c) => c.op === 'write')
  assert.equal(writes.length, d.offline ? 2 : 1)
  assert.deepEqual(writes[0], writes.at(-1))
  assert.notEqual(writes[0].key, writes[0].b.evidenceKey)
  assert.equal(log.filter((c) => c.op === 'resolve').length, 2)
  assert.equal(log.filter((c) => c.op === 'context').length, 2)
  assert.equal(log.filter((c) => c.op === 'read').length, 1)
  assert.equal(log.filter((c) => c.op === 'prepare').length, domain === 'commerce' ? 1 : 0)
  await p.evaluate(() => window.control.revoke())
  await $(p, 'panel-failed').waitFor()
  assert.equal(await $(p, 'slot').count(), 0)
  assert.equal(await $(p, 'retry-submit').count(), 0)
  assert.equal(await $(p, 'panel-failed').innerText(), t.forbidden)
  await assess(p)
  await finish(p)
  console.log('ok', mode, domain, locale, theme, width, a.min.toFixed(2), a.gap, a.mainGap)
}

async function extras(width, theme, locale) {
  const d = multi(theme, locale)
  const t = panelLabels[locale]
  d.conflict = true
  const p = await mount(width, theme, locale, 'commerce', d)
  await $(p, 'slot').first().waitFor()
  await assess(p, true)
  const tabs = $(p, 'panel-tab')
  await $(p, 'update').click()
  await $(p, 'value').fill('15')
  await $(p, 'reason').fill(words[locale].reason)
  await tabs.nth(0).press('ArrowRight')
  assert.equal(await tabs.nth(1).getAttribute('aria-selected'), 'true')
  await assess(p)
  await tabs.nth(1).press('Home')
  assert.equal(await $(p, 'value').inputValue(), '15')
  assert.deepEqual(await counts(p), ['resolve', 'context', 'context'])
  await $(p, 'submit').click()
  await $(p, 'submit').click()
  await p.getByRole('alert').first().waitFor()
  assert.equal(await $(p, 'value').inputValue(), '15')
  assert.ok(await $(p, 'submit').isDisabled())
  assert.match(await $(p, 'editor').innerText(), /19/)
  await assess(p)
  await p.evaluate(() => window.control.change())
  await p.waitForFunction(() => window.calls.filter((c) => c.op === 'context').length === 6)
  assert.equal(await $(p, 'value').inputValue(), '15')
  await p.evaluate(() => window.control.replace())
  await $(p, 'slot').first().waitFor()
  assert.equal(await $(p, 'editor').count(), 0)
  await $(p, 'update').click()
  await $(p, 'value').fill('23')
  await p.evaluate(() => window.control.disconnect())
  await $(p, 'retry-panel').waitFor()
  assert.ok(await $(p, 'value').isDisabled())
  await $(p, 'retry-panel').click()
  await $(p, 'retry-panel').waitFor({ state: 'hidden' })
  assert.equal(await $(p, 'value').inputValue(), '23')
  assert.equal(await $(p, 'value').isDisabled(), false)
  await $(p, 'value').press('Escape')
  await $(p, 'slot').first().waitFor()
  assert.equal(await $(p, 'panel-failed').count(), 0)
  await finish(p)
  const u = variant(theme, locale)
  const x = await mount(width, theme, locale, 'commerce', u)
  await $(x, 'slot').first().waitFor()
  assert.equal(await $(x, 'slot').count(), 5)
  await assess(x, true)
  for (const [i, selector] of [
    'input[type=number]',
    'input[type=radio]',
    'button[role=switch]',
    'input[type=text]',
    'textarea',
  ].entries()) {
    await $(x, 'update').nth(i).click()
    const control = x.locator(selector + '[data-test=value]:visible').first()
    await control.waitFor()
    if (i === 2) {
      await control.press('Space')
      assert.equal(await control.getAttribute('aria-checked'), 'false')
    }
    if (i === 1) {
      await control.check()
      assert.ok(await control.isChecked())
    }
    if (i === 0) {
      await control.fill('72')
      await $(x, 'submit').click()
      await x.getByRole('alert').first().waitFor()
    }
    await assess(x)
    await control.press('Escape')
    await $(x, 'slot').first().waitFor()
  }
  assert.deepEqual(await counts(x), ['resolve', 'context'])
  await finish(x)
  const input = fixture('commerce', theme, locale)
  Object.assign(input, { readOnly: true, queryError: true, crash: true, missing: true })
  input.rows.rows = []
  const f = await mount(width, theme, locale, 'commerce', input)
  await $(f, 'retry-panel').click()
  await $(f, 'slot').first().waitFor()
  assert.equal(await $(f, 'update').count(), 0)
  assert.equal(await $(f, 'panel-failed').count(), 0)
  await $(f, 'read').click()
  await $(f, 'retry-query').click()
  await f.getByText(t.dataEmpty, { exact: true }).waitFor()
  await $(f, 'prepare').click()
  await f.getByText(t.incomplete_input, { exact: true }).waitFor()
  await assess(f)
  await f.evaluate(() => {
    window.fixture.projection.panels = []
    window.fixture.projection.mode = 'empty'
    delete window.fixture.projection.default_panel
    window.control.invalidate()
  })
  await $(f, 'empty').waitFor()
  assert.equal(await $(f, 'slot').count(), 0)
  await finish(f)
  const c = fixture('commerce', theme, locale)
  const panel = c.projection.panels[0],
    v = c.models[panel.id]
  c.compact = {
    viewId: c.projection.view_id,
    panel,
    readonly: true,
    fields: Object.fromEntries(
      v.slots.map((s) => [
        s.definition.key,
        {
          slot_uuid: s.slot_uuid,
          label: s.definition.label,
          value: s.value,
          locked: s.locked,
          revision: 1,
          definition_revision: panel.definition_revision,
          context_uuid: panel.context_uuid,
        },
      ]),
    ),
    busy: false,
    results: {},
  }
  const y = await mount(width, theme, locale, 'commerce', c)
  await $(y, 'read').click()
  await $(y, 'prepare').click()
  assert.deepEqual(await counts(y), ['read', 'prepare'])
  await assess(y)
  await finish(y)
  delete c.compact
  c.preview = {
    projection: c.projection,
    labels: Object.fromEntries(v.slots.map((s) => [s.slot_uuid, s.definition.label])),
  }
  const z = await mount(width, theme, locale, 'commerce', c)
  await z.getByText(t.preview, { exact: true }).waitFor()
  await assess(z)
  assert.equal(await z.locator('button').count(), 0)
  assert.deepEqual(await counts(z), [])
  await finish(z)
  console.log('extras ok', width, theme, locale)
}
async function exchange(width, theme, locale) {
  for (const domain of ['commerce', 'media', 'auto']) {
    const raw = load(process.env.PX_PANEL_EXCHANGE + '/' + domain + '.json')
    const main = raw.projection.panels[0],
      v = raw.view
    const m = {
      ...v,
      identity: id(33),
      project: main.title,
      display: admin[locale],
      manifest: {
        contract: 'powerx.agent-context/v1',
        allow_dynamic: raw.allowDynamic,
        definition_revision: v.context.definition_revision,
        slots: v.slots.filter((s) => s.origin === 'skill').map((s) => s.definition),
      },
    }
    const data = {
      mode: 'standalone',
      theme,
      locale,
      request: raw.resolve,
      identity: m.identity,
      projection: raw.projection,
      models: { [main.id]: m },
      rows: sample('rows'),
      plan: sample('prepared'),
    }
    const p = await mount(width, theme, locale, domain, data)
    await $(p, 'slot').first().waitFor()
    assert.equal(await $(p, 'slot').count(), v.slots.length)
    assert.deepEqual(await counts(p), ['resolve', 'context'])
    await assess(p, true)
    if (domain === 'media') {
      await update(p, locale)
      await $(p, 'slot').first().waitFor()
      assert.match(await $(p, 'slot').first().innerText(), /12/)
    }
    if (domain === 'auto') {
      await $(p, 'set').click()
      await p.getByRole('switch').waitFor()
    }
    await finish(p)
    console.log('Go -> Vue', width, domain, v.slots.length)
  }
}
try {
  if (process.env.PX_PANEL_EXCHANGE) {
    await exchange(1440, 'light', 'zh')
    await exchange(375, 'dark', 'zh')
  }
  for (const [width, theme, locale] of [
    [1440, 'light', 'zh'],
    [375, 'dark', 'en'],
    [360, 'light', 'zh'],
    [1440, 'dark', 'en'],
    [375, 'light', 'en'],
    [1440, 'dark', 'zh'],
  ]) {
    for (const mode of ['hosted', 'standalone'])
      for (const domain of ['commerce', 'media']) await exercise(width, theme, locale, domain, mode)
    await extras(width, theme, locale)
  }
  console.log(
    'panel browser',
    browser.version(),
    'min contrast',
    Math.min(...minRatios),
    'gap',
    Math.min(...gaps),
    Math.max(...gaps),
    'first slot gap',
    Math.min(...mainGaps),
    Math.max(...mainGaps),
  )
} finally {
  await browser.close()
}
