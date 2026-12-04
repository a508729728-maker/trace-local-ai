<template>
  <div class="plugin-section">
    <div v-if="showTitle" class="plugin-section-title">📝 {{ $t('search.noteSectionTitle') }}</div>
    <div
      v-for="item in items"
      :key="'plugin-note-' + (item.provider || '') + '-' + item.payload"
      class="result-item plugin-item"
      :title="item.subtitle"
      @click="emit('open', item)"
      @contextmenu.prevent="emit('context-menu', $event, item)"
    >
      <div class="file-icon note-icon">
        <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5">
          <path d="M6 3h9l4 4v14a1 1 0 0 1-1 1H6a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1z" stroke-linecap="round" stroke-linejoin="round"/>
          <path d="M14 3v5h5" stroke-linecap="round" stroke-linejoin="round"/>
          <line x1="8.5" y1="12.5" x2="15.5" y2="12.5" stroke-linecap="round"/>
          <line x1="8.5" y1="16" x2="13.5" y2="16" stroke-linecap="round"/>
        </svg>
      </div>
      <div class="file-details">
        <div class="file-name">{{ item.title }}</div>
        <div class="file-path plugin-item-sub">{{ item.subtitle }}</div>
      </div>
      <div class="plugin-item-hint">{{ $t('search.openNoteHint') }}</div>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * NoteResultList - 笔记结果列表（哑组件），点击事件上抛。
 * 共享类（result-item/file-details/file-name/file-path/plugin-item-*）按 scoped 隔离原则逐字复制。
 */
import type { PluginItem } from '../../services/searchGateway'

defineProps<{
  items: PluginItem[]
  /** 综合分类下显示区块标题 */
  showTitle: boolean
}>()

const emit = defineEmits<{
  (e: 'open', item: PluginItem): void
  (e: 'context-menu', event: MouseEvent, item: PluginItem): void
}>()
</script>

<style scoped>
.plugin-section {
  display: flex;
  flex-direction: column;
  gap: 8px;
  margin-bottom: 14px;
}

.plugin-section-title {
  font-size: 13px;
  font-weight: 600;
  color: var(--text-muted);
  padding: 0 4px;
}

.result-item {
  display: flex;
  align-items: flex-start;
  gap: 12px;
  padding: 16px;
  background: var(--bg-card);
  border: 1px solid var(--border-primary);
  border-radius: var(--border-radius);
  cursor: pointer;
  transition: all 0.2s ease;
}

.result-item:hover {
  border-color: var(--primary-color);
  box-shadow: 0 2px 8px rgba(22, 119, 255, 0.1);
  transform: translateX(4px);
}

.plugin-item {
  cursor: pointer;
}

.file-icon {
  flex-shrink: 0;
  color: var(--text-muted);
}

.note-icon {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 24px;
  height: 24px;
  color: var(--primary-color);
}

.file-details {
  flex: 1;
  min-width: 0;
}

.file-name {
  font-size: 15px;
  font-weight: 600;
  color: var(--text-primary);
  margin-bottom: 4px;
  display: inline-flex;
  align-items: center;
  gap: 8px;
}

.file-path {
  font-size: 13px;
  color: var(--text-muted);
  margin-bottom: 8px;
  word-break: break-all;
}

.plugin-item-sub {
  color: var(--text-muted);
  word-break: break-all;
}

.plugin-item-hint {
  flex-shrink: 0;
  align-self: center;
  font-size: 12px;
  color: var(--text-muted);
  opacity: 0;
  transition: opacity 0.15s ease;
  white-space: nowrap;
}

.plugin-item:hover .plugin-item-hint {
  opacity: 1;
}
</style>
