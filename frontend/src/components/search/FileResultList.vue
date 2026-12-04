<template>
  <div ref="listEl" class="result-list">
    <div
      v-for="(file, index) in results"
      :key="file.path"
      :data-result-index="index"
      :class="['result-item', { 'result-offline': file.is_offline }]"
      @click="onClick(file, index)"
      @dblclick="onOpen(file, index)"
      @contextmenu.prevent="emit('context-menu', $event, file)"
    >
      <div class="file-icon">
        <svg width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5">
          <path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z" stroke-linecap="round" stroke-linejoin="round"/>
          <polyline points="14 2 14 8 20 8" stroke-linecap="round" stroke-linejoin="round"/>
        </svg>
      </div>
      <div class="file-details">
        <div class="file-name">
          {{ file.name }}
          <span v-if="file.is_offline" class="source-badge offline-badge" :title="$t('search.offlineBadgeTitle')">{{ $t('search.offlineBadge') }}</span>
          <span v-else-if="file.is_removable" class="source-badge removable-badge" :title="$t('search.removableBadgeTitle')">{{ $t('search.removableBadge') }}</span>
          <span v-if="file.from === 'semantic'" class="source-badge semantic-badge">{{ $t('search.semanticBadge') }}</span>
          <span v-else-if="file.from === 'hybrid'" class="source-badge hybrid-badge">{{ $t('search.hybridBadge') }}</span>
          <span v-else-if="file.from === 'keyword'" class="source-badge kw-badge">{{ $t('search.keywordBadge') }}</span>
        </div>
        <div class="file-path">{{ file.path }}</div>
        <div class="file-info">
          <span>{{ formatSize(file.size) }}</span>
          <span>{{ formatDate(file.modified_time) }}</span>
          <span v-if="file.media_chunk" class="media-chunk" :title="$t('search.mediaChunkTitle')">
            {{ $t('search.mediaChunkHit') }} {{ formatTimeRange(file.media_chunk.start_ms, file.media_chunk.end_ms) }}
          </span>
        </div>
      </div>
      <!-- 高频操作：打开结果所在目录（赞踩反馈已移至 AI 对话回答气泡，用于回答质量 RLHF） -->
      <div class="result-actions" @dblclick.stop>
        <button
          type="button"
          class="action-btn"
          :title="$t('search.openContainingFolder')"
          :aria-label="$t('search.openContainingFolder')"
          @click.stop="emit('open-folder', file.path, rankOf(index))"
        >
          <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5">
            <path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z" stroke-linecap="round" stroke-linejoin="round"/>
          </svg>
        </button>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * FileResultList - 文件结果列表（哑组件）。
 * 双击打开 / 右键菜单 / 打开所在目录 事件上抛；尺寸与日期格式化走共享 format.ts。
 * 隐式反馈：单击（去抖后）记 click、双击记 open、可见 ≥500ms 记 exposure，
 * 名次由 rankOffset + 下标计算（只统计前 10 名由采集侧判定）。
 * 赞踩 UI 已移至 AI 对话回答气泡（AIChatPanel）用于回答质量 RLHF。
 */
import { onBeforeUnmount, ref } from 'vue'
import { formatSize, formatDate, formatTimeRange } from './format'
import { useSearchImpression } from '../../composables/useSearchImpression'
import type { FileResult } from '../../services/searchGateway'

const props = withDefaults(defineProps<{
  results: FileResult[]
  /** 分页偏移：展示名次 = rankOffset + 下标 + 1 */
  rankOffset?: number
  /** 当前查询（曝光会话去重键的一部分） */
  queryKey?: string
}>(), {
  rankOffset: 0,
  queryKey: ''
})

const emit = defineEmits<{
  (e: 'open', file: FileResult, rank: number): void
  (e: 'click', file: FileResult, rank: number): void
  (e: 'exposure', file: FileResult, rank: number): void
  (e: 'context-menu', event: MouseEvent, file: FileResult): void
  (e: 'open-folder', path: string, rank: number): void
}>()

const listEl = ref<HTMLElement | null>(null)
const rankOf = (index: number) => props.rankOffset + index + 1

// 单击是弱采纳信号；250ms 内发生双击打开则取消，避免同一次操作记成 click + open
let clickTimer: ReturnType<typeof setTimeout> | null = null
function onClick(file: FileResult, index: number) {
  if (clickTimer) clearTimeout(clickTimer)
  clickTimer = setTimeout(() => {
    clickTimer = null
    emit('click', file, rankOf(index))
  }, 250)
}

/** 双击打开：取消待发 click，再上抛 open（名次由列表侧计算） */
function onOpen(file: FileResult, index: number) {
  if (clickTimer) {
    clearTimeout(clickTimer)
    clickTimer = null
  }
  emit('open', file, rankOf(index))
}

onBeforeUnmount(() => {
  if (clickTimer) clearTimeout(clickTimer)
})

useSearchImpression(listEl, () => props.results, {
  queryKey: () => props.queryKey,
  rankOffset: () => props.rankOffset,
  onImpression: (file, rank) => emit('exposure', file, rank)
})
</script>

<style scoped>
.result-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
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

/* 高频操作按钮：默认弱显，悬停行时增强，避免抢视觉焦点 */
.result-actions {
  display: flex;
  flex-direction: column;
  gap: 4px;
  flex-shrink: 0;
  opacity: 0.35;
  transition: opacity 0.2s ease;
}

.result-item:hover .result-actions {
  opacity: 1;
}

.action-btn {
  appearance: none;
  border: 1px solid transparent;
  background: transparent;
  border-radius: 6px;
  padding: 4px 6px;
  color: var(--text-muted);
  line-height: 1;
  cursor: pointer;
  display: inline-flex;
  align-items: center;
  transition: all 0.15s ease;
}

.action-btn:hover {
  color: var(--primary-color);
  background: var(--bg-hover, rgba(0, 0, 0, 0.04));
}

.result-item:hover {
  border-color: var(--primary-color);
  box-shadow: 0 2px 8px rgba(22, 119, 255, 0.1);
  transform: translateX(4px);
}

.file-icon {
  flex-shrink: 0;
  color: var(--text-muted);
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

.source-badge {
  font-size: 11px;
  font-weight: 600;
  border-radius: 10px;
  padding: 1px 7px;
  line-height: 1.5;
  white-space: nowrap;
  letter-spacing: 0.3px;
}

.semantic-badge {
  background-color: var(--ai-accent-color);
  color: #fff;
}

.kw-badge {
  background-color: #6c757d;
  color: #fff;
}

.hybrid-badge {
  background: linear-gradient(135deg, #6c757d, var(--ai-accent-color));
  color: #fff;
}

.removable-badge {
  background-color: var(--color-warning);
  color: #fff;
}

.offline-badge {
  background-color: #adb5bd;
  color: #fff;
}

/* 离线文件（所在移动盘未连接）：整行淡化，与可打开的文件区分 */
.result-item.result-offline {
  opacity: 0.6;
}

.file-path {
  font-size: 13px;
  color: var(--text-muted);
  margin-bottom: 8px;
  word-break: break-all;
}

.file-info {
  display: flex;
  gap: 16px;
  font-size: 12px;
  color: var(--text-muted);
}

.media-chunk {
  color: var(--primary-color);
  font-weight: 600;
}
</style>
