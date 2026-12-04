<template>
  <div class="pagination">
    <button
      class="page-btn"
      :disabled="currentPage <= 1"
      @click="emit('go', currentPage - 1)"
    >
      {{ $t('search.prevPage') }}
    </button>
    <div class="page-numbers">
      <button
        v-for="page in visiblePages"
        :key="page"
        :class="['page-number', { active: page === currentPage }]"
        @click="emit('go', page)"
      >
        {{ page }}
      </button>
    </div>
    <button
      class="page-btn"
      :disabled="currentPage >= totalPages"
      @click="emit('go', currentPage + 1)"
    >
      {{ $t('search.nextPage') }}
    </button>
    <span class="page-info">{{ $t('search.totalPages', { count: totalPages }) }}</span>
  </div>
</template>

<script setup lang="ts">
/**
 * PaginationBar - 分页栏（哑组件）。
 * 页码窗口 visiblePages 由 useSearch 计算后传入；越界防护在逻辑层 goToPage。
 */
defineProps<{
  currentPage: number
  totalPages: number
  visiblePages: number[]
}>()

const emit = defineEmits<{
  (e: 'go', page: number): void
}>()
</script>

<style scoped>
.pagination {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 8px;
  padding: 20px 0;
}

.page-btn {
  padding: 8px 16px;
  background: var(--bg-secondary);
  border: 1px solid var(--border-primary);
  border-radius: var(--border-radius);
  color: var(--text-secondary);
  font-size: 14px;
  cursor: pointer;
  transition: all var(--transition-speed);
}

.page-btn:hover:not(:disabled) {
  background: var(--primary-light);
  border-color: var(--primary-color);
  color: var(--primary-color);
}

.page-btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.page-numbers {
  display: flex;
  gap: 4px;
}

.page-number {
  width: 36px;
  height: 36px;
  display: flex;
  align-items: center;
  justify-content: center;
  background: var(--bg-secondary);
  border: 1px solid var(--border-primary);
  border-radius: var(--border-radius);
  color: var(--text-secondary);
  font-size: 14px;
  cursor: pointer;
  transition: all var(--transition-speed);
}

.page-number:hover {
  background: var(--primary-light);
  border-color: var(--primary-color);
  color: var(--primary-color);
}

.page-number.active {
  background: var(--primary-color);
  border-color: var(--primary-color);
  color: white;
}

.page-info {
  font-size: 14px;
  color: var(--text-muted);
  margin-left: 8px;
}
</style>
