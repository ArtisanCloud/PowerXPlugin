<script setup lang="ts">
import { computed, inject, unref, type Ref } from 'vue'
import {
  checkPanelView,
  validate,
  type PanelView,
} from '@artisan-cloud/plugin-framework-client/agent-panel'
import PXPanelBindings from './PXPanelBindings.vue'
import { messages, display, type Locale, type ResultMap, type Theme } from './display'

/** Core's compact injection seam lacks the 034 proof, change and history
 * callbacks. Treat these summaries as read-only, even if perform is present. */
type Summary = {
  slot_uuid: string
  context_uuid: string
  definition_revision: string
  revision: number
  label: string
  value?: string | number | boolean
  locked: boolean
  unit?: string
}
const props = defineProps<{
  viewId: string
  panel: PanelView
  fields: Readonly<Record<string, Summary>>
  perform?: (
    operation: 'SaveManual' | 'ProposeChange',
    body: object,
    key: string,
  ) => Promise<unknown>
  results: ResultMap
  busy: boolean
  locale?: Locale
  theme?: Theme
}>()
const emit = defineEmits<{ read: [id: string]; prepare: [id: string] }>()
const language = inject<Locale | Ref<Locale>>('powerx.agent-panel.locale', 'zh')
const locale = computed(() => props.locale ?? unref(language))
const t = computed(() => messages(locale.value))
const groups = computed(() => {
  try {
    validate('UUID', props.viewId)
    const p = checkPanelView(props.panel)
    let revision: number | undefined
    return p.sections.map((g) => ({
      ...g,
      items: g.fields.map((f) => {
        const s = props.fields[f.bind]
        if (
          !Object.hasOwn(props.fields, f.bind) ||
          !s ||
          s.context_uuid !== p.context_uuid ||
          s.slot_uuid !== f.slot_uuid ||
          s.definition_revision !== p.definition_revision ||
          !Number.isSafeInteger(s.revision) ||
          s.revision < 0 ||
          (revision !== undefined && revision !== s.revision) ||
          !s.label?.trim()
        )
          throw new Error('stale_view')
        revision = s.revision
        return s
      }),
    }))
  } catch {
    return undefined
  }
})
</script>
<template>
  <section class="px-agent-context px-agent-panel" :data-theme="theme ?? 'auto'">
    <p v-if="!groups" role="alert" class="ac-warning">{{ t.stale_view }}</p>
    <template v-else>
      <span class="ac-tag">{{ t.readonly }}</span>
      <section v-for="g in groups" :key="g.id" class="ac-group">
        <component
          :is="g.collapsible ? 'details' : 'div'"
          :open="g.collapsible && !g.collapsed ? true : undefined"
        >
          <summary v-if="g.collapsible">{{ display(g.title, t) }}</summary>
          <h3 v-else>{{ display(g.title, t) }}</h3>
          <ul class="ac-list" :data-layout="g.layout">
            <li v-for="s in g.items" :key="s.slot_uuid" class="ac-row">
              <strong>{{ display(s.label, t) }}</strong>
              <span
                >{{ display(s.value, t)
                }}<template v-if="s.unit && s.value != null">
                  {{ display(s.unit, t) }}</template
                ></span
              >
            </li>
          </ul>
        </component>
      </section>
      <PXPanelBindings
        :view-id="viewId"
        :panel="panel"
        :locale="locale"
        :results="results"
        :busy="busy"
        can-read
        can-prepare
        @read="emit('read', $event)"
        @prepare="emit('prepare', $event)"
      />
    </template>
  </section>
</template>
<style src="../agent-context/panel.css"></style>
<style src="./tracking.css"></style>
