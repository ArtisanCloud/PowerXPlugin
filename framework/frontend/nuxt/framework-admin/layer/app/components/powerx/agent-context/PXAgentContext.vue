<script setup lang="ts">
import { computed, nextTick, onUnmounted, ref, shallowRef, useId, watch } from 'vue'
import type { AgentContext as AC } from '@artisan-cloud/plugin-framework-client'
import { allowed, messageFor, type Editing, type View, type Intent, type Locale } from './view'
import PXChangeCard from './PXChangeCard.vue'
import PXSlotEditor from './PXSlotEditor.vue'
import PXSlotList from './PXSlotList.vue'
import PXContextEvidence from './PXContextEvidence.vue'
import PXContextHistory from './PXContextHistory.vue'
import zh from './zh.json'
import en from './en.json'

const props = defineProps<{
  view: View
  locale: Locale
  theme?: 'dark' | 'light' | 'auto'
  loading?: boolean
  failure?: AC.Reason
  /** Resolve only after an authoritative receipt/read and replacement of view. */
  perform: (intent: Intent, requestKey: string) => Promise<void>
  readSources: (ids: string[], signal: AbortSignal) => Promise<AC.Evidence[]>
}>()
const emit = defineEmits<{ reload: []; revoked: [] }>()
const t = computed(() => (props.locale === 'zh' ? zh : en))
const uid = useId()
type Tab = 'slots' | 'changes' | 'history'
const active = ref<Tab>('slots')
const busy = ref(false)
const lost = ref(false)
const historyKey = ref('')
const sourceIDs = ref<string[]>([])
const sourceData = ref<AC.Evidence[]>([])
const sourceBusy = ref(false)
const sourceError = ref(false)
const root = ref<HTMLElement>()
const detailHeading = ref<HTMLElement>()
const edit = shallowRef<Editing>()
const tabOfEdit = ref<Tab>()
const pending = shallowRef<{ intent: Intent; key: string }>()
const review = ref(false)
const error = ref<AC.Reason>()
const info = ref<keyof typeof zh>()
const key = computed(() =>
  JSON.stringify([
    props.view.identity,
    props.view.context.tenant_uuid,
    props.view.context.owner,
    props.view.panel?.id,
    props.view.context.context_uuid,
    props.view.context.definition_revision,
  ]),
)
const historyAllowed = computed(() =>
  Object.values(props.view.grants).some((actions) => actions.includes('history')),
)
const tabs = computed<Tab[]>(() =>
  historyAllowed.value ? ['slots', 'changes', 'history'] : ['slots', 'changes'],
)
const editing = computed(() => edit.value && tabOfEdit.value === active.value)
const pendingChanges = computed(() =>
  props.view.changes.filter((c) =>
    c.items.some((i) => ['pending', 'expired', 'conflicted'].includes(i.status)),
  ),
)
const valid = computed(() => {
  const v = props.view,
    id = v.context.context_uuid
  return (
    !!v.identity &&
    v.manifest.contract === 'powerx.agent-context/v1' &&
    (v.panel
      ? v.panel.scope === v.context.owner.scope &&
        v.panel.context_uuid === id &&
        v.panel.definition_revision === v.context.definition_revision &&
        v.slots.every((s) =>
          v.panel?.sections.some((g) =>
            g.fields.some((f) => f.slot_uuid === s.slot_uuid && f.bind === s.definition.key),
          ),
        )
      : v.context.owner.scope === 'object') &&
    v.manifest.definition_revision === v.context.definition_revision &&
    v.slots.every((s) => s.context_uuid === id) &&
    v.changes.every(
      (c) => c.context_uuid === id && c.definition_revision === v.context.definition_revision,
    ) &&
    v.revisions.every((r) => r.context_uuid === id && r.slot.context_uuid === id)
  )
})
const disabled = computed(() => busy.value || !!pending.value || !!props.failure || !!props.loading)
let sourceRequest: AbortController | undefined
let priorFocus: HTMLElement | undefined
let epoch = 0
function focusBack() {
  nextTick(() => {
    if (priorFocus?.isConnected && priorFocus.getClientRects().length) priorFocus.focus()
    else root.value?.querySelector<HTMLElement>('[aria-selected="true"]')?.focus()
  })
}
function closeSources() {
  sourceRequest?.abort()
  sourceIDs.value = []
  sourceData.value = []
  sourceBusy.value = false
  sourceError.value = false
}
function returnFromSources() {
  closeSources()
  focusBack()
}
function reset() {
  epoch++
  busy.value = false
  lost.value = false
  active.value = 'slots'
  historyKey.value = ''
  edit.value = undefined
  pending.value = undefined
  priorFocus = undefined
  review.value = false
  info.value = undefined
  error.value = undefined
  closeSources()
}
watch(key, reset, { flush: 'sync' })
watch(historyAllowed, (ok) => {
  if (!ok && active.value === 'history') active.value = 'slots'
})
watch(
  () => props.failure,
  (reason) => {
    if (reason && ['FORBIDDEN', 'UNAUTHENTICATED', 'NOT_FOUND'].includes(reason)) revoke()
  },
  { immediate: true },
)
watch(() => props.view.grants, closeSources, { deep: true })
watch(
  () => {
    const draft = edit.value
    if (!draft) return true
    const field = draft.slot.definition.key
    return (
      props.view.slots.some((s) => s.slot_uuid === draft.slot.slot_uuid) &&
      allowed(props.view, field, draft.action) &&
      (!draft.item || allowed(props.view, field, draft.repropose ? 'propose' : 'edit')) &&
      (!draft.revision || allowed(props.view, field, 'history'))
    )
  },
  (visible) => {
    if (!visible) cancel()
  },
)
onUnmounted(reset)
function revoke() {
  reset()
  lost.value = true
  emit('revoked')
}
function tab(next: Tab) {
  if (!tabs.value.includes(next)) return
  closeSources()
  active.value = next
  historyKey.value = ''
  info.value = undefined
}
function nav(e: KeyboardEvent) {
  if (!['ArrowUp', 'ArrowDown', 'ArrowRight', 'ArrowLeft', 'Home', 'End'].includes(e.key)) return
  e.preventDefault()
  const list = tabs.value
  const index = list.indexOf(active.value)
  const direction = e.key === 'ArrowUp' || e.key === 'ArrowLeft' ? -1 : 1
  const to =
    e.key === 'Home'
      ? 0
      : e.key === 'End'
        ? list.length - 1
        : (index + direction + list.length) % list.length
  tab(list[to]!)
  nextTick(() => root.value?.querySelector<HTMLElement>('[aria-selected="true"]')?.focus())
}
function start(value: Editing) {
  if (edit.value) {
    active.value = tabOfEdit.value!
    info.value = 'savePending'
    return
  }
  priorFocus = document.activeElement as HTMLElement
  tabOfEdit.value = active.value
  edit.value = value
  review.value = false
  info.value = undefined
  error.value = undefined
}
function cancel() {
  edit.value = undefined
  error.value = undefined
  review.value = false
  info.value = undefined
  focusBack()
}
async function sources(ids: string[]) {
  if (!sourceIDs.value.length) priorFocus = document.activeElement as HTMLElement
  closeSources()
  sourceIDs.value = [...ids]
  sourceBusy.value = true
  const controller = new AbortController()
  sourceRequest = controller
  nextTick(() => detailHeading.value?.focus())
  try {
    const entries = await props.readSources([...ids], controller.signal)
    if (controller.signal.aborted) return
    if (
      entries.some(
        (e) => e.context_uuid !== props.view.context.context_uuid || !ids.includes(e.evidence_uuid),
      )
    )
      throw new Error('NOT_FOUND')
    sourceData.value = entries
  } catch (err) {
    if (controller.signal.aborted) return
    sourceError.value = true
  } finally {
    if (!controller.signal.aborted) sourceBusy.value = false
  }
}
async function submit(intent: Intent, requestKey?: string) {
  if (
    busy.value ||
    props.failure ||
    props.loading ||
    lost.value ||
    (pending.value && !requestKey) ||
    !valid.value ||
    props.view.readOnly ||
    props.view.archived
  )
    return
  const token = requestKey ?? crypto.randomUUID()
  const current = epoch
  busy.value = true
  info.value = undefined
  error.value = undefined
  try {
    await props.perform(intent, token)
    if (epoch !== current) return
    pending.value = undefined
    if (intent.type !== 'decide') {
      edit.value = undefined
      focusBack()
    }
    info.value =
      intent.type === 'propose'
        ? 'pendingDone'
        : intent.type === 'edit'
          ? 'savedEdit'
          : intent.type === 'decide' && intent.body.action === 'reject'
            ? 'discarded'
            : 'done'
    if (intent.type === 'propose') active.value = 'changes'
  } catch (err) {
    if (epoch !== current) return
    const reason = (err as { reason?: AC.Reason })?.reason
    if (reason && ['FORBIDDEN', 'UNAUTHENTICATED', 'NOT_FOUND'].includes(reason)) {
      revoke()
      return
    }
    if (!reason || reason === 'AUTHORITY_UNAVAILABLE') {
      pending.value = { intent, key: token }
      error.value = 'AUTHORITY_UNAVAILABLE'
    } else {
      pending.value = undefined
      error.value = reason
      if (reason === 'REVIEW_REQUIRED') review.value = true
    }
  } finally {
    if (epoch === current) busy.value = false
  }
}
</script>

