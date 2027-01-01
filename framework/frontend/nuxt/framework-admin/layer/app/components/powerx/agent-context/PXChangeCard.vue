<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { AgentContext as AC } from '@artisan-cloud/plugin-framework-client'
import { allowed, formatValue, type View, type Messages, type Intent, type Editing } from './view'
const props = defineProps<{ view: View; change: AC.ChangeSet; t: Messages; busy: boolean }>()
const emit = defineEmits<{ submit: [intent: Intent]; edit: [e: Editing]; sources: [ids: string[]] }>()
const picked = ref<string[]>([])
const confirmation = ref<'confirm' | 'reject'>()
const rows = computed(() =>
  props.change.items.flatMap((item) => {
    const op = item.operation,
      key = op.slot_key
    const slot = props.view.slots.find((s) => s.definition.key === key)
    const d = slot?.definition ?? (op.action === 'set' ? op.definition : undefined)
    if (!d) return []
    const state =
      item.status === 'pending' && props.change.base_revision !== props.view.context.revision
        ? 'conflicted'
        : item.status
    const pending = state === 'pending'
    const canAccept =
      pending &&
      allowed(props.view, key, 'confirm') &&
      allowed(props.view, key, op.action) &&
      (!slot?.locked || op.action === 'unlock')
    const canReject = pending && allowed(props.view, key, 'reject')
    const writeAction = pending ? op.action : slot?.state === 'missing' ? 'set' : 'update'
    const canEdit =
      !!slot &&
      slot.state !== 'removed' &&
      !slot.locked &&
      d.policy.editable &&
      d.policy.sources.includes('manual') &&
      (op.action === 'set' || op.action === 'update') &&
      allowed(props.view, key, writeAction) &&
      (pending
        ? allowed(props.view, key, 'edit')
        : (state === 'expired' || state === 'conflicted') && allowed(props.view, key, 'propose'))
    return [{ item, op, key, d, slot, state, canAccept, canReject, canEdit }]
  }),
)
const selection = computed(() => rows.value.filter((r) => picked.value.includes(r.item.item_uuid)))
const accept = computed(() => selection.value.length > 0 && selection.value.every((r) => r.canAccept))
const reject = computed(() => selection.value.length > 0 && selection.value.every((r) => r.canReject))
const partial = computed(
  () => props.change.items.filter((i) => i.status === 'pending').length > selection.value.length,
)
function decide(action: 'confirm' | 'reject') {
  if (props.busy || !(action === 'confirm' ? accept.value : reject.value)) return
  if (confirmation.value !== action) {
    confirmation.value = action
    return
  }
  emit('submit', {
    type: 'decide',
    change_uuid: props.change.change_uuid,
    body: {
      expected_revision: props.change.base_revision,
      expected_change_version: props.change.version,
      item_uuids: selection.value.map((r) => r.item.item_uuid),
      action,
    },
  })
}
watch(
  () => rows.value.map((r) => [r.key, r.canAccept, r.canReject].join(':')).join('|'),
  () => {
    picked.value = []
    confirmation.value = undefined
  },
)
watch(
  picked,
  () => {
    confirmation.value = undefined
  },
  { deep: true },
)
watch(
  () =>
    [
      props.change.change_uuid,
      props.change.version,
      props.view.context.revision,
      props.view.identity,
    ] as const,
  (next, prev) => {
    if (next.some((v, i) => v !== prev[i])) {
      picked.value = []
      confirmation.value = undefined
    }
  },
)
</script>

<template>
  <article class="ac-change" data-test="change">
    <ul class="ac-list">
      <li v-for="r in rows" :key="r.item.item_uuid" class="ac-suggestion">
        <div class="ac-heading">
          <label>
            <input
              v-if="r.canAccept || r.canReject"
              v-model="picked"
              type="checkbox"
              :value="r.item.item_uuid"
              :disabled="busy"
            />
            <strong>{{ r.d.label }}</strong>
          </label>
          <span :class="r.state === 'conflicted' || r.state === 'expired' ? 'ac-danger' : 'ac-muted'">{{
            r.state === 'confirmed' ? t.accepted : t[r.state]
          }}</span>
        </div>
        <p>
          {{ formatValue(t, view.display, r.d, r.item.previous_value) }} →
          <strong>{{
            'value' in r.op ? formatValue(t, view.display, r.d, r.op.value) : t[r.op.action]
          }}</strong>
        </p>
        <p v-if="r.item.impacts.length" class="ac-warning">
          {{ t.impact }} ·
          {{ r.item.impacts.map((k) => view.display.impacts?.[k] || t.impactUnknown).join(' · ') }}
        </p>
        <p v-if="r.state === 'expired'">{{ t.expiredHint }}</p>
        <p v-if="r.state === 'conflicted' && r.slot">
          {{ t.current }} · {{ formatValue(t, view.display, r.d, r.slot.value) }}
        </p>
        <div class="ac-actions">
          <button
            v-if="allowed(view, r.key, 'source')"
            type="button"
            @click="emit('sources', r.op.evidence_uuids)"
          >
            {{ t.readSource }}
          </button>
          <button
            v-if="r.canEdit && r.slot"
            :disabled="busy"
            type="button"
            data-test="edit-item"
            @click="
              emit('edit', {
                slot: r.slot,
                item: r.item,
                change,
                action:
                  r.state === 'pending' ? r.op.action : r.slot.state === 'missing' ? 'set' : 'update',
                baseline: view.context.revision,
                repropose: r.state !== 'pending',
              })
            "
          >
            {{ r.state === 'pending' ? t.editItem : t.repropose }}
          </button>
        </div>
      </li>
    </ul>
    <div v-if="rows.some((r) => r.canAccept || r.canReject)" class="ac-decision">
      <p v-if="confirmation === 'reject'" class="ac-warning">{{ t.helpReject }}</p>
      <p v-else-if="partial && picked.length && accept" class="ac-note">{{ t.helpPartial }}</p>
      <div class="ac-actions">
        <span aria-live="polite">{{ t.selected }} {{ selection.length }}</span>
        <button v-if="confirmation" type="button" :disabled="busy" @click="confirmation = undefined">
          {{ t.cancel }}
        </button>
        <button
          v-if="rows.some((r) => r.canReject) && confirmation !== 'confirm'"
          type="button"
          data-test="reject"
          :disabled="busy || !reject"
          @click="decide('reject')"
        >
          {{ confirmation === 'reject' ? t.discard : t.rejectSelection }}
        </button>
        <button
          v-if="rows.some((r) => r.canAccept) && confirmation !== 'reject'"
          type="button"
          data-test="confirm"
          class="ac-primary"
          :disabled="busy || !accept"
          @click="decide('confirm')"
        >
          {{ confirmation === 'confirm' ? t.accept : t.preview }}
        </button>
      </div>
    </div>
  </article>
</template>
