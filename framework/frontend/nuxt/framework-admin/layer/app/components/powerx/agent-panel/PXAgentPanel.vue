<script setup lang="ts">
import { computed, onMounted, onBeforeUnmount, shallowRef, ref, useId, watch, nextTick } from 'vue'
import {
  openPanelSession,
  panelError,
  type Resolve,
  type PanelHost,
  type Prepared,
  type PanelSession,
  type PanelState,
  type Failure,
} from '@artisan-cloud/plugin-framework-client/agent-panel'
import { display, messages, type Locale, type Theme } from './display'
import PXPanelContent from './PXPanelContent.vue'
const props = defineProps<{
  host: PanelHost
  request: Resolve
  /** Opaque host epoch. Change on principal, binding or installation switch. */
  identity: string
  locale: Locale
  theme?: Theme
}>()
const emit = defineEmits<{
  prepared: [plan: Prepared]
  revoked: []
  failure: [code: Failure['code']]
}>()
const t = computed(() => messages(props.locale))
const uid = useId()
const state = shallowRef<PanelState>()
const active = ref('')
const busy = ref(false)
const problem = ref<Failure['code']>()
const session = shallowRef<PanelSession>()
const nav = ref<HTMLElement>()
const panels = computed(() => state.value?.projection.panels ?? [])
const selected = computed(() => panels.value.find((p) => p.id === active.value))
const selectedView = computed(() => state.value?.views.get(active.value))
const title = computed(() => {
  const name = selectedView.value?.project
  if (panels.value.length === 1) return display(selected.value?.title, t.value)
  if (name && name !== selected.value?.title) return display(name, t.value)
  return t.value.heading
})
function revoked() {
  session.value?.dispose()
  problem.value = 'forbidden'
  emit('revoked')
}
function failed(err: unknown) {
  problem.value = panelError(err)
  if (problem.value === 'forbidden') revoked()
  emit('failure', problem.value)
}
async function reload() {
  if (!session.value || session.value.closed || busy.value) return
  try {
    await session.value.refresh()
  } catch {
    /* Session reports failures. A superseded read is discarded. */
  }
}
let mounted = false
function connect() {
  if (!mounted) return
  session.value?.dispose()
  session.value = undefined
  problem.value = undefined
  active.value = ''
  try {
    session.value = openPanelSession(props.host, props.request, props.identity, {
      loading(v) {
        busy.value = v
      },
      apply(snapshot) {
        state.value = snapshot
        if (!snapshot.projection.panels.some((p) => p.id === active.value))
          active.value = snapshot.projection.default_panel ?? ''
        problem.value = undefined
      },
      clear() {
        state.value = undefined
        busy.value = false
      },
      error: failed,
    })
    void reload()
  } catch (e) {
    failed(e)
  }
}
function navigate(e: KeyboardEvent) {
  const ids = panels.value.map((p) => p.id)
  const current = ids.indexOf(active.value)
  if (!['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(e.key)) return
  e.preventDefault()
  const delta = e.key === 'ArrowLeft' ? -1 : 1
  active.value =
    ids[
      e.key === 'Home'
        ? 0
        : e.key === 'End'
          ? ids.length - 1
          : (current + ids.length + delta) % ids.length
    ]!
  nextTick(() => nav.value?.querySelector<HTMLButtonElement>('[aria-selected=true]')?.focus())
}
watch([() => props.host, () => props.identity, () => JSON.stringify(props.request)], connect, {
  flush: 'sync',
})
onMounted(() => {
  mounted = true
  connect()
})
onBeforeUnmount(() => {
  mounted = false
  session.value?.dispose()
})
defineExpose({ reload })
</script>
<template>
  <section
    class="px-agent-context px-agent-panel"
    :data-theme="theme ?? 'auto'"
    :aria-label="t.heading"
    :aria-busy="busy"
  >
    <header class="ac-heading ap-heading">
      <h2>{{ selected ? title : t.heading }}</h2>
      <span
        v-if="selectedView?.readOnly || selectedView?.archived || selected?.scope === 'run'"
        class="ac-tag"
        >{{ t.readonly }}</span
      >
      <button v-if="!problem" type="button" :disabled="busy" @click="reload" data-test="refresh">
        {{ t.refresh }}
      </button>
    </header>
    <p v-if="problem" role="alert" class="ac-warning" data-test="panel-failed">
      {{ t[problem] }}
      <button
        v-if="problem === 'unavailable' || problem === 'stale_view' || problem === 'conflict'"
        type="button"
        data-test="retry-panel"
        :disabled="busy"
        @click="reload"
      >
        {{ t.refresh }}
      </button>
    </p>
    <p v-if="busy && !state" role="status">{{ t.loading }}</p>
    <template v-if="session && state">
      <p v-if="!panels.length" class="ac-muted" data-test="empty">{{ t.empty }}</p>
      <div
        v-if="panels.length > 1"
        ref="nav"
        role="tablist"
        class="ap-tabs"
        :aria-label="t.panels"
        @keydown="navigate"
      >
        <button
          v-for="(panel, i) in panels"
          :key="panel.id"
          role="tab"
          type="button"
          :id="uid + 't' + i"
          data-test="panel-tab"
          :aria-controls="uid + 'p' + i"
          :aria-selected="active === panel.id"
          :tabindex="active === panel.id ? 0 : -1"
          @click="active = panel.id"
        >
          {{ display(panel.title, t) }}
        </button>
      </div>
      <section
        v-for="(panel, i) in panels"
        :key="JSON.stringify([panel.id, panel.definition_revision, panel.context_uuid])"
        :id="uid + 'p' + i"
        :role="panels.length > 1 ? 'tabpanel' : undefined"
        :aria-labelledby="panels.length > 1 ? uid + 't' + i : undefined"
        v-show="active === panel.id"
        data-test="panel-area"
      >
        <PXPanelContent
          :host="host"
          :session="session"
          :panel="panel"
          :model="state.views.get(panel.id)"
          :view-id="state.projection.view_id"
          :locale="locale"
          :theme="theme"
          :busy="busy || !!problem"
          @prepared="emit('prepared', $event)"
          @reload="reload"
          @revoked="revoked"
        />
      </section>
    </template>
  </section>
</template>
<style src="../agent-context/panel.css"></style>
<style src="./tracking.css"></style>
