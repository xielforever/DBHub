<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { CatalogObject } from '../../../api/catalog'
import type { CopilotObjectRef } from '../../../api/copilot'

const props = defineProps<{
  open: boolean
  candidates: CatalogObject[]
  selected: CopilotObjectRef[]
  database: string
  loading: boolean
  error: string
  limit: number
}>()
const emit = defineEmits<{
  (e: 'toggle', value: CopilotObjectRef): void
  (e: 'retry'): void
  (e: 'confirm'): void
  (e: 'close'): void
}>()

const query = ref('')
const filtered = computed(() => {
  const keyword = query.value.trim().toLowerCase()
  if (!keyword) return props.candidates
  return props.candidates.filter(item =>
    item.name.toLowerCase().includes(keyword) || (item.schema || '').toLowerCase().includes(keyword))
})
const selectedKeys = computed(() => new Set(props.selected.map(keyOf)))
const full = computed(() => props.selected.length >= props.limit)

function keyOf(item: { database?: string; schema?: string; table?: string; name?: string }) {
  const table = 'table' in item ? item.table : item.name
  return `${item.database ?? props.database}|${item.schema ?? ''}|${table}`
}
function toRef(item: CatalogObject): CopilotObjectRef {
  return { database: props.database, schema: item.schema || '', table: item.name }
}
function isSelected(item: CatalogObject) {
  return selectedKeys.value.has(keyOf({ database: props.database, schema: item.schema, name: item.name }))
}
function toggle(item: CatalogObject) {
  if (!isSelected(item) && full.value) return
  emit('toggle', toRef(item))
}
function label(item: CatalogObject) {
  return item.schema ? `${item.schema}.${item.name}` : item.name
}

watch(() => props.open, open => { if (open) query.value = '' })
</script>

<template>
  <div v-if="open" class="copilot-picker" role="dialog" aria-modal="true" aria-labelledby="copilot-picker-title">
    <div class="copilot-picker__panel">
      <header class="copilot-picker__header">
        <h3 id="copilot-picker-title" class="text-sm font-medium">选择 Copilot 上下文对象</h3>
        <button type="button" class="ghost-button ui-control-target text-xs" @click="emit('close')">关闭</button>
      </header>
      <div class="copilot-picker__toolbar">
        <label class="text-xs text-muted" for="copilot-object-search">搜索对象</label>
        <input id="copilot-object-search" v-model="query" type="search" class="glass-input !py-1 text-xs"
          placeholder="按对象名或 schema 筛选" />
        <span class="text-xs text-muted" role="status">{{ selected.length }} / {{ limit }}</span>
      </div>
      <div v-if="loading" class="copilot-picker__state" role="status">正在读取当前目标的对象…</div>
      <div v-else-if="error" class="copilot-picker__state">
        <p role="alert" class="text-xs text-danger">{{ error }}</p>
        <button type="button" class="ghost-button ui-control-target text-xs" @click="emit('retry')">重试</button>
      </div>
      <p v-else-if="!candidates.length" class="copilot-picker__state text-xs text-muted">当前目标没有可用的表或视图。</p>
      <p v-else-if="!filtered.length" class="copilot-picker__state text-xs text-muted">没有匹配的对象。</p>
      <ul v-else class="copilot-picker__list" aria-label="可选对象">
        <li v-for="item in filtered" :key="keyOf({ database, schema: item.schema, name: item.name })">
          <button type="button" class="copilot-picker__row" :aria-pressed="isSelected(item)"
            :disabled="!isSelected(item) && full" @click="toggle(item)">
            <span class="copilot-picker__check" aria-hidden="true">{{ isSelected(item) ? '✓' : '' }}</span>
            <span class="min-w-0 truncate" :title="label(item)">{{ label(item) }}</span>
            <span class="text-xs text-muted">{{ item.type === 'view' ? '视图' : '表' }}</span>
          </button>
        </li>
      </ul>
      <footer class="copilot-picker__footer">
        <button type="button" class="ghost-button ui-control-target text-xs" @click="emit('close')">取消</button>
        <button type="button" class="liquid-button ui-control-target text-xs" @click="emit('confirm')">确认对象</button>
      </footer>
    </div>
  </div>
</template>

<style scoped>
.copilot-picker {
  position: fixed;
  inset: 0;
  z-index: 1200;
  display: grid;
  place-items: center;
  background: rgb(35 36 34 / 28%);
  padding: 16px;
}
.copilot-picker__panel {
  display: flex;
  flex-direction: column;
  width: min(560px, 100%);
  max-height: min(640px, 86vh);
  gap: 8px;
  padding: 16px;
  border-radius: 6px;
  border: 1px solid var(--db-border);
  background: var(--db-surface-overlay);
  box-shadow: 0 8px 24px rgb(35 36 34 / 12%);
}
.copilot-picker__header,
.copilot-picker__footer,
.copilot-picker__toolbar {
  display: flex;
  align-items: center;
  gap: 8px;
}
.copilot-picker__header { justify-content: space-between; }
.copilot-picker__footer { justify-content: flex-end; }
.copilot-picker__toolbar { flex-wrap: wrap; }
.copilot-picker__state {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 16px 0;
}
.copilot-picker__list {
  min-height: 0;
  overflow: auto;
  border-top: 1px solid var(--db-border);
}
.copilot-picker__row {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  min-height: 44px;
  padding: 0 4px;
  border: 0;
  border-bottom: 1px solid var(--db-border);
  background: transparent;
  color: var(--db-text-primary);
  text-align: left;
  cursor: pointer;
}
.copilot-picker__row[aria-pressed='true'] { background: var(--db-selected); }
.copilot-picker__row:disabled { opacity: 0.5; cursor: not-allowed; }
.copilot-picker__check { width: 16px; color: var(--db-accent); }
</style>