<template>
  <section
    ref="root"
    class="px-agent-context"
    :data-theme="theme ?? 'auto'"
    :aria-label="lost ? t.slots : view.project"
  >
    <header v-if="!lost && !view.panel" class="ac-heading">
      <h2>{{ view.project }}</h2>
      <span v-if="view.readOnly || view.archived" class="ac-tag">{{
        view.archived ? t.archived : t.readonly
      }}</span>
    </header>
    <p v-if="lost" role="alert" class="ac-warning">{{ t.lost }}</p>
    <div v-else-if="!valid" role="alert" class="ac-warning">
      {{ t.invalidDefinition }} <button type="button" @click="emit('reload')">{{ t.retry }}</button>
    </div>
    <div v-else :key="key" class="ac-layout">
      <div role="tablist" class="ac-tabs" :aria-label="view.project" @keydown="nav">
        <button
          v-for="name in tabs"
          :id="uid + name"
          :key="name"
          type="button"
          role="tab"
          :aria-controls="uid + name + '-panel'"
          :aria-selected="active === name"
          :tabindex="active === name ? 0 : -1"
          :data-test="'tab-' + name"
          @click="tab(name)"
        >
          {{ view.panel && name === 'slots' ? t.conditions : t[name]
          }}<span v-if="name === 'changes' && pendingChanges.length" class="ac-count">{{
            pendingChanges.length
          }}</span>
        </button>
      </div>
      <div class="ac-content">
        <p v-if="loading" role="status">{{ t.loading }}</p>
        <div v-if="failure || error" role="alert" class="ac-warning">
          {{ messageFor({ reason: failure || error }, t) }}
          <button
            v-if="pending && !failure && !view.readOnly && !view.archived"
            type="button"
            :disabled="busy || loading"
            data-test="retry-submit"
            @click="submit(pending.intent, pending.key)"
          >
            {{ t.retryWrite }}
          </button>
          <button
            v-else-if="
              failure ||
              (error &&
                [
                  'VERSION_CONFLICT',
                  'DEFINITION_CHANGED',
                  'IMPACT_CHANGED',
                  'CHANGE_EXPIRED',
                  'EVIDENCE_STALE',
                  'SLOT_LOCKED',
                ].includes(error))
            "
            type="button"
            :disabled="busy"
            @click="emit('reload')"
          >
            {{ t.retry }}
          </button>
        </div>
        <p v-if="info" role="status" class="ac-note">{{ t[info] }}</p>
        <section v-if="sourceIDs.length" @keydown.esc.stop.prevent="returnFromSources">
          <div class="ac-heading">
            <h3 ref="detailHeading" tabindex="-1">{{ t.sources }}</h3>
            <button type="button" data-test="close-source" @click="returnFromSources">
              {{ t.back }}
            </button>
          </div>
          <p v-if="sourceBusy" role="status">{{ t.loadingSource }}</p>
          <p v-else-if="sourceError" role="alert">
            {{ t.noSource }}
            <button type="button" @click="sources(sourceIDs)">{{ t.retry }}</button>
          </p>
          <PXContextEvidence
            v-else
            :records="sourceData"
            :display="view.display"
            :t="t"
            :locale="locale"
          />
        </section>
        <PXSlotEditor
          v-if="edit"
          v-show="editing && !sourceIDs.length"
          :edit="edit"
          :view="view"
          :t="t"
          :busy="disabled"
          :review="review"
          @submit="submit"
          @cancel="cancel"
          @compare="error = undefined"
        />
        <div
          v-for="name in tabs"
          :id="uid + name + '-panel'"
          :key="name"
          :aria-labelledby="uid + name"
          role="tabpanel"
          v-show="
            active === name && !editing && !sourceIDs.length && !(loading && !view.slots.length)
          "
        >
          <template v-if="name === 'slots'">
            <PXSlotList
              :view="view"
              :t="t"
              :busy="disabled"
              @edit="start"
              @sources="sources"
              @history="
                (field) => {
                  tab('history')
                  historyKey = field
                }
              "
            />
            <slot name="related" :disabled="disabled" />
          </template>
          <template v-else-if="name === 'changes'">
            <p v-if="!pendingChanges.length" class="ac-muted">{{ t.noChanges }}</p>
            <PXChangeCard
              v-for="c in pendingChanges"
              :key="c.change_uuid"
              :view="view"
              :change="c"
              :t="t"
              :busy="disabled"
              @submit="submit"
              @edit="start"
              @sources="sources"
            />
          </template>
          <template v-else>
            <button v-if="historyKey" type="button" @click="historyKey = ''">
              {{ t.returnAll }}
            </button>
            <PXContextHistory
              :view="view"
              :field="historyKey"
              :locale="locale"
              :busy="disabled"
              :t="t"
              @edit="start"
              @sources="sources"
            />
          </template>
        </div>
      </div>
    </div>
  </section>
</template>

<style src="./panel.css"></style>
