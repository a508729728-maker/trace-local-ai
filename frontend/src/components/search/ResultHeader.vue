<template>
  <div class="result-header">
    <div v-if="isTimeout" class="timeout-warning">
      {{ $t('search.timeoutWarning') }}
    </div>
    <div class="result-stats">
      <span>{{ $t(totalIsEstimate ? 'search.resultCountPrefixApprox' : 'search.resultCountPrefix') }}<strong>{{ resultCount }}</strong>{{ $t('search.resultCountSuffix') }}</span>
      <span v-if="hybridInfo" class="hybrid-info" :class="{ 'hybrid-active': hybridInfo.includes('混合搜索') }">{{ hybridInfo }}</span>
      <span class="result-time">{{ $t('search.elapsedTime', { time: searchTime }) }}</span>
      <div class="header-actions">
        <!-- 一键总结引导：纯搜索结果就绪且 AI 未展开时出现（防断裂体验），
             点击由组装层强制路由 AI 并把搜索词+结果清单发给后端总结 -->
        <button
          v-if="summarizeVisible"
          type="button"
          class="ai-summarize-btn"
          @click="emit('summarize')"
        >
          <span aria-hidden="true">✨</span>
          <span>{{ $t('search.aiSummarizeResults', { count: resultCount }) }}</span>
        </button>
        <!-- AI 开关：与相邻视图切换/排序控件同族的方形按钮（点亮态用 AI 主题色）；未传时不渲染 -->
        <button
          v-if="aiEnabled !== undefined"
          type="button"
          class="ai-toggle"
          :class="{ on: aiEnabled }"
          role="switch"
          :aria-checked="aiEnabled"
          :title="aiEnabled ? $t('search.aiSwitchOnTitle') : $t('search.aiSwitchOffTitle')"
          @click="emit('update:aiEnabled', !aiEnabled)"
        >
          <svg class="ai-toggle-icon" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true">
            <path d="M9.2 3.2l1.5 4 4 1.5-4 1.5-1.5 4-1.5-4-4-1.5 4-1.5 1.5-4z" />
            <path d="M15.4 12.4l.8 2 2 .8-2 .8-.8 2-.8-2-2-.8 2-.8.8-2z" opacity="0.75" />
          </svg>
          <span class="ai-toggle-label">AI</span>
        </button>
        <div v-if="viewMode" class="view-switch" role="group" :aria-label="$t('search.viewSwitchLabel')">
          <button
            type="button"
            class="view-btn"
            :class="{ active: viewMode === 'stack' }"
            :title="$t('search.viewStackTitle')"
            :aria-pressed="viewMode === 'stack'"
            @click="emit('update:viewMode', 'stack')"
          >
            <svg viewBox="0 0 20 20" fill="currentColor" aria-hidden="true">
              <rect x="2" y="3" width="16" height="6.5" rx="1.5" />
              <rect x="2" y="11.5" width="16" height="5.5" rx="1.5" />
            </svg>
          </button>
          <button
            type="button"
            class="view-btn"
            :class="{ active: viewMode === 'split' }"
            :title="$t('search.viewSplitTitle')"
            :aria-pressed="viewMode === 'split'"
            @click="emit('update:viewMode', 'split')"
          >
            <svg viewBox="0 0 20 20" fill="currentColor" aria-hidden="true">
              <rect x="2" y="3" width="9.2" height="14" rx="1.5" />
              <rect x="13.2" y="3" width="4.8" height="14" rx="1.5" />
            </svg>
          </button>
        </div>
        <div class="sort-options">
          <label>{{ $t('search.sortLabel') }}</label>
          <select :value="sortBy" @change="onSortChange">
            <option value="relevance">{{ $t('search.sortRelevance') }}</option>
            <option value="name">{{ $t('search.sortName') }}</option>
            <option value="size">{{ $t('search.sortSize') }}</option>
            <option value="modified">{{ $t('search.sortModified') }}</option>
          </select>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * ResultHeader - 结果统计与排序栏（哑组件）。
 * 排序变更先上抛 update:sortBy 回写状态，再上抛 search 触发重搜
 * （与原版 v-model="sortBy" @change="handleSearch()" 的时序逐字等价）。
 * viewMode / aiEnabled 可选：不传时不渲染对应控件（状态归组装层与 useSearch 持久化）。
 */
defineProps<{
  isTimeout: boolean
  resultCount: number
  /** 总数是否为估算值（混合检索候选池）：为 true 时渲染「约 N 条」 */
  totalIsEstimate?: boolean
  hybridInfo: string
  searchTime: number
  sortBy: string
  viewMode?: 'stack' | 'split'
  aiEnabled?: boolean
  /** 一键总结引导按钮可见性（纯搜索结果就绪且 AI 未展开） */
  summarizeVisible?: boolean
}>()

