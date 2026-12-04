<template>
  <div class="no-results">
    <div class="no-results-icon">
      <svg width="64" height="64" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1" opacity="0.4">
        <circle cx="11" cy="11" r="8" stroke-linecap="round" stroke-linejoin="round"/>
        <path d="M21 21l-4.35-4.35" stroke-linecap="round" stroke-linejoin="round"/>
        <path d="M8 11h6" stroke-linecap="round" stroke-linejoin="round" opacity="0.6"/>
      </svg>
    </div>
    <div class="no-results-title">{{ $t('search.noResultsTitle') }}</div>
    <div class="no-results-desc">{{ $t('search.noResultsDesc') }}</div>
    <div v-if="hybridInfo" class="no-results-hybrid" :class="{ 'hybrid-active': hybridInfo.includes('混合搜索') }">{{ hybridInfo }}</div>
  </div>
</template>

<script setup lang="ts">
/**
 * EmptyState - 空状态（哑组件）。
 * 渲染时机（loading 互斥、aiRouted 排除）铁律由组装层的 v-else-if 链保证，本组件不做判断。
 */
defineProps<{
  hybridInfo: string
}>()
</script>

<style scoped>
.no-results {
  padding: 60px 20px;
  text-align: center;
  color: var(--text-muted);
}

.no-results-icon {
  margin-bottom: 20px;
  color: var(--text-muted);
}

.no-results-title {
  font-size: 18px;
  font-weight: 600;
  color: var(--text-secondary);
  margin-bottom: 10px;
}

.no-results-desc {
  font-size: 14px;
  color: var(--text-muted);
  line-height: 1.6;
}

.no-results-hybrid {
  display: inline-block;
  margin-top: 16px;
  padding: 4px 14px;
  border-radius: 12px;
  font-size: 13px;
  font-weight: 500;
  background: var(--bg-secondary);
  color: var(--text-muted);
}

.no-results-hybrid.hybrid-active {
  background: rgba(16, 163, 127, 0.1);
  color: var(--ai-accent-color);
}
</style>
