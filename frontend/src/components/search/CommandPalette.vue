<template>
  <Teleport to="body">
    <div v-if="open" class="palette-overlay" @mousedown.self="$emit('close')">
      <div class="palette-panel" role="dialog" :aria-label="$t('search.paletteLabel')">
        <!-- 输入区：焦点始终保留在此，键盘导航由逻辑层 window 监听接管 -->
        <div class="palette-input-row">
          <span class="palette-glyph" aria-hidden="true">⌘</span>
          <input
            ref="inputRef"
            :value="query"
            class="palette-input"
            type="text"
            autocomplete="off"
            spellcheck="false"
            :placeholder="$t('search.palettePlaceholder')"
            @input="$emit('update:query', ($event.target as HTMLInputElement).value)"
          />
          <span class="palette-kbd">{{ ctrlLabel }} K</span>
        </div>

        <!-- 双窗格主体：左=混合搜索结果 / 右=AI 流式回答；Tab 切换焦点窗格。
             滚动收编在本层（唯一外侧滚动条），左右内容自然堆高共用同一滑块 -->
        <div ref="bodyRef" class="palette-body">
          <section class="palette-pane" :class="{ active: pane === 'files' }">
            <header class="pane-title">
              <span>{{ searched ? $t('search.paletteFilesTitle') : $t('search.paletteHistoryTitle') }}</span>
              <span v-if="pane === 'files'" class="pane-focus-tag">{{ $t('search.paletteFocusTag') }}</span>
            </header>
            <ul v-if="entries.length" ref="listRef" class="palette-list">
              <li
                v-for="(entry, i) in entries"
                :key="entry.key"
                class="palette-item"
                :class="{ active: i === activeIndex }"
                @mouseenter="$emit('hover-entry', i)"
                @click="$emit('activate', entry)"
              >
                <span class="item-icon" aria-hidden="true">{{ iconFor(entry.kind) }}</span>
                <span class="item-main">
                  <span class="item-title">{{ entry.title }}</span>
                  <span v-if="entry.subtitle" class="item-subtitle" :title="entry.subtitle">{{ entry.subtitle }}</span>
                </span>
              </li>
            </ul>
            <p v-else class="pane-empty">{{ $t('search.paletteNoResults') }}</p>
          </section>

          <section class="palette-pane ai" :class="{ active: pane === 'ai' }">
            <header class="pane-title">
              <span>{{ $t('search.paletteAITitle') }}</span>
              <span v-if="pane === 'ai'" class="pane-focus-tag">{{ $t('search.paletteFocusTag') }}</span>
            </header>
            <div ref="aiStreamRef" class="ai-stream-box">
              <div v-if="aiAnalyzing" class="ai-status">
                <span class="ai-status-dot" aria-hidden="true"></span>
                <span>{{ aiStatusText }}</span>
              </div>
              <pre v-if="lastAssistantText" class="ai-stream">{{ lastAssistantText }}</pre>
              <p v-else-if="aiFallbackNotice" class="ai-notice">{{ aiFallbackNotice }}</p>
              <p v-else-if="!aiEnabled" class="pane-empty">{{ $t('search.paletteAIDisabled') }}</p>
              <p v-else class="pane-empty">{{ $t('search.paletteAIIdle') }}</p>
            </div>
          </section>
        </div>

        <!-- 快捷键提示栏 -->
        <footer class="palette-footer">
          <span><kbd>↑↓</kbd> {{ $t('search.paletteHintNavigate') }}</span>
          <span><kbd>Enter</kbd> {{ $t('search.paletteHintOpen') }}</span>
          <span><kbd>Tab</kbd> {{ $t('search.paletteHintSwitch') }}</span>
          <span><kbd>Esc</kbd> {{ $t('search.paletteHintClear') }}</span>
        </footer>
      </div>
    </div>
  </Teleport>
</template>

<script setup lang="ts">
/**
 * CommandPalette - 命令面板（Raycast/Spotlight 模式）哑组件。
 *
 * 呈现契约（props 进 / events 出，无业务逻辑）：
 *   - open/query/pane/activeIndex/entries/AI 会话切片全部由组装层（SearchComponent）
 *     经 useCommandPalette + useSearch 状态机喂入；
 *   - 键盘交互（Enter/Tab/↑↓/Esc）由 useCommandPalette 的 window 捕获监听统一处理，
 *     本组件不绑任何键盘事件（输入框焦点由 open 变化自动聚焦）；
 *   - 鼠标交互：hover 预选高亮、点击激活条目、点击遮罩关闭。
 */
