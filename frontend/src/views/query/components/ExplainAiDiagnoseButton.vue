<script setup lang="ts">
import { computed } from 'vue'
import { Sparkles } from 'lucide-vue-next'

const MAX_PLAN_CHARS = 12000

const props = withDefaults(
  defineProps<{
    explainColumns?: string[]
    explainRows?: unknown[][]
    planText?: string
    disabled?: boolean
  }>(),
  {
    explainColumns: () => [],
    explainRows: () => [],
    planText: '',
    disabled: false,
  },
)

const emit = defineEmits<{
  (e: 'ai-diagnose', planText: string): void
}>()

const serializedPlan = computed(() => {
  const direct = props.planText.trim()
  if (direct) return direct.slice(0, MAX_PLAN_CHARS)
  if (!props.explainColumns.length && !props.explainRows.length) return ''
  try {
    return JSON.stringify({
      columns: props.explainColumns,
      rows: props.explainRows,
    }).slice(0, MAX_PLAN_CHARS)
  } catch {
    return ''
  }
})

function trigger() {
  if (props.disabled || !serializedPlan.value) return
  emit('ai-diagnose', serializedPlan.value)
}
</script>

<template>
  <button
    type="button"
    class="ghost-button ui-control-target inline-flex items-center gap-1.5 text-xs"
    :disabled="props.disabled || !serializedPlan"
    @click="trigger"
  >
    <Sparkles :size="13" aria-hidden="true" />
    AI 性能诊断
  </button>
</template>
