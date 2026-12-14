<script setup lang="ts">
import { nextTick, onBeforeUnmount, ref, watch } from 'vue'
import type * as Monaco from 'monaco-editor'

const props = withDefaults(
  defineProps<{
    open: boolean
    original: string
    modified: string
    source: 'full' | 'selection'
    readOnly: boolean
    dialect?: string
  }>(),
  {
    dialect: 'sql',
  },
)

const emit = defineEmits<{
  (e: 'apply'): void
  (e: 'open-new-tab', sql: string): void
  (e: 'close'): void
}>()

const containerRef = ref<HTMLDivElement | null>(null)
const fallbackMode = ref(false)

let diffEditor: Monaco.editor.IStandaloneDiffEditor | null = null
let originalModel: Monaco.editor.ITextModel | null = null
let modifiedModel: Monaco.editor.ITextModel | null = null

function disposeDiff() {
  diffEditor?.dispose()
  diffEditor = null
  originalModel?.dispose()
  originalModel = null
  modifiedModel?.dispose()
  modifiedModel = null
}

async function mountDiff() {
  disposeDiff()
  fallbackMode.value = false
  await nextTick()
  if (!props.open || !containerRef.value) return
  try {
    const monaco = await import('monaco-editor')
    if (!props.open || !containerRef.value) return
    originalModel = monaco.editor.createModel(props.original, 'sql')
    modifiedModel = monaco.editor.createModel(props.modified, 'sql')
    diffEditor = monaco.editor.createDiffEditor(containerRef.value, {
      readOnly: true,
      renderSideBySide: true,
      automaticLayout: true,
      minimap: { enabled: false },
      scrollBeyondLastLine: false,
      fontSize: 12,
      lineHeight: 20,
    })
    diffEditor.setModel({ original: originalModel, modified: modifiedModel })
  } catch {
    fallbackMode.value = true
  }
}

function onKeydown(event: KeyboardEvent) {
  if (props.open && event.key === 'Escape') {
    event.preventDefault()
    emit('close')
  }
}

watch(
  () => [props.open, props.original, props.modified] as const,
  ([open]) => {
    if (open) {
      window.addEventListener('keydown', onKeydown)
      void mountDiff()
    } else {
      window.removeEventListener('keydown', onKeydown)
      disposeDiff()
    }
  },
  { immediate: true },
)

onBeforeUnmount(() => {
  window.removeEventListener('keydown', onKeydown)
  disposeDiff()
})
</script>

<template>
  <div
    v-if="props.open"
    class="sql-diff-overlay"
    role="dialog"
    aria-modal="true"
    aria-labelledby="sql-diff-overlay-title"
    @click.self="emit('close')"
  >
    <div class="sql-diff-overlay__panel">
      <header class="sql-diff-overlay__head">
        <div>
          <h3 id="sql-diff-overlay-title" class="text-sm font-medium">
            SQL 对比预览（{{ props.source === 'selection' ? '替换选中内容' : '替换编辑器全文' }}）
          </h3>
          <p class="text-xs text-muted">
            确认应用后保留编辑器撤销栈（Ctrl/Cmd+Z 可撤销），不会自动执行查询。
          </p>
        </div>
        <button
          type="button"
          class="ghost-button ui-icon-button"
          aria-label="关闭对比预览"
          @click="emit('close')"
        >
          ✕
        </button>
      </header>

      <div class="sql-diff-overlay__body">
        <div v-if="!fallbackMode" ref="containerRef" class="sql-diff-overlay__editor" />
        <div v-else class="sql-diff-overlay__fallback">
          <div class="sql-diff-overlay__pane">
            <p class="text-xs text-muted mb-1">当前 SQL</p>
            <pre class="sql-diff-overlay__pre">{{ props.original || '（空）' }}</pre>
          </div>
          <div class="sql-diff-overlay__pane">
            <p class="text-xs text-muted mb-1">建议 SQL</p>
            <pre class="sql-diff-overlay__pre">{{ props.modified }}</pre>
          </div>
        </div>
      </div>

      <footer class="sql-diff-overlay__foot">
        <p v-if="props.readOnly" class="text-xs text-warning mr-auto" role="status">
          当前脚本为只读，无法直接应用；可选择在新标签打开。
        </p>
        <span v-else class="mr-auto text-xs text-subtle">方言：{{ props.dialect || 'sql' }}</span>
        <button
          type="button"
          class="ghost-button ui-control-target text-xs"
          @click="emit('close')"
        >
          取消
        </button>
        <button
          type="button"
          class="ghost-button ui-control-target text-xs"
          @click="emit('open-new-tab', props.modified)"
        >
          新标签打开
        </button>
        <button
          type="button"
          class="liquid-button ui-control-target text-xs"
          :disabled="props.readOnly"
          @click="emit('apply')"
        >
          确认应用
        </button>
      </footer>
    </div>
  </div>
</template>

<style scoped>
.sql-diff-overlay {
  position: fixed;
  inset: 0;
  z-index: 65;
  display: grid;
  place-items: center;
  padding: 20px;
  background: rgb(35 36 34 / 36%);
}
.sql-diff-overlay__panel {
  width: min(1040px, 94vw);
  height: min(680px, 86vh);
  display: flex;
  flex-direction: column;
  border-radius: 8px;
  border: 1px solid var(--db-border);
  background: var(--db-surface-solid);
  box-shadow: 0 16px 40px rgb(35 36 34 / 24%);
  overflow: hidden;
}
.sql-diff-overlay__head,
.sql-diff-overlay__foot {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 10px 14px;
}
.sql-diff-overlay__head {
  justify-content: space-between;
  border-bottom: 1px solid var(--db-border);
}
.sql-diff-overlay__foot {
  border-top: 1px solid var(--db-border);
}
.sql-diff-overlay__body {
  flex: 1;
  min-height: 0;
  position: relative;
}
.sql-diff-overlay__editor {
  width: 100%;
  height: 100%;
}
.sql-diff-overlay__fallback {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 10px;
  height: 100%;
  padding: 12px;
}
.sql-diff-overlay__pane {
  display: flex;
  flex-direction: column;
  min-height: 0;
}
.sql-diff-overlay__pre {
  flex: 1;
  margin: 0;
  padding: 10px;
  overflow: auto;
  border: 1px solid var(--db-border);
  border-radius: 4px;
  background: var(--db-surface-inset);
  font-family: Consolas, SFMono-Regular, monospace;
  font-size: 12px;
  white-space: pre-wrap;
  word-break: break-word;
}
@media (max-width: 767px) {
  .sql-diff-overlay__fallback {
    grid-template-columns: 1fr;
  }
}
</style>