import { computed, nextTick, ref, watch } from 'vue'
import type { PaletteEntry, PalettePane } from '../../composables/useCommandPalette'
import type { AIMessage } from '../../composables/useAIConversation'

interface Props {
  open: boolean
  query: string
  pane: PalettePane
  activeIndex: number
  entries: PaletteEntry[]
  /** 是否已搜索（false 时左窗格展示历史记录） */
  searched: boolean
  aiMessages: AIMessage[]
  aiAnalyzing: boolean
  aiStatusText: string
  aiFallbackNotice: string
  aiEnabled: boolean
}

const props = defineProps<Props>()

defineEmits<{
  (e: 'update:query', value: string): void
  (e: 'activate', entry: PaletteEntry): void
  (e: 'hover-entry', index: number): void
  (e: 'close'): void
}>()

const inputRef = ref<HTMLInputElement | null>(null)
const listRef = ref<HTMLUListElement | null>(null)
const bodyRef = ref<HTMLDivElement | null>(null)

/** 平台修饰键标签（Mac ⌘ / Win Ctrl） */
const ctrlLabel = navigator.platform.toLowerCase().includes('mac') ? '⌘' : 'Ctrl'

/** 最后一条 assistant 消息：AI 流式输出实时预览 */
const lastAssistantText = computed(() => {
  for (let i = props.aiMessages.length - 1; i >= 0; i--) {
    if (props.aiMessages[i].role === 'assistant') return props.aiMessages[i].content
  }
  return ''
})

const KIND_ICONS: Record<PaletteEntry['kind'], string> = {
  file: '📄',
  plugin: '🔗',
  knowledge: '📚',
  history: '🕘',
}
const iconFor = (kind: PaletteEntry['kind']) => KIND_ICONS[kind] ?? '📄'

// 打开即聚焦输入框（Raycast 手感）；关闭恢复 body 滚动
watch(
  () => props.open,
  async isOpen => {
    document.body.style.overflow = isOpen ? 'hidden' : ''
    if (isOpen) {
      await nextTick()
      inputRef.value?.focus()
    }
  }
)

// 流式输出跟随滚动（始终看最新 token；双窗格共用外层滚动容器）
watch(lastAssistantText, async () => {
  await nextTick()
  const body = bodyRef.value
  if (body) body.scrollTop = body.scrollHeight
})

// 高亮项跟随滚入可视区（键盘 ↑↓ 导航）
watch(
  () => props.activeIndex,
  async () => {
    await nextTick()
    const list = listRef.value
    const el = list?.children[props.activeIndex] as HTMLElement | undefined
    el?.scrollIntoView({ block: 'nearest' })
  }
)
</script>

<style scoped>
/* ===== 遮罩与面板壳 ===== */
.palette-overlay {
  position: fixed;
  inset: 0;
  z-index: 3000;
  display: flex;
  justify-content: center;
  align-items: flex-start;
  padding-top: 14vh;
  background: rgba(8, 8, 12, 0.42);
  backdrop-filter: blur(6px);
}

.palette-panel {
  display: flex;
  flex-direction: column;
  width: min(880px, 92vw);
  max-height: 68vh;
  border-radius: 16px;
  overflow: hidden;
  background: var(--bg-elevated, rgba(26, 26, 32, 0.92));
  backdrop-filter: blur(24px);
  border: 1px solid var(--border-color, rgba(255, 255, 255, 0.09));
  box-shadow: 0 24px 64px rgba(0, 0, 0, 0.45);
}

/* ===== 输入区 ===== */
.palette-input-row {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 14px 18px;
  border-bottom: 1px solid var(--border-color, rgba(255, 255, 255, 0.08));
}

