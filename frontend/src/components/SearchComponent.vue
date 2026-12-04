<template>
  <div class="search-container">
    <SearchLayout :mode="layoutMode" :ai-collapsed="!isIntentChat">
      <template #search>
        <SearchBar
          v-model:query="query"
          :ai-enabled="aiEnabled"
          @back="goBack"
          @submit="handleSearchSubmit"
          @ask-ai="handleAskAI"
          @pick-image="pickQueryImage"
        />
      </template>

      <!-- AI 面板槽位：持续挂载 + .is-collapsed 驱动尺寸过渡（卸载式 v-if 会打断动画与流式渲染）；
           stack 由本槽位容器定高过渡（46vh ↔ 44px 细条），split 由布局层右栏列宽过渡 -->
      <template #ai>
        <div
          class="ai-slot"
          :class="[
            layoutMode === 'stack' ? 'ai-slot--stack' : 'ai-slot--split',
            { 'is-mounted': aiMessages.length > 0 || aiAnalyzing, 'is-collapsed': !isIntentChat },
          ]"
        >
          <AIChatPanel
            v-if="aiMessages.length > 0 || aiAnalyzing"
            class="search-ai-panel"
            :messages="aiMessages"
            :loading="aiAnalyzing"
            :status-text="aiStatusText"
            :active-tool="aiActiveTool"
            :knowledge-bases="aiKnowledgeBases"
            :selected-kb-id="aiSelectedKBID"
            :collapsed="layoutMode === 'stack' && !isIntentChat"
            :scroll-internal="layoutMode === 'stack'"
            :sink-busy="sinkBusy"
            @close="closeAIPanel"
            @expand="expandAIPanel"
            @refresh-kb="refreshAIKnowledgeBases"
            @update:selected-kb-id="selectAIKnowledgeBase"
            @sink-wiki="emit('sink-wiki', $event)"
          />
        </div>
      </template>

      <template #content>
        <div v-if="imageSearching" class="loading-container">
          <div class="loading"></div>
          <span>{{ $t('search.imageSearching') }}</span>
        </div>

        <!-- 骨架屏：结构与 FileResultList 行高对齐，出结果时不跳动；
             关键词先返回、语义补充中的阶段用一行轻提示替代整块转圈 -->
        <div v-if="initializing || loading" class="result-skeleton" aria-busy="true" aria-live="polite">
          <div class="skeleton-hint">
            {{ initializing ? $t('common.loading') : (hybridInfo || $t('common.searching')) }}
          </div>
          <div v-for="i in 5" :key="i" class="skeleton-row">
            <div class="skeleton-avatar shimmer"></div>
            <div class="skeleton-lines">
              <div class="skeleton-line shimmer" :style="{ width: `${62 - i * 6}%` }"></div>
              <div class="skeleton-line skeleton-line--sm shimmer" :style="{ width: `${88 - i * 7}%` }"></div>
            </div>
          </div>
        </div>

        <template v-if="!initializing">
          <SearchStatus :search-enabled="searchEnabled" :load-error="loadError" :index-status="indexStatus" />

          <SearchHistory
            v-if="history.length > 0 && !searched"
            :history="history"
            @select="useHistory"
            @remove="removeHistory"
            @clear="clearHistory"
          />
          <div v-else-if="errorMessage" class="error-message-container">
            <div class="error-message">{{ errorMessage }}</div>
          </div>

          <ImageResultGrid
            v-if="imageSearchHits.length > 0"
            :hits="imageSearchHits"
            :query-path="imageQueryPath"
            @open="openFile"
            @clear="clearImageSearch"
          />

          <div v-else class="search-body">
            <div class="search-main">
              <!-- 本地 0 条结果时的 AI 兜底入口（点击后才调起 AI，不打扰短词搜索） -->
              <div v-if="showAIFallbackBanner" class="ai-fallback-banner" @click="handleAIFallbackAsk">
                <span class="ai-fallback-icon">✨</span>
                <span class="ai-fallback-text">{{ $t('search.aiFallbackBanner') }}</span>
                <span class="ai-fallback-arrow">→</span>
              </div>
              <!-- 大模型不可用：已自动降级为本地搜索的提示（不阻断操作，保留配置入口） -->
              <div v-if="aiFallbackNotice" class="ai-fallback-banner ai-fallback-notice">
                <span class="ai-fallback-icon">💡</span>
                <span class="ai-fallback-text">{{ aiFallbackNotice }}</span>
                <span class="ai-fallback-link" @click="openAIConfig">{{ $t('search.aiFallbackConfigure') }} →</span>
              </div>

              <div v-if="results.length > 0 || pluginItems.length > 0 || mediaItems.length > 0" class="result-container">
                <ResultHeader
                  v-model:sort-by="sortBy"
                  :view-mode="viewMode"
                  :ai-enabled="aiEnabled"
                  :is-timeout="isTimeout"
                  :result-count="displayResultCount"
                  :total-is-estimate="totalIsEstimate"
                  :hybrid-info="hybridInfo"
                  :search-time="searchTime"
                  :summarize-visible="aiEnabled && !isIntentChat && displayResultCount > 0"
                  @search="handleSearch()"
                  @summarize="summarizeResults"
                  @update:view-mode="setViewMode"
                  @update:ai-enabled="setAIEnabled"
                />

                <CategoryTabs
                  v-if="results.length > 0 || pluginItems.length > 0 || mediaItems.length > 0"
                  v-model:active="activeCategory"
                  :file-count="fileCount"
                  :url-count="urlItems.length"
                  :note-count="noteItems.length"
                  :knowledge-count="knowledgeItems.length"
                  :media-count="mediaTotal"
                />

                <UrlResultGrid
                  v-if="showUrlSection"
                  :items="urlItems"
                  :show-title="activeCategory === 'all'"
                  :failed-icons="failedIcons"
                  @open="openPluginItem"
                  @icon-failed="markIconFailed"
                />

                <NoteResultList
                  v-if="showNoteSection"
                  :items="noteItems"
                  :show-title="activeCategory === 'all'"
                  @open="openPluginItem"
                  @context-menu="showNoteContextMenu"
                />

                <KnowledgeResultList
                  v-if="showKnowledgeSection"
                  :items="knowledgeItems"
                  :show-title="activeCategory === 'all'"
                  @open="openKnowledgeItem"
                  @context-menu="showKnowledgeContextMenu"
                />

                <FileResultList
                  v-if="showFileSection"
                  :results="results"
                  :rank-offset="(currentPage - 1) * pageSize"
                  :query-key="query"
                  @open="openFileResult"
                  @click="recordFileClick"
                  @exposure="recordFileExposure"
                  @context-menu="showContextMenu"
                  @open-folder="openFolder"
                />

                <!-- 媒体结果：综合视图预览前 8 张，媒体 Tab 展示全量 -->
                <section v-if="showMediaSection" class="media-section">
                  <div class="media-section-head">
                    <span class="media-section-title">
                      {{ $t('search.mediaSectionTitle') }} ({{ mediaTotal }})
                    </span>
                    <button
                      v-if="activeCategory === 'all' && mediaItems.length > MEDIA_PREVIEW_LIMIT"
                      class="media-view-all"
                      @click="activeCategory = 'media'"
                    >{{ $t('search.mediaViewAll') }} →</button>
                  </div>
                  <MediaCardGrid
                    :items="visibleMediaItems"
                    :degraded="mediaDegraded"
                    :info="mediaInfo"
                    :loading="mediaLoading"
                    :empty-text="$t('search.mediaEmpty')"
                    :degraded-text="$t('search.mediaDegraded')"
                    @open="openMediaCard"
                    @context-menu="showContextMenu"
                  />
                </section>

                <PaginationBar
                  v-if="showFileSection"
                  :current-page="currentPage"
                  :total-pages="totalPages"
                  :visible-pages="visiblePages"
                  @go="goToPage"
                />

                <FileContextMenu
                  :menu="contextMenu"
                  :preview-available="contextMenu.previewAvailable"
                  @open="openFile"
                  @preview="previewFile"
                  @open-folder="openFolder"
                  @copy-path="copyPath"
                  @copy-file-name="copyFileName"
                  @edit-tags="openTagEditor"
                />

                <TagEditDialog
                  :open="tagEditor.open"
                  :path="tagEditor.path"
                  :name="tagEditor.name"
                  @close="tagEditor.open = false"
                />

                <KnowledgeContextMenu
                  :menu="knowledgeContextMenu"
                  @open="openKnowledgeItem"
                  @preview="previewKnowledgeItem"
                />

                <NoteContextMenu
                  :menu="noteContextMenu"
                  @open="openPluginItem"
                  @preview="previewNoteItem"
                />
              </div>

              <!-- 空状态铁律：任何搜索动画（loading / imageSearching）期间绝不渲染；
                   仅当已搜索 + 非加载中 + 文件/插件结果双空时才展示（与上方 loading 容器严格互斥）；
                   aiRouted：后端判定 AI 意图，结果区已让位 AI 面板，绝不渲染空状态（v2.0） -->
              <EmptyState
                v-else-if="searched && !loading && !imageSearching && !aiRouted && results.length === 0 && pluginItems.length === 0 && mediaItems.length === 0"
                :hybrid-info="hybridInfo"
              />
            </div>
          </div>
        </template>
      </template>
    </SearchLayout>

    <!-- 命令面板（Raycast/Spotlight 模式）：复用同一大脑 useSearch，仅新增悬浮呈现形态 -->
    <CommandPalette
      :open="isPaletteOpen"
      :query="query"
      :pane="palettePane"
      :active-index="paletteActiveIndex"
      :entries="paletteVisibleEntries"
      :searched="searched"
      :ai-messages="aiMessages"
      :ai-analyzing="aiAnalyzing"
      :ai-status-text="aiStatusText"
      :ai-fallback-notice="aiFallbackNotice"
      :ai-enabled="aiEnabled"
      @update:query="query = $event"
      @activate="handlePaletteActivate"
      @hover-entry="onPaletteHover"
      @close="palette.closePalette"
    />
  </div>
