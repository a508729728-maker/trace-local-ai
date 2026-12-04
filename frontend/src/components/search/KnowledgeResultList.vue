<template>
  <div class="plugin-section">
    <div v-if="showTitle" class="plugin-section-title">📚 {{ $t('search.knowledgeSectionTitle') }}</div>
    <div
      v-for="item in items"
      :key="'plugin-knowledge-' + (item.provider || '') + '-' + item.payload"
      class="result-item plugin-item"
      :title="item.subtitle"
      @click="emit('open', item)"
      @contextmenu.prevent="emit('context-menu', $event, item)"
    >
      <div class="file-icon knowledge-icon">
        <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5">
          <path d="M4 5.5A2.5 2.5 0 0 1 6.5 3H20v15H6.5A2.5 2.5 0 0 0 4 20.5z" stroke-linecap="round" stroke-linejoin="round"/>
          <path d="M4 20.5A2.5 2.5 0 0 0 6.5 23H20v-5" stroke-linecap="round" stroke-linejoin="round"/>
          <line x1="8" y1="8" x2="16" y2="8" stroke-linecap="round"/>
          <line x1="8" y1="12" x2="14" y2="12" stroke-linecap="round"/>
        </svg>
      </div>
      <div class="file-details">
        <div class="file-name">{{ item.title }}</div>
        <div class="file-path plugin-item-sub">{{ item.subtitle }}</div>
      </div>
      <div class="plugin-item-hint">{{ $t('search.openKnowledgeHint') }}</div>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * KnowledgeResultList - 知识库结果列表（哑组件），点击事件上抛。
 * 组装层接到 useSearch.openKnowledgeItem（payload「知识库ID|文档ID」解析在逻辑层）；
 * 右键菜单与文件结果一致：contextmenu 上抛给 showKnowledgeContextMenu，
 * 菜单里的「预览文档」接到 previewKnowledgeItem（优先原件，不可用时回退知识库正文）。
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

.knowledge-icon {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 24px;
  height: 24px;
  color: #8b5cf6;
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
