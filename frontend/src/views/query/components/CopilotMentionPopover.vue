<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { copilotApi, type CopilotObjectRef } from '../../../api/copilot'

const props = withDefaults(
  defineProps<{
    open: boolean
    connectionId: number
    database: string
    query: string
    selectedCount: number
    limit?: number
  }>(),
  {
    limit: 8,
  },
)

const emit = defineEmits<{
  (e: 'select', ref: CopilotObjectRef): void
  (e: 'close'): void
}>()

const items = shallowRef<CopilotObjectRef[]>([])
const loading = ref(false)
const error = ref('')
const activeIndex = ref(0)

let debounceTimer: number | undefined
let activeController: AbortController | null = null

const atLimit = computed(() => props.selectedCount >= props.limit)

function objectLabel(ref: CopilotObjectRef): string {
  return ref.schema ? `${ref.schema}.${ref.table}` : ref.table
}

function clearPending() {
  if (debounceTimer !== undefined) {
    window.clearTimeout(debounceTimer)
    debounceTimer = undefined
  }
  activeController?.abort()
  activeController = null
}

async function fetchSuggestions() {
  if (!props.open) return
  if (!props.connectionId || !props.database) {
    items.value = []
    error.value = '请先选择查询目标连接与数据库'
    loading.value = false
    return
  }
  activeController?.abort()
  const controller = (activeController = new AbortController())
  loading.value = true
  error.value = ''
  try {
    const res = await copilotApi.suggestions(
      {
        connection_id: props.connectionId,
        database: props.database,
        q: props.query.trim() || undefined,
        limit: 10,
      },
      controller.signal,
    )
    if (controller.signal.aborted) return
    items.value = res.tables ?? []
    activeIndex.value = 0
  } catch (cause) {
    if (controller.signal.aborted) return
    items.value = []
    error.value = cause instanceof Error ? cause.message : '表建议加载失败'
  } finally {
    if (!controller.signal.aborted) loading.value = false
  }
}

watch(
  () => [props.open, props.query, props.connectionId, props.database] as const,
  ([open]) => {
    clearPending()
    if (!open) {
      items.value = []
      error.value = ''
      loading.value = false
      activeIndex.value = 0
      return
    }
    debounceTimer = window.setTimeout(() => {
      void fetchSuggestions()
    }, 200)
  },
  { immediate: true },
)

onBeforeUnmount(() => {
  clearPending()
})

function selectItem(ref: CopilotObjectRef) {
  if (atLimit.value) return
  emit('select', ref)
}

function move(delta: number) {
  if (!items.value.length) return
  const count = items.value.length
  activeIndex.value = (activeIndex.value + delta + count) % count
}

function confirmActive(): boolean {
  if (!props.open || atLimit.value || !items.value.length) return false
  const picked = items.value[activeIndex.value]
  if (!picked) return false
  emit('select', picked)
  return true
}

defineExpose({ move, confirmActive })
</script>

<template>
  <div
    v-if="props.open"
    class="copilot-mention"
    role="listbox"
    aria-label="提及数据表"
  >
    <div class="copilot-mention__head">
      <span>引用表（{{ props.selectedCount }} / {{ props.limit }}）</span>
      <span class="copilot-mention__hint">↑↓ 选择 · ↵ 插入 · Esc 关闭</span>
    </div>
    <p v-if="atLimit" class="copilot-mention__state text-warning" role="status">
      已达到单轮最多 {{ props.limit }} 张表的引用上限。
    </p>
    <p v-else-if="loading" class="copilot-mention__state" role="status">
      正在检索表…
    </p>
    <p v-else-if="error" class="copilot-mention__state text-danger" role="alert">
      {{ error }}
    </p>
    <p v-else-if="!items.length" class="copilot-mention__state">
      未找到匹配的数据表
    </p>
    <ul v-else class="copilot-mention__list">
      <li v-for="(item, index) in items" :key="`${item.database}|${item.schema}|${item.table}`">
        <button
          type="button"
          class="copilot-mention__item"
          role="option"
          :aria-selected="index === activeIndex"
          :class="{ 'copilot-mention__item--active': index === activeIndex }"
          @mouseenter="activeIndex = index"
          @mousedown.prevent="selectItem(item)"
        >
          <span class="truncate font-mono">{{ objectLabel(item) }}</span>
          <span class="copilot-mention__db">{{ item.database }}</span>
        </button>
      </li>
    </ul>
  </div>
</template>

<style scoped>
.copilot-mention {
  position: absolute;
  left: 10px;
  right: 10px;
  bottom: calc(100% + 4px);
  z-index: 35;
  background: var(--db-surface-overlay);
  border: 1px solid var(--db-border);
  border-radius: 6px;
  box-shadow: 0 8px 24px rgb(35 36 34 / 16%);
  overflow: hidden;
  font-size: 12px;
}
.copilot-mention__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 6px 10px;
  border-bottom: 1px solid var(--db-border);
  font-size: 11px;
  color: var(--db-text-tertiary);
}
.copilot-mention__hint {
  font-size: 10px;
}
.copilot-mention__state {
  margin: 0;
  padding: 10px;
  font-size: 11px;
  color: var(--db-text-secondary);
}
.copilot-mention__list {
  list-style: none;
  margin: 0;
  padding: 4px;
  max-height: 220px;
  overflow: auto;
}
.copilot-mention__item {
  width: 100%;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 6px 8px;
  border: 0;
  border-radius: 4px;
  background: transparent;
  color: var(--db-text-primary);
  text-align: left;
  cursor: pointer;
}
.copilot-mention__item--active {
  background: var(--db-selected);
}
.copilot-mention__db {
  font-size: 10px;
  color: var(--db-text-tertiary);
  flex-shrink: 0;
}
</style>
