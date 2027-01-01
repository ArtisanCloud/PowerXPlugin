<script setup lang="ts">
import type { DataView, Rows } from '@artisan-cloud/plugin-framework-client/agent-panel'
import { cell, display, type Messages } from './display'
defineProps<{ item: DataView; result: Rows; t: Messages }>()
</script>
<template>
  <p v-if="!result.rows.length" class="ac-muted" role="status">{{ t.dataEmpty }}</p>
  <div
    v-else-if="item.widget === 'table'"
    class="ap-table"
    tabindex="0"
    role="region"
    :aria-label="item.title"
  >
    <table>
      <thead>
        <tr>
          <th v-for="c in item.columns" :key="c.key" scope="col">{{ display(c.title, t) }}</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="(row, i) in result.rows" :key="i">
          <td v-for="c in item.columns" :key="c.key">{{ cell(row, c, t) }}</td>
        </tr>
      </tbody>
    </table>
  </div>
  <ul v-else-if="item.widget === 'card_list'" class="ap-cards">
    <li v-for="(row, i) in result.rows" :key="i">
      <dl>
        <template v-for="c in item.columns" :key="c.key">
          <dt>{{ display(c.title, t) }}</dt>
          <dd>{{ cell(row, c, t) }}</dd>
        </template>
      </dl>
    </li>
  </ul>
  <p v-if="result.more" class="ac-muted">{{ t.more }}</p>
</template>
