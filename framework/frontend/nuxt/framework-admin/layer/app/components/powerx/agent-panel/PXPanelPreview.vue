<script setup lang="ts">
import { computed } from 'vue'
import {
  checkProjection,
  type Projection,
} from '@artisan-cloud/plugin-framework-client/agent-panel'
import { messages, display, type Locale, type Theme } from './display'
/** A structural preview of an already-authorized layout. No facts,
 * manifests, command bindings or network callbacks. */
const props = defineProps<{
  projection: Projection
  labels: Readonly<Record<string, string>>
  locale: Locale
  theme?: Theme
}>()
const t = computed(() => messages(props.locale))
const panels = computed(() => {
  try {
    const v = checkProjection(props.projection)
    return v.panels.map((p) => ({
      ...p,
      sections: p.sections.map((g) => ({
        ...g,
        labels: g.fields.map((f) => {
          const title = props.labels[f.slot_uuid]
          if (!title?.trim()) throw new Error('stale_view')
          return display(title, t.value)
        }),
      })),
    }))
  } catch {
    return undefined
  }
})
</script>
<template>
  <section class="px-agent-context px-agent-panel" :data-theme="theme ?? 'auto'">
    <h2>{{ t.preview }}</h2>
    <p v-if="!panels" role="alert" class="ac-warning">{{ t.stale_view }}</p>
    <p v-else-if="!panels.length" class="ac-muted">{{ t.empty }}</p>
    <template v-else>
      <details v-for="p in panels" :key="p.id" :open="p.id === projection.default_panel">
        <summary>{{ display(p.title, t) }}</summary>
        <section v-for="g in p.sections" :key="g.id">
          <h3>{{ display(g.title, t) }}</h3>
          <ul v-if="!g.collapsed" class="ac-list" :data-layout="g.layout">
            <li v-for="(label, i) of g.labels" :key="i" class="ac-row">{{ label }}</li>
          </ul>
        </section>
        <p v-for="d in p.data" :key="d.id">{{ display(d.title, t) }}</p>
      </details>
    </template>
  </section>
</template>
<style src="../agent-context/panel.css"></style>
<style src="./tracking.css"></style>
