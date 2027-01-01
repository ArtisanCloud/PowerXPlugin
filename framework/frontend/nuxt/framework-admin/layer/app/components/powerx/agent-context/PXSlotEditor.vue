<script setup lang="ts">
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import type { AgentContext as AC } from '@artisan-cloud/plugin-framework-client'
import {
  allowed,
  formatValue,
  type View,
  type Editing,
  type Messages,
  type Intent,
  type OperationDraft,
} from './view'

const props = defineProps<{
  edit: Editing
  view: View
  t: Messages
  busy: boolean
  review: boolean
}>()
const emit = defineEmits<{ cancel: []; submit: [intent: Intent]; compare: [] }>()
const { slot, action, item, change, revision, repropose } = props.edit
const d = slot.definition
const widget = computed(
  () =>
    props.view.panel?.sections.flatMap((g) => g.fields).find((f) => f.slot_uuid === slot.slot_uuid)
      ?.widget,
)
function optionLabel(option: string) {
  const labels = props.view.display.options?.[d.key]
  return labels && Object.hasOwn(labels, option) ? labels[option] : option
}
const current = computed(() => props.view.slots.find((s) => s.slot_uuid === slot.slot_uuid))
const entry = item?.operation
const original = entry && 'value' in entry ? entry.value : slot.value
const input = ref(original === undefined ? '' : String(original))
const reason = ref('')
const submitted = ref(false)
const preview = ref(false)
const heading = ref<HTMLElement>()
const baseline = ref(props.edit.baseline)
const writesValue = action === 'set' || action === 'update'
const isEdit = !!item && !repropose
const requiresReview = computed(
  () =>
    props.review ||
    repropose ||
    d.policy.confirmation === 'review' ||
    !allowed(props.view, d.key, 'save'),
)
const canSubmit = computed(() => {
  const active = current.value
  if (!active || !d.policy.sources.includes('manual') || !allowed(props.view, d.key, action))
    return false
  if (
    active.locked !== (action === 'unlock') ||
    (active.state === 'removed' && action !== 'restore')
  )
    return false
  if (
    (action === 'set' && active.state !== 'missing') ||
    ((action === 'update' || action === 'clear') && active.state !== 'confirmed')
  )
    return false
  if (action === 'restore' && active.value === revision?.slot.value) return false
  if (isEdit)
    return (
      allowed(props.view, d.key, 'edit') &&
      props.view.changes.some(
        (c) =>
          c.change_uuid === change?.change_uuid &&
          c.version === change.version &&
          c.items.some((i) => i.item_uuid === item?.item_uuid && i.status === 'pending'),
      )
    )
  return allowed(props.view, d.key, requiresReview.value ? 'propose' : 'save')
})
const conflict = computed(() => baseline.value !== props.view.context.revision)
const value = computed<AC.Value | undefined>(() => {
  if (!writesValue || !input.value.trim()) return undefined
  if (d.type === 'boolean') return input.value === 'true'
  if (d.type === 'string') return input.value
  const n = Number(input.value)
  if (
    !Number.isFinite(n) ||
    Math.abs(n) > Number.MAX_SAFE_INTEGER ||
    (d.type === 'integer' && !Number.isSafeInteger(n)) ||
    (d.minimum !== undefined && n < d.minimum) ||
    (d.maximum !== undefined && n > d.maximum)
  )
    return undefined
  return n
})
const validation = computed(() => {
  if (!writesValue) return ''
  if (value.value === undefined || (d.options && !d.options.includes(String(value.value))))
    return props.t.invalid
  if (value.value === current.value?.value || (isEdit && value.value === original))
    return props.t.same
  return ''
})
const help = computed(() => {
  const t = props.t
  switch (action) {
    case 'remove':
      return t.helpRemove
    case 'clear':
      return t.helpClear
    case 'lock':
      return t.helpLock
    case 'unlock':
      return t.helpUnlock
    case 'restore':
      return t.helpRestore
    default:
      return requiresReview.value && !isEdit ? t.helpReview : ''
  }
})
const format = (v?: AC.Value) => formatValue(props.t, props.view.display, d, v)
function submit() {
  submitted.value = true
  if (
    !current.value ||
    props.busy ||
    conflict.value ||
    !canSubmit.value ||
    validation.value ||
    !reason.value.trim()
  )
    return
  if (!preview.value) {
    preview.value = true
    nextTick(() => heading.value?.focus())
    return
  }
  if (isEdit && change && item && (entry?.action === 'set' || entry?.action === 'update')) {
    emit('submit', {
      type: 'edit',
      reason: reason.value.trim(),
      change_uuid: change.change_uuid,
      body: {
        item_uuid: item.item_uuid,
        expected_revision: baseline.value,
        expected_change_version: change.version,
        operation: { ...entry, value: value.value! },
      },
    })
    return
  }
  const common = { slot_key: d.key, expected_version: current.value.version }
  let op: OperationDraft
  if (action === 'restore') {
    if (!revision) return
    op = { ...common, action, revision_uuid: revision.revision_uuid }
  } else if (action === 'update' || action === 'set') {
    op = { ...common, action, value: value.value!, ...(d.unit ? { unit: d.unit } : {}) }
  } else op = { ...common, action }
  emit('submit', {
    type: requiresReview.value ? 'propose' : 'save',
    operation: op,
    reason: reason.value.trim(),
    evidenceKey: crypto.randomUUID(),
    expected_revision: baseline.value,
    definition_revision: props.view.context.definition_revision,
  })
}
function compare() {
  baseline.value = props.view.context.revision
  preview.value = false
  emit('compare')
}
watch(requiresReview, () => {
  preview.value = false
})
watch(conflict, (v) => {
  if (v) preview.value = false
})
onMounted(() => heading.value?.focus())
</script>