</template>

<script setup lang="ts">
/**
 * SearchComponent - 搜索页组装层（纯装配，不含业务逻辑）。
 *
 * 四层架构：本组件只做三件事——
 *   1. 装配逻辑层大脑 useSearch（后端经 searchGateway，AI 经 bridge 注入，DIP）；
 *   2. 把 state 切片接线到哑组件的 props、actions 切片接线到其 events；
 *   3. 持有 AIChatPanel 会话级组件与页面跳转事件（预览由 App.vue 的 PreviewHost 全局单例承载）。
 * 全部搜索行为（防抖/看门狗/意图分流/结果增补/分页）在 composables/useSearch.ts。
 */
import { computed, ref, toRefs, watch } from 'vue'
import { useSearch, type SearchAIBridge } from '../composables/useSearch'
import { useCommandPalette, type PaletteEntry } from '../composables/useCommandPalette'
import { useAIConversation } from '../composables/useAIConversation'
import SearchLayout from '../layouts/SearchLayout.vue'
import SearchBar from './search/SearchBar.vue'
import CommandPalette from './search/CommandPalette.vue'
import SearchStatus from './search/SearchStatus.vue'
import SearchHistory from './search/SearchHistory.vue'
import ImageResultGrid from './search/ImageResultGrid.vue'
import MediaCardGrid from './search/MediaCardGrid.vue'
import ResultHeader from './search/ResultHeader.vue'
import CategoryTabs from './search/CategoryTabs.vue'
import UrlResultGrid from './search/UrlResultGrid.vue'
import NoteResultList from './search/NoteResultList.vue'
import KnowledgeResultList from './search/KnowledgeResultList.vue'
import FileResultList from './search/FileResultList.vue'
import PaginationBar from './search/PaginationBar.vue'
import FileContextMenu from './search/FileContextMenu.vue'
import TagEditDialog from './search/TagEditDialog.vue'
import KnowledgeContextMenu from './search/KnowledgeContextMenu.vue'
import NoteContextMenu from './search/NoteContextMenu.vue'
import EmptyState from './search/EmptyState.vue'
import AIChatPanel from './AIChatPanel.vue'
import type { FileResult } from '../services/searchGateway'