.palette-glyph {
  font-size: 18px;
  color: var(--ai-accent-color, #7c6cff);
}

.palette-input {
  flex: 1;
  border: none;
  outline: none;
  background: transparent;
  color: var(--text-primary, #f2f2f4);
  font-size: 17px;
}

.palette-input::placeholder {
  color: var(--text-tertiary, #8a8a92);
}

.palette-kbd {
  font-size: 11px;
  color: var(--text-tertiary, #8a8a92);
  border: 1px solid var(--border-color, rgba(255, 255, 255, 0.12));
  border-radius: 5px;
  padding: 2px 7px;
}

/* ===== 双窗格主体（左结果 6 / 右 AI 4，与 split 视图比例一致） ===== */
.palette-body {
  display: grid;
  grid-template-columns: minmax(0, 6fr) minmax(0, 4fr);
  flex: 1;
  min-height: 0;
  overflow-y: auto; /* 唯一滚动容器：左列表 + 右 AI 共用外侧滑块 */
}

.palette-pane {
  display: flex;
  flex-direction: column;
  padding: 10px;
  border-right: 1px solid var(--border-color, rgba(255, 255, 255, 0.06));
  transition: background 0.15s ease;
}

.palette-pane:last-child {
  border-right: none;
}

/* 焦点窗格高亮（Tab 切换的视觉反馈） */
.palette-pane.active {
  background: var(--palette-pane-active, rgba(124, 108, 255, 0.06));
  box-shadow: inset 0 0 0 1.5px var(--ai-accent-color, #7c6cff);
  border-radius: 10px;
}

.pane-title {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-shrink: 0;
  padding: 4px 8px 8px;
  font-size: 11px;
  letter-spacing: 0.05em;
  text-transform: uppercase;
  color: var(--text-tertiary, #8a8a92);
}

.pane-focus-tag {
  color: var(--ai-accent-color, #7c6cff);
  font-weight: 600;
}

.pane-empty {
  padding: 18px 10px;
  font-size: 12.5px;
  line-height: 1.6;
  color: var(--text-tertiary, #8a8a92);
}

/* ===== 文件/历史列表 ===== */
.palette-list {
  list-style: none;
  margin: 0;
  padding: 0;
}

.palette-item {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 8px 10px;
  border-radius: 8px;
  cursor: pointer;
  min-width: 0;
}

.palette-item.active {
  background: var(--palette-item-active, rgba(124, 108, 255, 0.14));
}

.item-icon {
  flex-shrink: 0;
  font-size: 15px;
}

.item-main {
  display: flex;
  flex-direction: column;
  min-width: 0;
}

.item-title {
  font-size: 13.5px;
  color: var(--text-primary, #f2f2f4);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.item-subtitle {
  font-size: 11.5px;
  color: var(--text-tertiary, #8a8a92);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

/* ===== AI 流式窗格 ===== */
.ai-stream-box {
  padding: 0 6px;
}

.ai-status {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 0;
  font-size: 12px;
  color: var(--ai-accent-color, #7c6cff);
}

.ai-status-dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: var(--ai-accent-color, #7c6cff);
  animation: palette-pulse 1.1s ease-in-out infinite;
}

@keyframes palette-pulse {
  0%, 100% { opacity: 0.35; }
  50% { opacity: 1; }
}

.ai-stream {
  margin: 0;
  font-family: inherit;
  font-size: 13px;
  line-height: 1.65;
  white-space: pre-wrap;
  word-break: break-word;
  color: var(--text-primary, #e9e9ee);
}

.ai-notice {
  padding: 10px 0;
  font-size: 12.5px;
  line-height: 1.6;
  color: #e8b34c;
}

/* ===== 快捷键提示栏 ===== */
.palette-footer {
  display: flex;
  gap: 18px;
  flex-shrink: 0;
  padding: 9px 18px;
  border-top: 1px solid var(--border-color, rgba(255, 255, 255, 0.08));
  font-size: 11.5px;
  color: var(--text-tertiary, #8a8a92);
}

.palette-footer kbd {
  font-family: inherit;
  border: 1px solid var(--border-color, rgba(255, 255, 255, 0.14));
  border-radius: 4px;
  padding: 1px 5px;
  margin-right: 3px;
  font-size: 10.5px;
}

/* 窄窗口降级：双窗格改纵向堆叠（仍共用同一外侧滚动） */
@media (max-width: 720px) {
  .palette-body {
    grid-template-columns: minmax(0, 1fr);
  }
  .palette-pane {
    border-right: none;
    border-bottom: 1px solid var(--border-color, rgba(255, 255, 255, 0.06));
  }
  .palette-pane:last-child {
    border-bottom: none;
  }
}
</style>
