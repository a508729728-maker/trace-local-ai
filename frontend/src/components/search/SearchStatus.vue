<template>
  <div v-if="!searchEnabled && loadError" class="status-info">
    {{ loadError }}
  </div>

  <div v-else-if="!searchEnabled && indexStatus?.rebuild_status === 'loading'" class="status-loading">
    {{ $t('search.indexLoading') }}
  </div>

  <div v-else-if="!searchEnabled && indexStatus?.rebuild_status === 'rebuilding'" class="status-rebuilding">
    {{ $t('search.indexRebuilding') }}
  </div>

  <div v-else-if="!searchEnabled" class="status-info">
    {{ $t('search.indexBuildingHint') }}
  </div>
</template>

<script setup lang="ts">
/**
 * SearchStatus - 索引状态提示链（哑组件）：服务未就绪时的四态展示。
 * v-if / v-else-if 链与原版逐字一致，无事件上抛。
 */
defineProps<{
  searchEnabled: boolean
  loadError: string
  /** 仅消费 rebuild_status 字段（结构化类型，兼容 model.IndexStatus） */
  indexStatus: { rebuild_status?: string } | null
}>()
</script>

<style scoped>
.status-info,
.status-loading,
.status-rebuilding {
  padding: 16px 20px;
  border-radius: var(--border-radius);
  font-size: 14px;
  margin-bottom: 20px;
  background: var(--bg-secondary);
  border-left: 4px solid var(--primary-color);
  color: var(--text-secondary);
}
</style>
