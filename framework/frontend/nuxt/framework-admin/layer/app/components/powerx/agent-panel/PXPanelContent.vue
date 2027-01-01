<script setup lang="ts">
import { computed, ref, shallowRef, watch } from 'vue'
import type { ContextIntent } from '@artisan-cloud/plugin-framework-client'
import {
  panelError,
  widgetFor,
  type PanelHost,
  type PanelSession,
  type ContextView,
  type PanelView,
  type Failure,
  type Rows,
  type Prepared,
} from '@artisan-cloud/plugin-framework-client/agent-panel'
import PXAgentContext from '../agent-context/PXAgentContext.vue'
import type { View } from '../agent-context/view'
import PXPanelBindings from './PXPanelBindings.vue'
import { messages, type Locale, type Theme, type ResultMap } from './display'
const props = defineProps<{
  host: PanelHost
  session: PanelSession
  viewId: string
  panel: PanelView
  model?: ContextView
  locale: Locale
  theme?: Theme
  busy: boolean
}>()
const emit = defineEmits<{ reload: []; revoked: []; prepared: [plan: Prepared] }>()
const t = computed(() => messages(props.locale))
const view = computed<View | undefined>(() => {
  const m = props.model
  if (!m) return
  const fields = new Map(m.slots.map((s) => [s.slot_uuid, s.definition]))
  const sections = props.panel.sections.map((g) => ({
    ...g,
    fields: g.fields.map((f) => ({ ...f, widget: widgetFor(fields.get(f.slot_uuid)!, f.widget) })),
  }))
  return { ...m, panel: { ...props.panel, sections } }
})
const responses = shallowRef<ResultMap>({})
const fault = shallowRef<{ item: string; code: Failure['code'] }>()
const pending = ref('')
let generation = 0
watch(
  () => [props.viewId, props.panel],
  () => {
    generation++
    responses.value = {}
    pending.value = ''
    fault.value = undefined
  },
  { flush: 'sync' },
)
const bindings = computed(() => ({
  viewId: props.viewId,
  panel: props.panel,
  results: responses.value,
  fault: fault.value,
  locale: props.locale,
  pendingId: pending.value,
  canRead: props.host.hasQuery,
  canPrepare: props.host.hasPrepare,
}))
async function perform(intent: ContextIntent, key: string) {
  await props.session.perform(props.panel.id, intent, key)
}
function sources(ids: string[], signal: AbortSignal) {
  return props.session.readSources(props.panel.id, ids, signal)
}
async function invoke(kind: 'read' | 'prepare', item: string) {
  if (pending.value || props.busy) return
  const epoch = generation
  pending.value = item
  fault.value = undefined
  const remaining = { ...responses.value }
  delete remaining[item]
  responses.value = remaining
  try {
    const result: Rows | Prepared = await props.session[kind](props.panel.id, item)
    if (epoch !== generation || props.session.closed) return
    responses.value = { ...responses.value, [item]: result }
    if ('plan_uuid' in result) emit('prepared', result)
  } catch (err) {
    if (epoch === generation) fault.value = { item, code: panelError(err) }
  } finally {
    if (epoch === generation) pending.value = ''
  }
}
</script>
<template>
  <PXAgentContext
    v-if="view"
    :view="view"
    :locale="locale"
    :theme="theme"
    :loading="busy"
    :perform="perform"
    :read-sources="sources"
    @reload="emit('reload')"
    @revoked="emit('revoked')"
  >
    <template #related="{ disabled }">
      <PXPanelBindings
        v-bind="bindings"
        :busy="!!pending || disabled"
        @read="invoke('read', $event)"
        @prepare="invoke('prepare', $event)"
      />
    </template>
  </PXAgentContext>
  <PXPanelBindings
    v-else-if="!panel.sections.length"
    v-bind="bindings"
    :busy="!!pending || busy"
    @read="invoke('read', $event)"
    @prepare="invoke('prepare', $event)"
  />
  <p v-else class="ac-warning" role="alert">{{ t.invalid_panel }}</p>
</template>