interface Props {
  initialQuery?: string
  /** 首页以图搜图带入的图片路径 */
  initialImagePath?: string
  /** 布局形态：stack=纵向堆叠（默认，与重构前一致）/ split=AI 右栏 / minimal=无 AI */
  layoutMode?: 'stack' | 'split' | 'minimal'
  /** 命令面板召唤开关（App 级 Ctrl/Cmd+K 经此下发） */
  paletteOpen?: boolean
  /** 「沉淀为 Wiki」写入进行中：AI 面板相应按钮置灰（状态由 App 的 useWikiSink 持有） */
  sinkBusy?: boolean
}

const props = defineProps<Props>()
const emit = defineEmits(['navigate', 'open-knowledge', 'update:paletteOpen', 'sink-wiki'])

// ===== 视图偏好（视图状态归组装层而非搜索逻辑；持久化 localStorage） =====
type ViewMode = 'stack' | 'split'
const VIEW_MODE_KEY = 'search.viewMode'
const viewMode = ref<ViewMode>(localStorage.getItem(VIEW_MODE_KEY) === 'split' ? 'split' : 'stack')
/** 切换视图布局并持久化 */
function setViewMode(mode: ViewMode) {
  viewMode.value = mode
  localStorage.setItem(VIEW_MODE_KEY, mode)
}
// 外部显式传入 layoutMode 时优先（如 minimal 场景），否则用用户视图偏好
const layoutMode = computed(() => props.layoutMode ?? viewMode.value)

