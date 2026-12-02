<script setup lang="ts">
import { Sparkles } from 'lucide-vue-next'

const props = withDefaults(defineProps<{ hidden?: boolean; busy?: boolean; badge?: number; hasError?: boolean }>(), {
  hidden: false,
  busy: false,
  badge: 0,
  hasError: false,
})
const emit = defineEmits<{ (e: 'open'): void }>()
</script>

<template>
  <button v-if="!props.hidden" type="button" class="copilot-fab ui-control-target" :class="{ 'copilot-fab--error': props.hasError }"
    :aria-label="props.busy ? 'SQL 助手，正在生成' : props.hasError ? 'SQL 助手，执行失败待修复' : '打开 SQL 助手'" @click="emit('open')">
    <Sparkles :size="22" aria-hidden="true" />
    <span v-if="props.busy" class="copilot-fab__pulse" aria-hidden="true" />
    <span v-else-if="props.badge > 0" class="copilot-fab__badge">{{ props.badge }}</span>
  </button>
</template>

<style scoped>
.copilot-fab {
  position: absolute;
  right: 24px;
  bottom: 24px;
  z-index: 30;
  width: 56px;
  height: 56px;
  border-radius: 50%;
  border: 0;
  background: var(--db-action-primary);
  color: var(--db-on-primary);
  display: flex;
  align-items: center;
  justify-content: center;
  box-shadow: 0 8px 24px rgb(35 36 34 / 20%);
}
.copilot-fab:hover { filter: brightness(1.05); }
.copilot-fab--error { box-shadow: 0 0 0 2px var(--db-danger), 0 8px 24px rgb(35 36 34 / 20%); }
.copilot-fab:focus-visible { outline: 2px solid var(--db-focus); outline-offset: 2px; }
.copilot-fab__badge {
  position: absolute;
  top: -2px;
  right: -2px;
  min-width: 18px;
  height: 18px;
  padding: 0 4px;
  border-radius: 9px;
  background: var(--db-text-primary);
  color: var(--db-surface-solid);
  font-size: 10px;
  line-height: 18px;
  font-variant-numeric: tabular-nums;
}
.copilot-fab__pulse {
  position: absolute;
  top: 6px;
  right: 6px;
  width: 10px;
  height: 10px;
  border-radius: 50%;
  background: var(--db-surface-solid);
  animation: copilot-pulse 1.2s ease-in-out infinite;
}
@keyframes copilot-pulse { 50% { opacity: 0.3; } }
@media (prefers-reduced-motion: reduce) { .copilot-fab__pulse { animation: none; } }
@media (max-width: 1023px) { .copilot-fab { right: 16px; bottom: 16px; width: 52px; height: 52px; } }
</style>
