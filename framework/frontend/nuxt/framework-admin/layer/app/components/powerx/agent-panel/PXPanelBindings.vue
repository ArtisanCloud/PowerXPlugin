<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import {
  panelError,
  type PanelView,
  type Failure,
} from '@artisan-cloud/plugin-framework-client/agent-panel'
import { messages, display, results, type ResultMap, type Locale } from './display'
import PXPanelResults from './PXPanelResults.vue'
const props = defineProps<{
  viewId: string
  panel: PanelView
  locale: Locale
  results: ResultMap
  busy?: boolean
  canRead: boolean
  canPrepare: boolean
  pendingId?: string
  fault?: { item: string; code: Failure['code'] }
}>()
const emit = defineEmits<{ read: [id: string]; prepare: [id: string] }>()
const t = computed(() => messages(props.locale))
const expanded = ref('')
watch(
  () => [props.viewId, props.panel],
  () => {
    expanded.value = ''
  },
)
const checked = computed(() => {
  try {
    return { replies: results(props.viewId, props.panel, props.results) }
  } catch (error) {
    return { error: panelError(error) }
  }
})
function open(id: string) {
  if (expanded.value === id) {
    expanded.value = ''
    return
  }
  expanded.value = id
  emit('read', id)
}
</script>
<template>
  <p v-if="checked.error" role="alert" class="ac-warning">{{ t[checked.error] }}</p>
  <div
    v-else-if="checked.replies && (panel.data.length || panel.actions.length)"
    class="ap-related"
  >
    <section v-for="d in panel.data" :key="d.id" class="ap-query">
      <button
        type="button"
        data-test="read"
        :disabled="!canRead || busy"
        :aria-expanded="expanded === d.id"
        @click="open(d.id)"
      >
        {{ expanded === d.id ? t.hide : t.expand }} · {{ display(d.title, t) }}
      </button>
      <p v-if="!canRead" class="ac-muted">{{ t.queryOff }}</p>
      <template v-else-if="expanded === d.id">
        <p v-if="fault?.item === d.id" role="alert" class="ac-warning">
          {{ t[fault.code] }}
          <button
            type="button"
            :disabled="busy"
            data-test="retry-query"
            @click="emit('read', d.id)"
          >
            {{ t.retry }}
          </button>
        </p>
        <p v-else-if="pendingId === d.id" role="status">{{ t.loading }}</p>
        <PXPanelResults
          v-else-if="checked.replies.data.has(d.id)"
          :item="d"
          :result="checked.replies.data.get(d.id)!"
          :t="t"
        />
      </template>
    </section>
    <div v-for="a in panel.actions" :key="a.id" class="ap-plan">
      <button
        type="button"
        data-test="prepare"
        :disabled="busy || !canPrepare"
        @click="emit('prepare', a.id)"
      >
        {{ t.review }} · {{ display(a.label, t) }}
      </button>
      <p v-if="!canPrepare" class="ac-muted">{{ t.planOff }}</p>
      <p v-else-if="fault?.item === a.id" class="ac-warning" role="alert">{{ t[fault.code] }}</p>
      <p v-else-if="pendingId === a.id" role="status">{{ t.loading }}</p>
      <p
        v-else-if="checked.replies.plans.has(a.id)"
        role="status"
        data-test="prepared"
        class="ac-note"
      >
        {{ t.prepared }}
      </p>
    </div>
  </div>
</template>
