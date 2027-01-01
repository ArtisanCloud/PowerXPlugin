<script setup lang="ts">
import type { AgentContext as AC } from '@artisan-cloud/plugin-framework-client'
import { allowed, canWriteManually, formatValue, type Messages, type View, type Editing } from './view'
const props = defineProps<{ view: View; t: Messages; locale: string; field?: string; busy: boolean }>()
const emit = defineEmits<{ sources: [ids: string[]]; edit: [e: Editing] }>()
function current(r: AC.Revision) {
  // A removed slot can only be restored from a freshly authorized GetSlot.
  return props.view.slots.find((s) => s.slot_uuid === r.slot.slot_uuid)
}
function restore(r: AC.Revision) {
  const s = current(r)
  if (s) emit('edit', { slot: s, action: 'restore', revision: r, baseline: props.view.context.revision })
}
function canRestore(r: AC.Revision) {
  const s = current(r)
  return (
    s &&
    !s.locked &&
    s.definition.policy.editable &&
    s.value !== r.slot.value &&
    r.slot.state === 'confirmed' &&
    canWriteManually(props.view, s.definition, 'restore')
  )
}
</script>
<template>
  <ul class="ac-list">
    <li
      v-for="r in view.revisions.filter(
        (v) =>
          (!field || field === v.slot.definition.key) && allowed(view, v.slot.definition.key, 'history'),
      )"
      :key="r.revision_uuid"
      class="ac-row"
    >
      <div>
        <strong>{{ r.slot.definition.label }}</strong>
        <p>
          {{ t[r.action] }} ·
          {{
            r.slot.state === 'removed'
              ? t.removed
              : formatValue(t, view.display, r.slot.definition, r.slot.value)
          }}
        </p>
        <p class="ac-muted">
          {{ view.display.actors?.[r.actor_uuid] }} {{ new Date(r.committed_at).toLocaleString(locale) }}
        </p>
      </div>
      <div class="ac-actions">
        <button
          v-if="allowed(view, r.slot.definition.key, 'source')"
          type="button"
          @click="emit('sources', r.evidence_uuids)"
        >
          {{ t.readSource }}
        </button>
        <button
          v-if="canRestore(r)"
          type="button"
          :disabled="busy"
          data-test="restore"
          @click="restore(r)"
        >
          {{ t.restore }}
        </button>
      </div>
    </li>
  </ul>
  <p
    v-if="
      !view.revisions.some(
        (v) =>
          (!field || field === v.slot.definition.key) && allowed(view, v.slot.definition.key, 'history'),
      )
    "
    class="ac-muted"
  >
    {{ t.noHistory }}
  </p>
</template>