// ===== AI 面板流转（唯一驱动源是 useSearch 的 isIntentChat，本层只表达用户手动意图） =====
/** stack 细条「展开」按钮：用户主动固定展开（发起新搜索时自动重置） */
function expandAIPanel() {
  aiManualPin.value = true
}
/** 面板关闭：清会话并解除 pin，布局立即收起（维持旧 clearAIChat 关闭语义） */
function closeAIPanel() {
  clearAIChat()
  aiManualPin.value = false
}

// ===== 搜索框内嵌 AI 对话（模块级单例：所有主题共用同一会话与授权） =====
const {
  messages: aiMessages,
  analyzing: aiAnalyzing,
  errorSignal: aiErrorSignal,
  statusText: aiStatusText,
  activeTool: aiActiveTool,
  knowledgeBases: aiKnowledgeBases,
  selectedKBID: aiSelectedKBID,
  send: sendAIMessage,
  cancelAnswer: cancelAIAnswer,
  clearMessages: clearAIChat,
  refreshKnowledgeBases: refreshAIKnowledgeBases,
  selectKnowledgeBase: selectAIKnowledgeBase,
} = useAIConversation()

// 逻辑层对 AI 会话的最小依赖面（ISP）：会话状态由视图层创建并注入
const aiBridge: SearchAIBridge = {
  messages: aiMessages,
  analyzing: aiAnalyzing,
  errorSignal: aiErrorSignal,
  selectedKBID: aiSelectedKBID,
  send: sendAIMessage,
  cancelAnswer: cancelAIAnswer,
}

// ===== 搜索页大脑（逻辑层）：state / actions 双切片平铺进模板作用域 =====
const {
  query, results, pluginItems, activeCategory, failedIcons, history,
  loading, searched, sortBy, isTimeout, errorMessage, hybridInfo,
  searchEnabled, indexStatus, loadError, searchTime, initializing,
  currentPage, pageSize, totalPages, visiblePages,
  urlItems, noteItems, knowledgeItems, displayResultCount, totalIsEstimate, fileCount,
  showUrlSection, showNoteSection, showKnowledgeSection, showFileSection,
  aiRouted, aiEnabled, setAIEnabled, aiFallbackNotice, showAIFallbackBanner,
  isIntentChat, aiManualPin, summarizeResults,
  imageSearching, imageSearchHits, imageQueryPath,
  mediaItems, mediaTotal, mediaDegraded, mediaInfo, mediaLoading, openMediaCard,
  contextMenu, knowledgeContextMenu, noteContextMenu,
  goBack, openAIConfig, handleAskAI, handleAIFallbackAsk, handleSearchSubmit, handleSearch,
  goToPage, useHistory, removeHistory, clearHistory,
  openFile, openPluginItem, openKnowledgeItem, previewKnowledgeItem, previewNoteItem, previewFile,
  showContextMenu, showKnowledgeContextMenu, showNoteContextMenu, openFolder, copyPath, copyFileName,
  markIconFailed, pickQueryImage, clearImageSearch,
  openFileResult, recordFileClick, recordFileExposure,
} = useSearch({
  ai: aiBridge,
  initialQuery: toRefs(props).initialQuery,
  initialImagePath: toRefs(props).initialImagePath,
  onNavigate: target => emit('navigate', target),
  onOpenKnowledge: payload => emit('open-knowledge', payload),
})

