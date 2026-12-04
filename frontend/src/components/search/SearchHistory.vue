<template>
  <div class="history-container">
    <h3>{{ $t('search.searchHistory') }}</h3>
    <div class="history-tags">
      <span
        v-for="item in history"
        :key="item"
        class="history-tag"
        @click="emit('select', item)"
      >
        {{ item }}
        <span @click.stop="emit('remove', item)" class="history-tag-remove">×</span>
      </span>
    </div>
    <button @click="emit('clear')" class="btn btn-secondary btn-sm">{{ $t('search.clearHistory') }}</button>
  </div>
</template>

<script setup lang="ts">
/**
 * SearchHistory - 搜索历史（哑组件）：选中 / 单条删除 / 清空，事件上抛。
 */
defineProps<{
  history: string[]
}>()

const emit = defineEmits<{
  (e: 'select', item: string): void
  (e: 'remove', item: string): void
  (e: 'clear'): void
}>()
</script>

<style scoped>
.history-container {
  margin-bottom: 24px;
  padding: 20px;
  background: var(--bg-secondary);
  border-radius: var(--border-radius);
}

.history-container h3 {
  font-size: 14px;
  margin-bottom: 12px;
  color: var(--text-secondary);
}

.history-tags {
  display: flex;
  flex-wrap: wrap;
  gap: 10px;
  margin-bottom: 12px;
}

.history-tag {
  padding: 6px 14px;
  background: var(--bg-card);
  border: 1px solid var(--border-primary);
  border-radius: 20px;
  font-size: 13px;
  cursor: pointer;
  transition: all 0.2s ease;
  display: inline-flex;
  align-items: center;
  gap: 8px;
}

.history-tag:hover {
  border-color: var(--primary-color);
  color: var(--primary-color);
}

.history-tag-remove {
  font-size: 16px;
  font-weight: bold;
  cursor: pointer;
  color: var(--text-muted);
}

.history-tag-remove:hover {
  color: var(--color-danger);
}

.btn-sm {
  padding: 8px 16px;
  font-size: 13px;
}
</style>
