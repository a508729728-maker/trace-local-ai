<template>
  <div class="image-result-container">
    <div class="result-header">
      <div class="result-stats">
        <span>{{ $t('search.imageSearchFoundPrefix') }}<strong>{{ hits.length }}</strong>{{ $t('search.imageSearchFoundSuffix') }}</span>
        <span v-if="queryPath" class="image-query-label">{{ $t('search.queryImage', { name: fileNameFromPath(queryPath) }) }}</span>
        <button @click="emit('clear')" class="btn btn-secondary btn-sm">{{ $t('search.clear') }}</button>
      </div>
    </div>
    <div class="image-result-grid">
      <div
        v-for="hit in hits"
        :key="hit.file_id"
        class="image-result-card"
        @dblclick="emit('open', hit.file_id)"
      >
        <img :src="toFileUrl(hit.file_id)" class="image-result-thumb" :alt="fileNameFromPath(hit.file_id)" />
        <div class="image-result-meta">
          <div class="file-name">{{ fileNameFromPath(hit.file_id) }}</div>
          <div class="file-path">{{ hit.file_id }}</div>
          <div class="image-result-score">{{ $t('search.similarity', { score: (hit.score * 100).toFixed(1) }) }}</div>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * ImageResultGrid - 以图搜图结果宫格（哑组件）。
 * 双击打开图片、清除结果事件上抛；URL/文件名格式化走共享 format.ts。
 */
import { toFileUrl, fileNameFromPath } from './format'
import type { ImageSearchHit } from '../../services/knowledgeBaseService'

defineProps<{
  hits: ImageSearchHit[]
  queryPath: string
}>()

const emit = defineEmits<{
  (e: 'open', fileId: string): void
  (e: 'clear'): void
}>()
</script>

<style scoped>
.image-query-label {
  font-size: 12px;
  color: var(--text-muted);
  max-width: 300px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.image-result-container {
  display: flex;
  flex-direction: column;
  gap: 16px;
}

.image-result-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(180px, 1fr));
  gap: 12px;
}

.image-result-card {
  background: var(--bg-card);
  border: 1px solid var(--border-primary);
  border-radius: var(--border-radius);
  overflow: hidden;
  cursor: pointer;
  transition: all 0.2s ease;
}

.image-result-card:hover {
  border-color: var(--primary-color);
  box-shadow: 0 2px 8px rgba(22, 119, 255, 0.15);
  transform: translateY(-2px);
}

.image-result-thumb {
  width: 100%;
  height: 130px;
  object-fit: cover;
  display: block;
  background: var(--bg-secondary);
}

.image-result-meta {
  padding: 10px 12px;
}

.image-result-score {
  font-size: 12px;
  color: var(--primary-color);
  margin-top: 4px;
}

.result-header {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.result-stats {
  display: flex;
  align-items: center;
  gap: 16px;
  font-size: 14px;
  color: var(--text-secondary);
}

.result-stats strong {
  color: var(--primary-color);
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

.btn-sm {
  padding: 8px 16px;
  font-size: 13px;
}
</style>