// ===== 媒体结果区块（综合视图只预览前 N 张，媒体 Tab 全量） =====
const MEDIA_PREVIEW_LIMIT = 8
const showMediaSection = computed(() =>
  (activeCategory.value === 'all' || activeCategory.value === 'media') &&
  (mediaItems.value.length > 0 || mediaLoading.value || mediaDegraded.value)
)
const visibleMediaItems = computed(() =>
  activeCategory.value === 'all' ? mediaItems.value.slice(0, MEDIA_PREVIEW_LIMIT) : mediaItems.value
)

// ===== 标签编辑弹窗（唯一手动入口：右键「编辑标签」；列表/卡片默认不渲染标签） =====
const tagEditor = ref({ open: false, path: '', name: '' })
function openTagEditor(file: FileResult) {
  contextMenu.value.visible = false
  tagEditor.value = { open: true, path: file.path, name: file.name }
}

// ===== 命令面板（Raycast/Spotlight 模式）：同一大脑第二呈现形态 =====
// Enter 提交走 handleSearchSubmit（意图分流/AI 兜底全保留）；激活条目复用既有 open* 链路
const paletteSubmitted = ref('')
const palette = useCommandPalette({
  isPendingSubmit: () => {
    const q = query.value.trim()
    return q !== '' && q !== paletteSubmitted.value
  },
  onSubmit: () => {
    paletteSubmitted.value = query.value.trim()
    void handleSearchSubmit()
  },
  onActivate: entry => entry.activate(),
  onClose: () => {
    // Esc：界面清空恢复极简（中止 AI 流式 + 清会话 + 清输入 + 解除面板 pin）
    cancelAIAnswer()
    clearAIChat()
    aiManualPin.value = false
    query.value = ''
    paletteSubmitted.value = ''
  },
})
const {
  open: isPaletteOpen,
  pane: palettePane,
  activeIndex: paletteActiveIndex,
  visibleEntries: paletteVisibleEntries,
} = palette

// App 级 Ctrl/Cmd+K 召唤（含首挂即召唤）⇄ 面板内部 Esc/遮罩关闭，双向同步
watch(
  () => props.paletteOpen,
  v => {
    if (v && !palette.open.value) palette.openPalette()
    else if (!v && palette.open.value) palette.closePalette()
  },
  { immediate: true }
)
watch(palette.open, v => {
  if (!v && props.paletteOpen) emit('update:paletteOpen', false)
})

// 面板条目：未搜索时展示历史（Raycast 即席列表）；搜索后为插件聚合 + 文件结果
const paletteEntries = computed<PaletteEntry[]>(() => {
  if (!searched.value) {
    return history.value.slice(0, 6).map(h => ({
      kind: 'history' as const,
      key: `h:${h}`,
      title: h,
      activate: () => useHistory(h),
    }))
  }
  const list: PaletteEntry[] = pluginItems.value.map(it => ({
    kind: it.type === 'knowledge' ? ('knowledge' as const) : ('plugin' as const),
    key: `${it.action}:${it.payload}`,
    title: it.title,
    subtitle: it.subtitle,
    activate: () => (it.type === 'knowledge' ? openKnowledgeItem(it) : openPluginItem(it)),
  }))
  for (const f of results.value) {
    list.push({ kind: 'file', key: `file:${f.path}`, title: f.name, subtitle: f.path, activate: () => void openFile(f.path) })
  }
  return list
})
watch(paletteEntries, list => palette.setActiveEntries(list), { immediate: true })

/** 面板条目激活：执行动作并同步「已提交查询」标记（避免下一次 Enter 误判为待提交） */
function handlePaletteActivate(entry: PaletteEntry) {
  entry.activate()
  paletteSubmitted.value = query.value.trim()
}
/** 鼠标 hover 预选高亮（与键盘 ↑↓ 共用 activeIndex） */
function onPaletteHover(index: number) {
  palette.activeIndex.value = index
}
</script>

<style scoped>
.search-container {
  width: 100%;
}

/* 结果区 + 右侧简报栏（简报栏默认折叠为窄竖条，不影响结果浏览） */
.search-body {
  display: flex;
  align-items: flex-start;
  gap: 16px;
}

.search-main {
  flex: 1;
  min-width: 0;
}

/* 本地 0 条结果的 AI 兜底横幅 */
.ai-fallback-banner {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 12px 16px;
  margin-bottom: 16px;
  background: var(--primary-light);
  border: 1px dashed var(--primary-color);
  border-radius: var(--border-radius-lg);
  color: var(--text-primary);
  cursor: pointer;
  transition: all var(--transition-speed);
}

