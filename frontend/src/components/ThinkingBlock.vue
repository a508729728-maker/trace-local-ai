<template>
  <div v-if="showReasoning && content" class="thinking-block">
    <div class="thinking-header" @click="expanded = !expanded">
      <svg class="thinking-icon" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2">
        <circle cx="12" cy="12" r="10" stroke-linecap="round" stroke-linejoin="round"/>
        <path d="M9.09 9a3 3 0 0 1 5.83 1c0 2-3 3-3 3" stroke-linecap="round" stroke-linejoin="round"/>
        <line x1="12" y1="17" x2="12.01" y2="17" stroke-linecap="round" stroke-linejoin="round"/>
      </svg>
      <span class="thinking-title">{{ $t('thinking.title') }}</span>
      <span class="thinking-toggle">{{ expanded ? $t('thinking.collapse') : $t('thinking.expand') }}</span>
    </div>
    <div v-if="expanded" class="thinking-body">{{ content }}</div>
  </div>
</template>

<script setup lang="ts">
import { ref, watch } from 'vue'
import { useShowReasoning } from '../composables/useShowReasoning'

const props = withDefaults(defineProps<{
  /** 思考过程文本 */
  content: string
  /** 首次出现时是否默认展开 */
  defaultExpanded?: boolean
}>(), {
  defaultExpanded: true,
})

const { showReasoning } = useShowReasoning()

const expanded = ref(props.defaultExpanded)

// 内容从无到有（流式开始推送）且允许默认展开时，自动展开
watch(
  () => props.content,
  (val, old) => {
    if (val && !old && props.defaultExpanded) {
      expanded.value = true
    }
  }
)
</script>

<style scoped>
.thinking-block {
  margin-bottom: 8px;
  border: 1px solid var(--border-primary);
  border-radius: 8px;
  background: var(--bg-card);
  overflow: hidden;
  max-width: 100%;
}

.thinking-header {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 6px 10px;
  cursor: pointer;
  user-select: none;
  color: var(--text-muted);
  font-size: 12px;
  transition: color var(--transition-speed);
}

.thinking-header:hover {
  color: var(--text-secondary);
}

.thinking-icon {
  flex-shrink: 0;
}

.thinking-title {
  flex: 1;
  font-weight: 500;
}

.thinking-toggle {
  font-size: 12px;
}

.thinking-body {
  padding: 8px 10px;
  border-top: 1px solid var(--border-primary);
  font-size: 13px;
  line-height: 1.6;
  color: var(--text-secondary);
  white-space: pre-wrap;
  word-break: break-word;
  max-height: 240px;
  overflow-y: auto;
}
</style>
