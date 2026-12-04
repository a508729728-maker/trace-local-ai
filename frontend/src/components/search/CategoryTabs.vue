<template>
  <div class="search-cats">
    <button
      :class="['cat-tab', { active: active === 'all' }]"
      @click="emit('update:active', 'all')"
    >{{ $t('search.categoryAll') }}</button>
    <button
      :class="['cat-tab', { active: active === 'file' }]"
      @click="emit('update:active', 'file')"
    >{{ $t('search.categoryFiles') }} ({{ fileCount }})</button>
    <button
      v-if="mediaCount > 0"
      :class="['cat-tab', { active: active === 'media' }]"
      @click="emit('update:active', 'media')"
    >{{ $t('search.categoryMedia') }} ({{ mediaCount }})</button>
    <button
      v-if="urlCount > 0"
      :class="['cat-tab', { active: active === 'url' }]"
      @click="emit('update:active', 'url')"
    >{{ $t('search.categoryUrls') }} ({{ urlCount }})</button>
    <button
      v-if="noteCount > 0"
      :class="['cat-tab', { active: active === 'note' }]"
      @click="emit('update:active', 'note')"
    >{{ $t('search.categoryNotes') }} ({{ noteCount }})</button>
    <button
      v-if="knowledgeCount > 0"
      :class="['cat-tab', { active: active === 'knowledge' }]"
      @click="emit('update:active', 'knowledge')"
    >{{ $t('search.categoryKnowledge') }} ({{ knowledgeCount }})</button>
  </div>
</template>

<script setup lang="ts">
/**
 * CategoryTabs - 聚合结果分类 Tab（哑组件）。
 * 切换仅上抛 update:active，由组装层回写 activeCategory。
 */
defineProps<{
  active: string
  /** 文件通道命中总数（后端 file_count），与其他分类同一计数口径 */
  fileCount: number
  urlCount: number
  noteCount: number
  knowledgeCount: number
  mediaCount: number
}>()

const emit = defineEmits<{
  (e: 'update:active', value: 'all' | 'file' | 'media' | 'url' | 'note' | 'knowledge'): void
}>()
</script>

<style scoped>
/* ===== 聚合搜索：分类标签 + 插件结果（网址/笔记） ===== */
.search-cats {
  display: flex;
  align-items: center;
  gap: 8px;
  margin: 4px 0 14px;
}

.cat-tab {
  padding: 4px 16px;
  font-size: 13px;
  line-height: 1.6;
  color: var(--text-secondary);
  background: transparent;
  border: 1px solid var(--border-primary);
  border-radius: 16px;
  cursor: pointer;
  transition: all 0.15s ease;
}

.cat-tab:hover {
  color: var(--primary-color);
  border-color: var(--primary-color);
}

.cat-tab.active {
  color: #fff;
  background: var(--primary-color);
  border-color: var(--primary-color);
}
</style>