const emit = defineEmits<{
  (e: 'update:sortBy', value: string): void
  (e: 'update:viewMode', value: 'stack' | 'split'): void
  (e: 'update:aiEnabled', value: boolean): void
  (e: 'summarize'): void
  (e: 'search'): void
}>()

/** 与原版 v-model + @change 时序逐字等价：先回写排序，再触发重搜 */
function onSortChange(event: Event) {
  emit('update:sortBy', (event.target as HTMLSelectElement).value)
  emit('search')
}
</script>

<style scoped>
.result-header {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.timeout-warning {
  background: var(--bg-secondary);
  border-left: 4px solid var(--color-warning);
  padding: 12px 16px;
  border-radius: var(--border-radius);
  font-size: 14px;
  color: var(--color-warning);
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

.result-time {
  color: var(--text-muted);
}

.hybrid-info {
  padding: 3px 12px;
  border-radius: 12px;
  font-size: 12px;
  font-weight: 500;
  background: var(--bg-secondary);
  color: var(--text-muted);
}

.hybrid-info.hybrid-active {
  background: rgba(16, 163, 127, 0.1);
  color: var(--ai-accent-color);
  border: 1px solid rgba(16, 163, 127, 0.3);
  font-weight: 600;
}

.header-actions {
  display: flex;
  align-items: center;
  gap: 12px;
  margin-left: auto;
}

.view-switch {
  display: flex;
  border: 1px solid var(--border-primary);
  border-radius: var(--border-radius);
  overflow: hidden;
  background: var(--bg-input);
}

.view-btn {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 30px;
  height: 28px;
  border: none;
  padding: 0;
  background: transparent;
  color: var(--text-muted);
  cursor: pointer;
}

.view-btn + .view-btn {
  border-left: 1px solid var(--border-primary);
}

.view-btn.active {
  background: var(--ai-accent-color);
  color: #fff;
}

.view-btn:hover:not(.active) {
  color: var(--text-primary);
}

.view-btn svg {
  width: 15px;
  height: 15px;
}

/* AI 开关：与相邻视图切换/排序下拉同族的方形按钮（等高、同边框圆角），
   点亮态用 AI 主题色底 + 白字（对齐 view-btn.active 的激活语言），
   直观传达「AI 参与搜索」；关闭态灰字灰边与未激活视图按钮一致 */
.ai-toggle {
  display: flex;
  align-items: center;
  gap: 5px;
  height: 28px;
  padding: 0 10px;
  background: var(--bg-input);
  border: 1px solid var(--border-primary);
  border-radius: var(--border-radius);
  color: var(--text-muted);
  cursor: pointer;
  transition: all var(--transition-speed);
  flex-shrink: 0;
}

.ai-toggle:hover:not(.on) {
  color: var(--text-primary);
}

.ai-toggle-icon {
  width: 13px;
  height: 13px;
  flex-shrink: 0;
}

.ai-toggle-label {
  font-size: 12px;
  font-weight: 600;
  letter-spacing: 0.5px;
  line-height: 1;
  user-select: none;
}

.ai-toggle.on {
  background: var(--ai-accent-color);
  border-color: var(--ai-accent-color);
  color: #fff;
}

.ai-toggle.on:hover {
  filter: brightness(1.08);
}

/* 一键总结引导按钮：与结果区兜底横幅同视觉语言（品牌色虚线胶囊 + hover 实线），
   尺寸对齐 header-actions 内 28px 控件族；图标走 AI 主题色与 ✨ 字符 */
.ai-summarize-btn {
  display: flex;
  align-items: center;
  gap: 5px;
  height: 28px;
  padding: 0 12px;
  background: transparent;
  border: 1px dashed var(--primary-color);
  border-radius: 14px;
  color: var(--primary-color);
  font-size: 12px;
  white-space: nowrap;
  cursor: pointer;
  transition: all var(--transition-speed);
  flex-shrink: 0;
}

.ai-summarize-btn:hover {
  border-style: solid;
  background: var(--primary-light);
}

.sort-options {
  display: flex;
  align-items: center;
  gap: 8px;
}

.sort-options select {
  padding: 6px 12px;
  background: var(--bg-input);
  border: 1px solid var(--border-primary);
  border-radius: var(--border-radius);
  color: var(--text-primary);
  font-size: 13px;
  cursor: pointer;
}

.sort-options select:focus {
  outline: none;
  border-color: var(--primary-color);
}
</style>