.ai-fallback-banner:hover {
  border-style: solid;
}

.ai-fallback-icon,
.ai-fallback-arrow {
  color: var(--primary-color);
}

.ai-fallback-text {
  flex: 1;
  font-size: 13px;
}

/* 大模型不可用降级提示：不可点击主体，仅右侧保留配置入口 */
.ai-fallback-notice {
  cursor: default;
}

.ai-fallback-link {
  flex-shrink: 0;
  font-size: 12px;
  color: var(--primary-color);
  cursor: pointer;
}

.ai-fallback-link:hover {
  text-decoration: underline;
}

/* 内嵌 AI 回答面板：split 右栏内随内容生长，不额外定高 */
.search-ai-panel {
  margin-bottom: 20px;
}

/* AI 面板槽位（stack）：定高 + 内部滚动 + 折叠细条。
   height 过渡的前提是两端都有确定值：展开 46vh ↔ 收起 44px 细条（保留标题条 + 展开按钮） */
.ai-slot--stack.is-mounted {
  height: 46vh;
  overflow: hidden;
  margin-bottom: 20px;
  transition: height 0.35s cubic-bezier(0.4, 0, 0.2, 1);
}

.ai-slot--stack.is-mounted.is-collapsed {
  height: 44px;
}

/* stack 定高后面板撑满槽位，回答在面板内部滚动（不再向下无限生长挤走结果区） */
.ai-slot--stack.is-mounted .search-ai-panel {
  height: 100%;
  margin-bottom: 0;
}

.ai-slot--stack.is-mounted .search-ai-panel :deep(.ai-panel-body) {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
}

@media (prefers-reduced-motion: reduce) {
  .ai-slot--stack.is-mounted {
    transition: none;
  }
}

/* ===== 搜索骨架屏（替代整块转圈，减少出结果时的布局跳动） ===== */
.result-skeleton {
  padding: 8px 4px;
}

.skeleton-hint {
  margin-bottom: 14px;
  font-size: 12px;
  color: var(--text-muted, var(--text-secondary));
}

.skeleton-row {
  display: flex;
  gap: 12px;
  padding: 10px 0;
}

.skeleton-avatar {
  flex: 0 0 32px;
  height: 32px;
  border-radius: 8px;
}

.skeleton-lines {
  flex: 1;
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.skeleton-line {
  height: 12px;
  border-radius: 6px;
}

.skeleton-line--sm {
  height: 10px;
  opacity: 0.7;
}

.shimmer {
  background: linear-gradient(
    90deg,
    var(--bg-secondary) 25%,
    var(--bg-hover) 37%,
    var(--bg-secondary) 63%
  );
  background-size: 400% 100%;
  animation: shimmer 1.4s ease infinite;
}

@keyframes shimmer {
  0% { background-position: 100% 50%; }
  100% { background-position: 0 50%; }
}

@media (prefers-reduced-motion: reduce) {
  .shimmer { animation: none; }
}

.loading-container {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 40px;
  justify-content: center;
}

.loading {
  width: 24px;
  height: 24px;
  border: 3px solid var(--border-primary);
  border-top-color: var(--primary-color);
  border-radius: 50%;
  animation: spin 1s linear infinite;
}

@keyframes spin {
  to { transform: rotate(360deg); }
}

.error-message-container {
  padding: 40px;
  text-align: center;
}

.error-message {
  background: var(--bg-secondary);
  border-left: 4px solid var(--color-danger);
  padding: 16px 20px;
  border-radius: var(--border-radius);
  font-size: 14px;
  color: var(--color-danger);
  display: inline-block;
}

.result-container {
  display: flex;
  flex-direction: column;
  gap: 16px;
}

/* 媒体结果区块：标题 + 查看全部入口 + 卡片网格（组件自身负责降级/空态） */
.media-section {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.media-section-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}

.media-section-title {
  font-size: 14px;
  font-weight: 600;
  color: var(--text-primary);
}

.media-view-all {
  padding: 0;
  border: none;
  background: transparent;
  color: var(--primary-color);
  font-size: 13px;
  cursor: pointer;
}

.media-view-all:hover {
  text-decoration: underline;
}
</style>