<template>
  <form
    class="ac-editor"
    data-test="editor"
    novalidate
    @submit.prevent="submit"
    @keydown.esc.stop.prevent="!busy && emit('cancel')"
  >
    <h3 ref="heading" tabindex="-1">{{ isEdit ? t.editItem : t[action] }} · {{ d.label }}</h3>
    <p class="ac-muted">{{ t.current }} · {{ format(current?.value) }}</p>
    <p v-if="help" class="ac-note">{{ help }}</p>
    <div v-if="conflict" class="ac-warning" role="alert">
      {{ t.conflict }}
      <button v-if="!isEdit" type="button" @click="compare">{{ t.compare }}</button>
    </div>
    <p v-if="!canSubmit" role="alert" class="ac-warning">{{ t.readOnlyHint }}</p>
    <p v-if="action === 'restore' && revision">
      {{ t.historyValue }} · {{ format(revision.slot.value) }}
    </p>
    <template v-if="!preview">
      <fieldset v-if="writesValue && widget === 'radio'" class="ac-options">
        <legend>{{ t.value }}</legend>
        <label v-for="option in d.options" :key="option">
          <input
            type="radio"
            v-model="input"
            :value="option"
            :disabled="busy || !canSubmit"
            data-test="value"
          />
          {{ optionLabel(option) }}
        </label>
        <span v-if="submitted && validation" role="alert" class="ac-danger">{{ validation }}</span>
      </fieldset>
      <label v-else-if="writesValue" class="ac-field">
        <span
          >{{ t.value
          }}<template v-if="d.unit"> · {{ view.display.units?.[d.unit] ?? d.unit }}</template></span
        >
        <button
          v-if="widget === 'switch'"
          role="switch"
          data-test="value"
          type="button"
          :aria-label="d.label"
          :aria-checked="input === 'true'"
          :disabled="busy || !canSubmit"
          @click="input = input === 'true' ? 'false' : 'true'"
        >
          {{ input === '' ? t.missing : input === 'true' ? t.yes : t.no }}
        </button>
        <textarea
          v-else-if="widget === 'textarea'"
          data-test="value"
          v-model="input"
          :aria-invalid="submitted && !!validation"
          :disabled="busy || !canSubmit"
          rows="4"
          maxlength="4096"
        />
        <select
          v-else-if="d.type === 'boolean'"
          v-model="input"
          :disabled="busy || !canSubmit"
          data-test="value"
        >
          <option value="" disabled>{{ t.missing }}</option>
          <option value="true">{{ t.yes }}</option>
          <option value="false">{{ t.no }}</option>
        </select>
        <select
          v-else-if="d.options"
          v-model="input"
          :disabled="busy || !canSubmit"
          data-test="value"
        >
          <option value="" disabled>{{ t.missing }}</option>
          <option v-for="option in d.options" :key="option" :value="option">
            {{ optionLabel(option) }}
          </option>
        </select>
        <input
          v-else
          :value="input"
          @input="input = ($event.target as HTMLInputElement).value"
          :type="d.type === 'string' ? 'text' : 'number'"
          :step="d.type === 'integer' ? 1 : 'any'"
          :disabled="busy || !canSubmit"
          :min="d.minimum"
          :max="d.maximum"
          maxlength="4096"
          data-test="value"
          :aria-invalid="submitted && !!validation"
        />
        <span v-if="submitted && validation" role="alert" class="ac-danger">{{ validation }}</span>
      </label>
      <label class="ac-field">
        <span>{{ t.reason }}</span>
        <textarea
          v-model="reason"
          data-test="reason"
          :placeholder="t.reasonHint"
          :disabled="busy || !canSubmit"
          maxlength="512"
          :aria-invalid="submitted && !reason.trim()"
          rows="3"
        />
        <span v-if="submitted && !reason.trim()" role="alert" class="ac-danger">{{
          t.requiredReason
        }}</span>
      </label>
    </template>
    <template v-else>
      <p v-if="writesValue">
        <strong>{{ t.value }} · {{ format(value) }}</strong>
      </p>
      <p>{{ t.reason }} · {{ reason }}</p>
    </template>
    <div class="ac-actions">
      <button type="button" :disabled="busy" @click="emit('cancel')">{{ t.cancel }}</button>
      <button v-if="preview" type="button" :disabled="busy" @click="preview = false">
        {{ t.back }}
      </button>
      <button
        type="submit"
        class="ac-primary"
        data-test="submit"
        :disabled="busy || conflict || !canSubmit"
      >
        {{
          busy
            ? t.saving
            : !preview
              ? t.preview
              : isEdit
                ? t.saveEdit
                : requiresReview
                  ? t.review
                  : writesValue
                    ? t.save
                    : t[action]
        }}
      </button>
    </div>
  </form>
</template>
