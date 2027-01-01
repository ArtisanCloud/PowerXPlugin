<script setup lang="ts">
import { computed, ref, useId } from 'vue'
import type { AgentContext as AC } from '@artisan-cloud/plugin-framework-client'
import {
  allowed,
  canWriteManually,
  formatValue,
  type View,
  type Messages,
  type Editing,
} from './view'
const props = defineProps<{ view: View; t: Messages; busy: boolean }>()
const emit = defineEmits<{ edit: [e: Editing]; sources: [ids: string[]]; history: [key: string] }>()
const search = ref('')
const expanded = ref('')
const filter = ref<'all' | 'missing' | 'pending' | 'locked'>('all')
function resetFilters() {
  search.value = ''
  filter.value = 'all'
}
const pending = computed(
  () =>
    new Set(
      props.view.changes.flatMap((c) =>
        c.items.filter((i) => i.status === 'pending').map((i) => i.operation.slot_key),
      ),
    ),
)
const uid = useId()
const collapsed = ref(new Map<string, boolean>())
function folded(key: string, initial: boolean) {
  return !search.value.trim() && filter.value === 'all' && (collapsed.value.get(key) ?? initial)
}
const groups = computed(() => {
  const map = new Map<
    string,
    {
      label: string
      slots: AC.Slot[]
      collapsible: boolean
      collapsed: boolean
      layout: 'form' | 'key_value'
    }
  >()
  const sections = new Map(
    props.view.panel?.sections.flatMap((section) =>
      section.fields.map((f) => [f.slot_uuid, section] as const),
    ),
  )
  const query = search.value.toLocaleLowerCase().trim()
  for (const slot of props.view.slots) {
    const d = slot.definition
    if (
      slot.state === 'removed' ||
      !d.label.toLocaleLowerCase().includes(query) ||
      (filter.value === 'missing' && slot.state !== 'missing') ||
      (filter.value === 'locked' && !slot.locked) ||
      (filter.value === 'pending' && !pending.value.has(d.key))
    )
      continue
    const group = sections.get(slot.slot_uuid)
    if (props.view.panel && !group) continue
    const id = group?.id ?? d.group
    if (!map.has(id))
      map.set(id, {
        label: group?.title ?? d.group_label,
        slots: [],
        collapsible: group?.collapsible ?? false,
        collapsed: group?.collapsed ?? false,
        layout: group?.layout ?? 'key_value',
      })
    map.get(id)!.slots.push(slot)
  }
  return Array.from(map.entries())
})
function actions(s: AC.Slot) {
  const d = s.definition,
    p = d.policy
  const list: AC.Operation['action'][] = []
  const ok = (key: AC.Operation['action']) => canWriteManually(props.view, d, key)
  if (s.locked) {
    if (ok('unlock')) list.push('unlock')
    return list
  }
  const write = s.state === 'missing' ? 'set' : 'update'
  if (p.editable && ok(write)) list.push(write)
  if (p.lockable && ok('lock')) list.push('lock')
  if (p.clearable && s.state === 'confirmed' && ok('clear')) list.push('clear')
  if (s.origin === 'dynamic' && !d.required && p.removable && ok('remove')) list.push('remove')
  return list
}
function start(s: AC.Slot, action: AC.Operation['action']) {
  emit('edit', { slot: s, action, baseline: props.view.context.revision })
}
</script>
<template>
  <div v-if="!view.panel || view.slots.length > 5 || search || filter !== 'all'" class="ac-filter">
    <input
      type="search"
      v-model="search"
      :aria-label="t.search"
      :placeholder="t.search"
      data-test="search"
    />
    <select v-model="filter" :aria-label="t.filter" data-test="filter">
      <option value="all">{{ t.all }}</option>
      <option value="missing">{{ t.missing }}</option>
      <option value="pending">{{ t.pending }}</option>
      <option value="locked">{{ t.locked }}</option>
    </select>
  </div>
  <section v-for="[key, group] in groups" :key="key" class="ac-group">
    <h3
      v-if="
        !view.panel ||
        group.collapsible ||
        group.slots.length !== 1 ||
        group.label !== group.slots[0]?.definition.label
      "
    >
      <button
        type="button"
        v-if="group.collapsible && !search.trim() && filter === 'all'"
        class="ac-fold"
        data-test="collapse"
        :aria-controls="uid + key"
        :aria-expanded="!folded(key, group.collapsed)"
        @click="collapsed.set(key, !folded(key, group.collapsed))"
      >
        {{ group.label }}
        <span aria-hidden="true">{{ folded(key, group.collapsed) ? '＋' : '−' }}</span>
      </button>
      <template v-else>{{ group.label }}</template>
    </h3>
    <ul
      v-show="!folded(key, group.collapsed)"
      :id="uid + key"
      class="ac-list"
      :data-layout="group.layout"
    >
      <li v-for="s in group.slots" :key="s.slot_uuid" class="ac-row" data-test="slot">
        <div class="ac-name">
          <strong>{{ s.definition.label }}</strong>
          <span v-if="s.locked" class="ac-tag">{{ t.locked }}</span>
          <span v-if="pending.has(s.definition.key)" class="ac-tag">{{ t.pending }}</span>
          <span v-if="!actions(s).length && !s.locked" class="ac-muted">{{ t.readonly }}</span>
          <p>
            {{ formatValue(t, view.display, s.definition, s.value) }}
            <span v-if="s.definition.required && s.state === 'missing'" class="ac-danger">{{
              t.required
            }}</span>
          </p>
        </div>
        <div class="ac-actions">
          <button
            v-for="action in actions(s).filter(
              (a) => a === 'set' || a === 'update' || a === 'unlock',
            )"
            :key="action"
            type="button"
            :data-test="action"
            class="ac-primary"
            :disabled="busy"
            @click="start(s, action)"
          >
            {{ t[action] }}
          </button>
          <button
            v-if="s.evidence_uuids.length && allowed(view, s.definition.key, 'source')"
            type="button"
            data-test="sources"
            @click="emit('sources', s.evidence_uuids)"
          >
            {{ t.readSource }}
          </button>
          <button
            v-if="
              allowed(view, s.definition.key, 'history') ||
              actions(s).some((a) => a === 'clear' || a === 'remove' || a === 'lock')
            "
            type="button"
            data-test="more"
            :aria-expanded="expanded === s.slot_uuid"
            :aria-label="t.more + ' · ' + s.definition.label"
            @click="expanded = expanded === s.slot_uuid ? '' : s.slot_uuid"
          >
            {{ t.more }}
          </button>
        </div>
        <div
          v-if="expanded === s.slot_uuid"
          class="ac-actions ac-secondary"
          @keydown.esc.stop="expanded = ''"
        >
          <button
            v-if="allowed(view, s.definition.key, 'history')"
            type="button"
            data-test="records"
            @click="emit('history', s.definition.key)"
          >
            {{ t.readHistory }}
          </button>
          <button
            v-for="action in actions(s).filter(
              (a) => a === 'clear' || a === 'remove' || a === 'lock',
            )"
            :key="action"
            type="button"
            :data-test="action"
            :disabled="busy"
            @click="start(s, action)"
          >
            {{ t[action] }}
          </button>
        </div>
      </li>
    </ul>
  </section>
  <div v-if="!groups.length" class="ac-empty">
    <p>{{ search || filter !== 'all' ? t.noMatches : t.empty }}</p>
    <button v-if="search || filter !== 'all'" type="button" @click="resetFilters">
      {{ t.reset }}
    </button>
  </div>
</template>
