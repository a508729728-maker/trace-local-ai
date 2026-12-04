<template>
  <div class="plugin-section">
    <div v-if="showTitle" class="plugin-section-title">🌐 {{ $t('search.urlSectionTitle') }}</div>
    <!-- 网址结果：小卡片宫格（按屏宽自适应，最窄也保持 4 列），与文件列表在视觉上明确区分 -->
    <div class="url-grid">
      <div
        v-for="item in items"
        :key="'plugin-url-' + (item.provider || '') + '-' + item.payload"
        class="url-card"
        :title="item.subtitle || item.payload"
        @click="emit('open', item)"
      >
        <div class="url-card-icon">
          <img
            v-if="item.icon && !failedIcons.has(item.payload)"
            :src="item.icon"
            class="url-favicon"
            :alt="item.title"
            @error="emit('icon-failed', item.payload)"
          >
          <svg v-else width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5">
            <circle cx="12" cy="12" r="10" stroke-linecap="round" stroke-linejoin="round"/>
            <line x1="2" y1="12" x2="22" y2="12" stroke-linecap="round" stroke-linejoin="round"/>
            <path d="M12 2a15.3 15.3 0 0 1 4 10 15.3 15.3 0 0 1-4 10 15.3 15.3 0 0 1-4-10 15.3 15.3 0 0 1 4-10z" stroke-linecap="round" stroke-linejoin="round"/>
          </svg>
        </div>
        <div class="url-card-body">
          <div class="url-card-title">{{ item.title }}</div>
          <div class="url-card-sub">{{ item.subtitle || item.payload }}</div>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * UrlResultGrid - 网址结果宫格（哑组件）。
 * 打开条目 / favicon 加载失败事件上抛，失败集合由组装层（useSearch）持有。
 */
import type { PluginItem } from '../../services/searchGateway'

defineProps<{
  items: PluginItem[]
  /** 综合分类下显示区块标题 */
  showTitle: boolean
  failedIcons: Set<string>
}>()

const emit = defineEmits<{
  (e: 'open', item: PluginItem): void
  (e: 'icon-failed', payload: string): void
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

/* ===== 网址结果：小卡片宫格（自适应列数，最窄保持 4 列） ===== */
.url-grid {
  display: grid;
  gap: 10px;
  grid-template-columns: repeat(auto-fill, minmax(170px, 1fr));
}

@media (max-width: 820px) {
  .url-grid {
    grid-template-columns: repeat(4, minmax(0, 1fr));
  }
}

.url-card {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
  padding: 10px 12px;
  background: var(--bg-card);
  border: 1px solid var(--border-primary);
  border-radius: var(--border-radius);
  cursor: pointer;
  transition: all 0.18s ease;
}

.url-card:hover {
  border-color: var(--primary-color);
  box-shadow: 0 4px 12px rgba(22, 119, 255, 0.12);
  transform: translateY(-2px);
}

.url-card-icon {
  flex: 0 0 auto;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 30px;
  height: 30px;
  border-radius: 8px;
  background: var(--bg-input);
  color: var(--primary-color);
}

.url-card-body {
  flex: 1;
  min-width: 0;
}

.url-card-title {
  font-size: 13px;
  font-weight: 600;
  color: var(--text-primary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.url-card-sub {
  margin-top: 2px;
  font-size: 11px;
  color: var(--text-muted);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.url-favicon {
  width: 18px;
  height: 18px;
  border-radius: 4px;
  object-fit: contain;
}
</style>
