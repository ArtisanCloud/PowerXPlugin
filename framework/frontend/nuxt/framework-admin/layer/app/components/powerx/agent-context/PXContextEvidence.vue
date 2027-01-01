<script setup lang="ts">
import type { AgentContext as AC } from '@artisan-cloud/plugin-framework-client'
import type { Messages, Presentation } from './view'
defineProps<{ records: AC.Evidence[]; display: Presentation; t: Messages; locale: string }>()
</script>
<template>
  <ul v-if="records.length" class="ac-list">
    <li v-for="e in records" :key="e.evidence_uuid" class="ac-row">
      <div>
        <strong>{{ display.evidence?.[e.evidence_uuid] || t[e.source.kind] }}</strong>
        <p v-if="e.source.kind === 'manual'">{{ e.source.reason }}</p>
        <p v-if="e.source.kind === 'attachment'">
          {{ t.version }} {{ e.source.file_revision }} · {{ e.source.locator }}
        </p>
        <p class="ac-muted">
          {{ t[e.visibility] }} · {{ new Date(e.captured_at).toLocaleString(locale) }}
        </p>
      </div>
    </li>
  </ul>
  <p v-else class="ac-muted">{{ t.noSource }}</p>
</template>
