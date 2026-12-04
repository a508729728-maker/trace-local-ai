<template>
  <section ref="rootEl" class="ai-panel" :class="`ai-panel--${variant}`">
    <!-- 折叠细条（stack 模式收起态）：只保留标题 + 展开/关闭，垂直空间让位给文件列表 -->
    <header v-if="collapsed" class="ai-panel-head ai-panel-head--bar">
      <span class="ai-panel-title">✨ {{ $t('app.aiAnswerTitle') }}</span>
      <div class="ai-panel-tools">
        <button class="ai-panel-btn" :title="$t('app.aiPanelExpand')" @click="$emit('expand')">⌃</button>
        <button class="ai-panel-btn" :title="$t('app.aiPanelClose')" @click="$emit('close')">×</button>
      </div>
    </header>
    <header v-else class="ai-panel-head">
      <span class="ai-panel-title">✨ {{ $t('app.aiAnswerTitle') }}</span>
      <div class="ai-panel-tools">
        <label v-if="showKbSelector && knowledgeBases.length > 0" class="ai-kb-wrap" :title="$t('ai.kbQaLabel')">
          <span class="ai-kb-icon">📚</span>
          <select
            class="ai-kb-select"
            :value="selectedKbId"
            @change="onKbChange"
          >
            <option value="">{{ $t('ai.selectKbPlaceholder') }}</option>
            <option v-for="kb in knowledgeBases" :key="kb.id" :value="kb.id">{{ kb.name }}</option>
          </select>
        </label>
        <button class="ai-panel-btn" :title="$t('ai.refreshKbList')" @click="$emit('refresh-kb')">⟳</button>
        <button class="ai-panel-btn" :title="$t('app.aiPanelClose')" @click="$emit('close')">×</button>
      </div>
    </header>

    <div v-show="!collapsed" class="ai-panel-body">
      <!-- 每个「提问 + 回答」是一个独立区块，轮次之间 32px 间距 -->
      <div
        v-for="(turn, ti) in turns"
        :key="ti"
        class="ai-turn"
        :class="{ 'ai-turn--system': !!turn.system }"
      >
        <!-- 系统消息（纯文本错误提示）单独成块，不与问答气泡混排 -->
        <div
          v-if="turn.system"
          class="ai-bubble-text ai-system-text"
          v-html="formatAIMarkdown(turn.system.content, mediaBaseDirOf(turn.system))"
          @click="handleAIMarkdownClick"
        ></div>

        <template v-else>
          <!-- 用户提问：靠右品牌色气泡 -->
          <div v-if="turn.user" class="ai-row ai-row--user">
            <div class="ai-bubble ai-bubble--user">
              <div
                class="ai-bubble-text"
                v-html="formatAIMarkdown(turn.user.content, mediaBaseDirOf(turn.user))"
                @click="onBubbleClick($event, turn)"
              ></div>
            </div>
          </div>

          <!-- AI 回答：靠左气泡 + 头像锚点 -->
          <div v-if="turn.assistant && hasAssistantBody(turn.assistant)" class="ai-row ai-row--ai">
            <div class="ai-avatar" aria-hidden="true">🤖</div>
            <div class="ai-bubble ai-bubble--ai">
              <div
                v-if="turn.assistant.content"
                class="ai-bubble-text"
                v-html="formatAIMarkdown(turn.assistant.content, mediaBaseDirOf(turn.assistant))"
                @click="onBubbleClick($event, turn)"
              ></div>
              <ThinkingBlock v-if="turn.assistant.reasoning" :content="turn.assistant.reasoning" />
              <!-- 参考来源：胶囊做标题，引用片段直接展开在下方，不折叠、不拉抽屉 -->
              <div v-if="refsOf(turn.assistant).length > 0" class="ai-refs">
                <div class="ai-ref-pill">
                  <span class="ai-ref-pill-icon">📎</span>
                  <span>{{ $t('app.aiRefPill', { count: refsOf(turn.assistant).length }) }}</span>
                </div>
                <div class="ai-ref-list">
                  <div
                    v-for="ref in refsOf(turn.assistant)"
                    :key="ref.index"
                    class="ai-ref-card"
                    :data-ref-index="ref.index + 1"
                    @click="handleRefClick(ref)"
                    @contextmenu.prevent="showRefMenu($event, ref)"
                  >
                    <div class="ai-ref-head">
                      <span class="ai-ref-index">{{ $t('aiMarkdown.refTag', { index: ref.index + 1 }) }}</span>
                      <span class="ai-ref-name">{{ ref.title || getFileBaseName(ref.source_file) }}</span>
                      <span v-if="ref.line_start" class="ai-ref-lines">
                        {{ $t('app.refLines', { start: ref.line_start, end: ref.line_end }) }}
                      </span>
                    </div>
                    <div class="ai-ref-body">
                      <img
                        v-if="refThumbs.get(ref)?.kind === 'image'"
                        class="ai-ref-thumb"
                        :src="refThumbs.get(ref)?.url"
                        alt=""
                      />
                      <span v-else-if="refThumbs.get(ref)" class="ai-ref-thumb ai-ref-thumb--av">
                        {{ refThumbs.get(ref)?.kind === 'video' ? '▶' : '♫' }}
                      </span>
                      <div
                        class="ai-ref-summary"
                        :class="{ 'ai-ref-summary--expanded': isRefExpanded(ti, ref.index) }"
                      >{{ ref.content }}</div>
                    </div>
                    <!-- 长摘要默认 4 行截断，提供展开全文（保修条款等结构化内容不再被拦腰截断） -->
                    <button
                      v-if="(ref.content || '').length > 160"
                      class="ai-ref-expand"
                      type="button"
                      @click.stop="toggleRefExpand(ti, ref.index)"
                    >{{ isRefExpanded(ti, ref.index) ? $t('app.aiRefCollapse') : $t('app.aiRefExpand') }}</button>
                  </div>
                  <div class="ai-refs-hint">{{ $t('app.aiRefHint') }}</div>
                </div>
              </div>
              <!-- 沉淀为 Wiki + 回答反馈（👍/👎，RLHF）：回答气泡底部的次级动作行 -->
              <div v-if="turn.assistant.content" class="ai-sink-row">
                <button
                  class="ai-sink-btn"
                  type="button"
                  :class="{ 'ai-sink-btn--loading': sinkingTurn === ti }"
                  :title="$t('app.wikiSinkHint')"
                  :disabled="sinkBusy"
                  @click="onSinkWiki(turn.assistant, ti)"
                >
                  <span class="ai-sink-glyph" aria-hidden="true">{{ sinkingTurn === ti ? '⏳' : '✨' }}</span>
                  <span>{{ sinkingTurn === ti ? $t('app.wikiSinkRunning') : $t('app.wikiSinkAction') }}</span>
                </button>
                <div class="ai-feedback" @dblclick.stop>
                  <button
                    type="button"
                    class="ai-feedback-btn"
                    :class="{ 'ai-feedback-btn--active': answerFeedback[ti] === 'like' }"
                    :title="$t('app.aiFeedbackLike')"
                    :aria-label="$t('app.aiFeedbackLike')"
                    :aria-pressed="answerFeedback[ti] === 'like'"
                    :disabled="!!answerFeedback[ti]"
                    @click="onAnswerFeedback(ti, 'like')"
                  >👍</button>
                  <button
                    type="button"
                    class="ai-feedback-btn"
                    :class="{ 'ai-feedback-btn--active': answerFeedback[ti] === 'dislike' }"
                    :title="$t('app.aiFeedbackDislike')"
                    :aria-label="$t('app.aiFeedbackDislike')"
                    :aria-pressed="answerFeedback[ti] === 'dislike'"
                    :disabled="!!answerFeedback[ti]"
                    @click="onAnswerFeedback(ti, 'dislike')"
                  >👎</button>
                  <span v-if="feedbackHint[ti]" class="ai-feedback-hint" role="status">
                    {{ feedbackHint[ti] }}
                  </span>
                </div>
              </div>
            </div>
          </div>
        </template>
      </div>

      <!-- 思考中 / 工具执行中：左侧 Loading 气泡（AI 还没出字时才显示） -->
      <div v-if="showTypingBubble" class="ai-row ai-row--ai ai-row--typing">
        <div class="ai-avatar" aria-hidden="true">🤖</div>
        <div class="ai-bubble ai-bubble--ai ai-bubble--typing" :class="{ 'ai-bubble--tool': !!activeTool }">
          <!-- 工具执行中：只展示转圈 + 可读文案，绝不展示工具参数或原始 JSON -->
          <span v-if="activeTool" class="ai-tool-spinner" aria-hidden="true"></span>
          <span v-else class="ai-typing-dots" aria-hidden="true"><i></i><i></i><i></i></span>
          <span class="ai-typing-text">
            {{ activeTool ? activeTool.label : statusText || $t('app.aiThinking') }}
          </span>
        </div>
      </div>
    </div>

    <!-- 参考文件右键菜单（Teleport，坐标是视口坐标） -->
    <Teleport to="body">
      <div
        v-if="menu.visible"
        class="ai-context-menu"
        :style="{ left: menu.x + 'px', top: menu.y + 'px' }"
        @click.stop
      >
        <div class="ai-context-item" @click="menuPreview">{{ $t('app.previewFile') }}</div>
        <div class="ai-context-item" @click="menuOpenFile">{{ $t('app.openFile') }}</div>
        <div class="ai-context-item" @click="menuOpenFolder">{{ $t('app.openFolder') }}</div>
      </div>
    </Teleport>
  </section>
</template>

<script lang="ts" setup>
/**
 * AI 对话面板（纯展示组件，所有主题/入口共用）。
 *
 * 单一职责：渲染消息、引用文件与思考过程，处理引用卡片的打开/预览/右键交互。
 * 会话状态、流式输出、授权与知识库路由由 useAIConversation 持有。
 *
 * 信息层级：一轮「提问 + 回答」是一个独立卡片；提问靠右品牌色气泡，
 * 回答靠左白底气泡；参考来源直接展开在回答气泡底部（胶囊标题 + 引用卡片列表），
 * 不折叠、不拉侧边抽屉。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { OpenFile, OpenFolder } from '../../wailsjs/go/app/SearchService'
import { RecordAnswerFeedback } from '../../wailsjs/go/app/AIService'
import ThinkingBlock from './ThinkingBlock.vue'
import { formatAIMarkdown, handleAIMarkdownClick, getFileBaseName } from '../utils/aiMarkdown'
import { extractFirstMediaRef, resolveMediaSrc } from '../utils/mediaUrl'
import { groupMessagesIntoTurns, type ChatTurn } from '../utils/aiTurns'
import { usePreview } from '../composables/usePreview'
import { isPageAtBottom } from '../utils/scrollFollow'
import type { AIMessage, AIKnowledgeBase } from '../composables/useAIConversation'
import type { Reference } from '../services/knowledgeBaseService'

const props = withDefaults(
  defineProps<{
    messages: AIMessage[]
    loading: boolean
    statusText?: string
    /** 正在执行的工具（仅名字 + 可读文案，用于加载态） */
    activeTool?: { name: string; label: string } | null
    variant?: 'nova' | 'default'
    knowledgeBases?: AIKnowledgeBase[]
    selectedKbId?: string
    showKbSelector?: boolean
    /** 正在沉淀为 Wiki：所有沉淀按钮置灰，防止连续点击重复写入 */
    sinkBusy?: boolean
    /** 折叠为细条（stack 模式收起态）：只渲染标题行，展开/关闭动作上抛（状态归 useSearch，组件不私存） */
    collapsed?: boolean
    /** 定高模式（stack 46vh）：跟随滚动改为面板体内滚动，而非页面级 */
    scrollInternal?: boolean
  }>(),
  {
    statusText: '',
    activeTool: null,
    variant: 'default',
    knowledgeBases: () => [],
    selectedKbId: '',
    showKbSelector: true,
    sinkBusy: false,
    collapsed: false,
    scrollInternal: false,
  }
)

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'expand'): void
  (e: 'refresh-kb'): void
  (e: 'update:selectedKbId', id: string): void
  (e: 'sink-wiki', payload: { content: string; kbId: string }): void
}>()

/** 正在沉淀的那一轮（轮次下标）：按钮切到 Loading 文案，结束后由 sinkBusy 回落清除 */
const sinkingTurn = ref<number | null>(null)

watch(
  () => props.sinkBusy,
  (busy) => {
    if (!busy) sinkingTurn.value = null
  }
)

/**
 * 「沉淀为 Wiki」：把这条 AI 回复交给父组件落库（判重与三选一由 useWikiSink 处理）。
 * 未选知识库时仍上报，由 useWikiSink 统一提示"请先选择一个知识库"并中断；
 * 该分支不进入 Loading，避免按钮一直转圈。
 */
function onSinkWiki(msg: AIMessage, turnIndex: number) {
  const content = (msg.content || '').trim()
  if (!content || props.sinkBusy) return
  const kbId = (props.selectedKbId || '').trim()
  if (!kbId) {
    emit('sink-wiki', { content, kbId: '' })
    return
  }
  sinkingTurn.value = turnIndex
  emit('sink-wiki', { content, kbId })
}

/** 轮次分组：每个区块 = 一次提问 + 一次回答 */
const turns = computed(() => groupMessagesIntoTurns(props.messages))

// ===== AI 回答反馈（RLHF）=====
const { t } = useI18n()
/** 已评价回答：内容指纹 → 赞/踩。同一条回答只能提交一次，不能改选、也不能重复提交。 */
const ratedAnswers = new Map<string, 'like' | 'dislike'>()
const ratedVersion = ref(0)
/** 反馈落库结果提示：轮次下标 → 提示文案（2.5s 后自动消失） */
const feedbackHint = ref<Record<number, string>>({})
let feedbackHintTimer: ReturnType<typeof setTimeout> | null = null

/** 回答内容指纹（纯前端去重标识，不上送、不入库） */
function answerKeyOf(turnIndex: number): string {
  const text = turns.value[turnIndex]?.assistant?.content || ''
  return text ? `${text.length}:${text.slice(0, 64)}` : ''
}

/** 轮次下标 → 已提交的评价（模板据它置灰按钮） */
const answerFeedback = computed<Record<number, 'like' | 'dislike'>>(() => {
  void ratedVersion.value
  const out: Record<number, 'like' | 'dislike'> = {}
  turns.value.forEach((tn, i) => {
    if (!tn.assistant?.content) return
    const hit = ratedAnswers.get(answerKeyOf(i))
    if (hit) out[i] = hit
  })
  return out
})

/** 记录一次回答反馈：本地视觉确认 + 后端聚合计数 + 明确的落库结果提示。
 *  每轮只允许一次：点过之后两个按钮同时置灰，不能改选或重复提交。 */
async function onAnswerFeedback(turnIndex: number, action: 'like' | 'dislike') {
  const key = answerKeyOf(turnIndex)
  if (!key || ratedAnswers.has(key)) return
  ratedAnswers.set(key, action)
  ratedVersion.value++

  let text = ''
  try {
    await RecordAnswerFeedback(action)
    text = t('app.aiFeedbackThanks')
  } catch (err) {
    console.debug('[ai-feedback] 记录失败:', err)
    text = t('app.aiFeedbackFailed')
    // 落库失败不锁定：撤销本地记录，允许用户重试
    ratedAnswers.delete(key)
    ratedVersion.value++
  }

  feedbackHint.value = { ...feedbackHint.value, [turnIndex]: text }
  if (feedbackHintTimer) clearTimeout(feedbackHintTimer)
  feedbackHintTimer = setTimeout(() => {
    feedbackHint.value = {}
    feedbackHintTimer = null
  }, 2500)
}

// ===== 知识库媒体（图片/音频/视频）=====
/** 回复内嵌媒体的基准目录：取第一条带 source_file 的引用所在目录；media/ 前缀的笔记媒体引用不依赖它 */
function mediaBaseDirOf(msg: AIMessage): string {
  const sf = msg.references?.find((r) => r.source_file)?.source_file || ''
  const i = Math.max(sf.lastIndexOf('\\'), sf.lastIndexOf('/'))
  return i > 0 ? sf.slice(0, i) : ''
}

interface RefThumb {
  kind: 'image' | 'video' | 'audio'
  url: string
}

/** 引用卡缩略图：从引用摘要中提取首个媒体引用并解析为同源 /localmedia/ 地址 */
const refThumbs = computed(() => {
  const map = new WeakMap<Reference, RefThumb>()
  for (const msg of props.messages) {
    for (const ref of msg.references || []) {
      const media = extractFirstMediaRef(ref.content || '')
      if (!media || !media.kind) continue
      const sf = ref.source_file || ''
      const i = Math.max(sf.lastIndexOf('\\'), sf.lastIndexOf('/'))
      const url = resolveMediaSrc(media.src, i > 0 ? sf.slice(0, i) : '')
      if (!url) continue
      map.set(ref, { kind: media.kind, url })
    }
  }
  return map
})

/** 引用摘要展开状态：长文本默认 4 行截断，点击展开全文（键 = 轮次:引用序号） */
const expandedRefKeys = ref<Set<string>>(new Set())

function isRefExpanded(turnIndex: number, refIndex: number): boolean {
  return expandedRefKeys.value.has(`${turnIndex}:${refIndex}`)
}

function toggleRefExpand(turnIndex: number, refIndex: number) {
  const key = `${turnIndex}:${refIndex}`
  const next = new Set(expandedRefKeys.value)
  if (next.has(key)) next.delete(key)
  else next.add(key)
  expandedRefKeys.value = next
}

/** 面板根节点：scrollInternal 模式下用于定位内部滚动容器 */
const rootEl = ref<HTMLElement | null>(null)

/**
 * 跟随滚动：默认页面级（面板高度由内容决定、一直向下生长，新内容落在视口之外）；
 * scrollInternal（stack 定高 46vh）时页面高度恒定，改为面板体内跟随，
 * 防止流式输出被裁在可视区之下。仅在已贴底时跟随；用户上滑阅读历史时停止。
 */
watch(
  () =>
    [
      props.messages.length,
      props.messages[props.messages.length - 1]?.content,
      props.loading,
      props.statusText,
    ] as const,
  async () => {
    if (props.scrollInternal) {
      const body = rootEl.value?.querySelector<HTMLElement>('.ai-panel-body')
      if (!body) return
      const nearBottom = body.scrollHeight - body.scrollTop - body.clientHeight < 64
      await nextTick()
      if (nearBottom) body.scrollTop = body.scrollHeight
      return
    }
    const follow = isPageAtBottom(
      window.scrollY,
      window.innerHeight,
      document.documentElement.scrollHeight
    )
    await nextTick()
    if (!follow) return
    window.scrollTo({ top: document.documentElement.scrollHeight })
  },
  { flush: 'post' }
)

function onKbChange(e: Event) {
  emit('update:selectedKbId', (e.target as HTMLSelectElement).value)
}

/** 取某条回答的引用（无引用时返回空数组，模板可安全遍历） */
function refsOf(msg: AIMessage): Reference[] {
  return msg.references || []
}

/** 回答是否有可渲染内容：流式占位期间内容为空，此时不应渲染空气泡 */
function hasAssistantBody(msg: AIMessage): boolean {
  return !!(msg.content || msg.reasoning) || refsOf(msg).length > 0
}

/**
 * 是否展示「正在思考中」气泡：仅在 AI 还没有任何可见内容时出现，
 * 首字到达后立刻让位给真实气泡，避免与流式正文重复。
 */
const showTypingBubble = computed(() => {
  if (!props.loading) return false
  // 工具执行中始终展示加载态（即使已有正文，也要让用户看到正在检索）
  if (props.activeTool) return true
  const last = turns.value[turns.value.length - 1]
  if (!last) return true
  if (last.user && !last.assistant) return true
  return last.assistant ? !hasAssistantBody(last.assistant) : false
})

// ===== 参考来源（直接展开在回答气泡底部） =====
/**
 * 滚动并高亮本轮中的指定引用卡片（正文 [来源N] 标签的落点）。
 * 引用列表已直接展开在回答下方，按轮次区块内定位，避免多轮引用同序号时跳错卡片。
 */
async function highlightRef(turnEl: HTMLElement | null, index: number) {
  await nextTick()
  const el = turnEl?.querySelector<HTMLElement>(`.ai-ref-card[data-ref-index="${index}"]`)
  if (!el) return
  el.scrollIntoView({ behavior: 'smooth', block: 'center' })
  el.classList.add('ref-card-highlight')
  setTimeout(() => el.classList.remove('ref-card-highlight'), 2000)
}

/**
 * 气泡内点击代理：文件链接仍走公共逻辑；[来源N] 标签滚动定位到本轮展开的引用卡片。
 */
function onBubbleClick(e: MouseEvent, turn: ChatTurn<AIMessage>) {
  const turnEl = (e.currentTarget as HTMLElement | null)?.closest('.ai-turn')
  void handleAIMarkdownClick(e, {
    onRefTag: (index) => {
      void highlightRef(turnEl, index)
    },
  })
}

// ===== 参考文件交互 =====
/** 预览统一走全局单例（弹层由 App.vue 的 PreviewHost 渲染，与搜索结果/知识库同一套） */
const preview = usePreview()
const menu = ref({ visible: false, x: 0, y: 0, ref: null as Reference | null })

/** 从引用内容中兜底提取文件路径（source_file 缺失时使用） */
function extractRefPath(ref: Reference | null): string | null {
  const content = ref?.content || ''
  const winMatch = content.match(/[A-Za-z]:\\[^\s,;，；]+/)?.[0]
  if (winMatch) return winMatch.replace(/[,，;；:：]+$/, '')
  const unixMatch = content.match(/\/[^\s,;，；]+\.[a-zA-Z0-9]+/)?.[0]
  if (unixMatch) return unixMatch.replace(/[,，;；:：]+$/, '')
  return null
}

function refPath(ref: Reference | null): string | null {
  return ref?.source_file || extractRefPath(ref)
}

function openPreview(path: string) {
  void preview.openFile(path, getFileBaseName(path))
}

/** 单击参考文件卡片：直接打开，失败回退到预览 */
async function handleRefClick(ref: Reference) {
  const path = refPath(ref)
  if (!path) return
  try {
    await OpenFile(path)
  } catch (err) {
    console.error('Failed to open ref file:', err)
    openPreview(path)
  }
}

function showRefMenu(e: MouseEvent, ref: Reference) {
  menu.value = { visible: true, x: e.clientX, y: e.clientY, ref }
}

function closeMenu() {
  menu.value.visible = false
}

async function menuOpenFile() {
  const path = refPath(menu.value.ref)
  closeMenu()
  if (!path) return
  try {
    await OpenFile(path)
  } catch (err) {
    console.error('Failed to open ref file:', err)
  }
}

function menuPreview() {
  const path = refPath(menu.value.ref)
  closeMenu()
  if (!path) return
  openPreview(path)
}

async function menuOpenFolder() {
  const path = refPath(menu.value.ref)
  closeMenu()
  if (!path) return
  try {
    await OpenFolder(path)
  } catch (err) {
    console.error('Failed to open ref folder:', err)
  }
}

/** Esc 关闭右键菜单 */
function onKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape') closeMenu()
}

onMounted(() => {
  document.addEventListener('click', closeMenu)
  document.addEventListener('keydown', onKeydown)
  // 首次打开面板时按需拉取知识库列表（插件未运行时上层静默降级为空列表）
  if (props.showKbSelector && props.knowledgeBases.length === 0) emit('refresh-kb')
})
onBeforeUnmount(() => {
  document.removeEventListener('click', closeMenu)
  document.removeEventListener('keydown', onKeydown)
  if (feedbackHintTimer) clearTimeout(feedbackHintTimer)
})
</script>

<style scoped>
.ai-panel {
  display: flex;
  flex-direction: column;
  width: 100%;
  /* 宿主容器（如首页 .home-content）可能是居中排版，面板内部必须强制左对齐 */
  text-align: left;
  /* 高度由内容决定：对话越长面板越往下生长（瀑布式），不设上限、不做内部滚动 */
  border-radius: 14px;
  background: var(--bg-card);
  border: 1px solid var(--border-primary);
  box-shadow: var(--shadow-card);
  overflow: hidden;
}

.ai-panel-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 8px 12px;
  border-bottom: 1px solid var(--border-primary);
  background: var(--bg-secondary);
}

.ai-panel-title {
  font-size: 13px;
  font-weight: 600;
  color: var(--text-primary);
}

.ai-panel-tools {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.ai-kb-wrap {
  display: flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
}

.ai-kb-icon {
  font-size: 12px;
}

.ai-kb-select {
  max-width: 160px;
  height: 24px;
  padding: 0 4px;
  font-size: 12px;
  color: var(--text-secondary);
  background: var(--bg-input);
  border: 1px solid var(--border-primary);
  border-radius: 4px;
  outline: none;
}

.ai-panel-btn {
  flex-shrink: 0;
  width: 24px;
  height: 24px;
  border: none;
  border-radius: 4px;
  background: transparent;
  color: var(--text-muted);
  font-size: 14px;
  line-height: 1;
  cursor: pointer;
  transition: all 0.2s;
}

.ai-panel-btn:hover {
  color: var(--primary-color);
  background: var(--primary-light);
}

.ai-panel-body {
  padding: 16px;
}

/* ===== 轮次区块：一轮「提问 + 回答」的视觉容器 ===== */
.ai-turn {
  padding: 14px;
  border: 1px solid var(--border-primary);
  border-radius: 14px;
  background: var(--bg-secondary);
}

/* 轮次之间的呼吸感：滚动时能一眼分清上一问与新问 */
.ai-turn + .ai-turn {
  margin-top: 32px;
}

.ai-turn--system {
  background: rgba(255, 77, 79, 0.06);
  border-color: rgba(255, 77, 79, 0.25);
}

/* ===== 行布局：提问靠右，回答靠左 ===== */
.ai-row {
  display: flex;
  align-items: flex-start;
  gap: 8px;
}

.ai-row + .ai-row {
  margin-top: 12px;
}

.ai-row--user {
  justify-content: flex-end;
}

.ai-row--ai {
  justify-content: flex-start;
}

.ai-avatar {
  flex-shrink: 0;
  width: 26px;
  height: 26px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border-radius: 50%;
  font-size: 14px;
  line-height: 1;
  background: var(--bg-card);
  border: 1px solid var(--border-primary);
}

/* ===== 气泡 ===== */
.ai-bubble {
  min-width: 0;
  border-radius: 12px;
  font-size: 13px;
  line-height: 1.6;
  color: var(--text-primary);
}

.ai-bubble--user {
  max-width: 75%;
  padding: 8px 12px;
  background: var(--primary-color);
  color: #fff;
  /* 右上角收窄形成小尾巴，读起来像"我发出去的消息" */
  border-top-right-radius: 4px;
  box-shadow: 0 1px 3px rgba(0, 0, 0, 0.12);
}

.ai-bubble--ai {
  flex: 1;
  max-width: 95%;
  padding: 10px 12px;
  background: var(--bg-card);
  border: 1px solid var(--border-primary);
  border-top-left-radius: 4px;
  box-shadow: 0 1px 2px rgba(0, 0, 0, 0.04);
}

.ai-row--typing {
  margin-top: 12px;
}

.ai-turn + .ai-row--typing {
  margin-top: 32px;
}

.ai-bubble--typing {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 12px;
  color: var(--text-muted);
}

.ai-typing-text {
  min-width: 0;
}

/* 工具执行中：旋转指示器，替代原始工具调用 JSON 的展示 */
.ai-tool-spinner {
  flex: 0 0 auto;
  width: 11px;
  height: 11px;
  border-radius: 50%;
  border: 2px solid currentColor;
  border-top-color: transparent;
  animation: ai-tool-spin 0.8s linear infinite;
}

@keyframes ai-tool-spin {
  to { transform: rotate(360deg); }
}

/* 三点跳动：纯 CSS，无额外依赖 */
.ai-typing-dots {
  display: inline-flex;
  align-items: center;
  gap: 3px;
}

.ai-typing-dots i {
  width: 5px;
  height: 5px;
  border-radius: 50%;
  background: currentColor;
  opacity: 0.35;
  animation: ai-dot 1.2s infinite ease-in-out;
}

.ai-typing-dots i:nth-child(2) { animation-delay: 0.15s; }
.ai-typing-dots i:nth-child(3) { animation-delay: 0.3s; }

@keyframes ai-dot {
  0%, 60%, 100% { opacity: 0.3; transform: translateY(0); }
  30% { opacity: 1; transform: translateY(-2px); }
}

.ai-bubble-text {
  word-break: break-word;
  line-height: 1.6;
}

/* ===== Markdown 渲染（v-html 注入内容需 :deep 穿透 scoped） ===== */
.ai-bubble-text :deep(p) {
  margin: 0 0 6px;
}

.ai-bubble-text :deep(p:last-child) {
  margin-bottom: 0;
}

.ai-bubble-text :deep(h1),
.ai-bubble-text :deep(h2),
.ai-bubble-text :deep(h3),
.ai-bubble-text :deep(h4) {
  margin: 10px 0 4px;
  font-weight: 600;
  color: var(--text-primary);
}

.ai-bubble-text :deep(h1) { font-size: 16px; }
.ai-bubble-text :deep(h2) { font-size: 15px; }
.ai-bubble-text :deep(h3) { font-size: 14px; }
.ai-bubble-text :deep(h4) { font-size: 13px; }

.ai-bubble-text :deep(ul),
.ai-bubble-text :deep(ol) {
  margin: 4px 0 8px;
  padding-left: 20px;
}

.ai-bubble-text :deep(li) {
  margin: 2px 0;
  line-height: 1.6;
}

.ai-bubble-text :deep(code) {
  padding: 1px 5px;
  border-radius: 3px;
  background: var(--bg-secondary);
  color: var(--primary-color);
  font-family: 'Consolas', 'Monaco', monospace;
  font-size: 12px;
}

/* 代码块在气泡内横向滚动，绝不撑破气泡宽度 */
.ai-bubble-text :deep(pre) {
  margin: 8px 0;
  padding: 10px 12px;
  border: 1px solid var(--border-primary);
  border-radius: 8px;
  background: var(--bg-secondary);
  max-width: 100%;
  overflow-x: auto;
}

.ai-bubble-text :deep(pre code) {
  padding: 0;
  background: transparent;
  color: var(--text-primary);
}

.ai-bubble-text :deep(a) {
  color: var(--primary-color);
}

.ai-bubble-text :deep(blockquote) {
  margin: 6px 0;
  padding: 2px 10px;
  border-left: 3px solid var(--border-primary);
  color: var(--text-secondary);
}

/* 表格固定布局自适应气泡宽度，长单元格换行而不是溢出 */
.ai-bubble-text :deep(table) {
  margin: 8px 0;
  width: 100%;
  max-width: 100%;
  table-layout: fixed;
  border-collapse: collapse;
  font-size: 12px;
}

.ai-bubble-text :deep(th),
.ai-bubble-text :deep(td) {
  padding: 4px 8px;
  border: 1px solid var(--border-primary);
  word-break: break-word;
  overflow-wrap: anywhere;
}

.ai-bubble-text :deep(hr) {
  margin: 10px 0;
  border: none;
  border-top: 1px solid var(--border-primary);
}

/* [来源N] 引用标签与文件路径链接（formatAIMarkdown 注入） */
.ai-bubble-text :deep(.ref-tag) {
  padding: 1px 4px;
  border-radius: 3px;
  background: var(--primary-light);
  color: var(--primary-color);
  font-weight: 600;
  cursor: pointer;
  transition: background 0.2s ease;
}

.ai-bubble-text :deep(.ref-tag:hover) {
  background: var(--border-accent);
}

.ai-bubble-text :deep(.file-path-link) {
  color: var(--primary-color);
  cursor: pointer;
  border-bottom: 1px dashed var(--primary-color);
}

.ai-bubble-text :deep(.file-path-link:hover) {
  border-bottom-style: solid;
}

/* 架构辅助回答的来源标签（待确认 / 通用知识） */
.ai-bubble-text :deep(.arch-tag) {
  padding: 0 4px;
  border-radius: 3px;
  font-size: 12px;
  color: var(--text-muted);
  background: var(--bg-secondary);
}

/* ===== 用户气泡内反色：品牌底上所有内容一律白字，代码块用半透明白 ===== */
.ai-bubble--user .ai-bubble-text,
.ai-bubble--user .ai-bubble-text :deep(p),
.ai-bubble--user .ai-bubble-text :deep(li),
.ai-bubble--user .ai-bubble-text :deep(h1),
.ai-bubble--user .ai-bubble-text :deep(h2),
.ai-bubble--user .ai-bubble-text :deep(h3),
.ai-bubble--user .ai-bubble-text :deep(h4),
.ai-bubble--user .ai-bubble-text :deep(strong),
.ai-bubble--user .ai-bubble-text :deep(em) {
  color: #fff;
}

.ai-bubble--user .ai-bubble-text :deep(code) {
  background: rgba(255, 255, 255, 0.22);
  color: #fff;
}

.ai-bubble--user .ai-bubble-text :deep(pre) {
  background: rgba(255, 255, 255, 0.14);
  border-color: rgba(255, 255, 255, 0.32);
}

.ai-bubble--user .ai-bubble-text :deep(pre code) {
  background: transparent;
  color: #fff;
}

.ai-bubble--user .ai-bubble-text :deep(a) {
  color: #fff;
  text-decoration: underline;
}

.ai-bubble--user .ai-bubble-text :deep(blockquote) {
  border-left-color: rgba(255, 255, 255, 0.5);
  color: rgba(255, 255, 255, 0.92);
}

.ai-bubble--user .ai-bubble-text :deep(table) {
  color: #fff;
}

.ai-bubble--user .ai-bubble-text :deep(th),
.ai-bubble--user .ai-bubble-text :deep(td) {
  border-color: rgba(255, 255, 255, 0.35);
  color: #fff;
}

.ai-bubble--user .ai-bubble-text :deep(hr) {
  border-top-color: rgba(255, 255, 255, 0.35);
}

.ai-bubble--user .ai-bubble-text :deep(.ref-tag) {
  background: rgba(255, 255, 255, 0.22);
  color: #fff;
}

.ai-bubble--user .ai-bubble-text :deep(.file-path-link) {
  color: #fff;
  border-bottom-color: rgba(255, 255, 255, 0.7);
}

/* ===== 引用来源：胶囊标题 + 直接展开的引用列表 ===== */
.ai-refs {
  margin-top: 10px;
}

.ai-ref-pill {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 4px 10px;
  border: 1px solid var(--border-primary);
  border-radius: 999px;
  background: var(--bg-secondary);
  color: var(--text-secondary);
  font-size: 12px;
  line-height: 1.4;
}

.ai-ref-pill-icon {
  font-size: 11px;
}

.ai-ref-list {
  margin-top: 8px;
}

.ai-refs-hint {
  font-size: 11px;
  color: var(--text-muted);
}

.ai-system-text {
  color: #cf1322;
}

.ai-ref-card {
  padding: 8px 10px;
  margin-bottom: 8px;
  border: 1px solid var(--border-primary);
  border-radius: 8px;
  background: var(--bg-secondary);
  cursor: pointer;
  transition: all 0.2s;
}

.ai-ref-card:hover {
  border-color: var(--primary-color);
}

.ai-ref-card.ref-card-highlight {
  border-color: var(--primary-color);
  box-shadow: 0 0 0 2px var(--border-accent);
}

.ai-ref-head {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 4px;
}

.ai-ref-index {
  flex-shrink: 0;
  font-size: 11px;
  font-weight: 600;
  color: var(--primary-color);
}

.ai-ref-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: 12px;
  color: var(--text-primary);
}

.ai-ref-lines {
  flex-shrink: 0;
  font-size: 11px;
  color: var(--text-muted);
}

.ai-ref-summary {
  font-size: 12px;
  line-height: 1.55;
  color: var(--text-secondary);
  display: -webkit-box;
  -webkit-line-clamp: 4;
  -webkit-box-orient: vertical;
  overflow: hidden;
}

.ai-ref-summary--expanded {
  display: block;
  -webkit-line-clamp: unset;
  overflow: visible;
}

.ai-ref-expand {
  display: block;
  margin-left: auto;
  margin-top: 2px;
  background: none;
  border: none;
  padding: 0;
  font-size: 11px;
  color: var(--primary-color);
  cursor: pointer;
}

.ai-ref-expand:hover {
  color: var(--primary-hover);
  text-decoration: underline;
}

.ai-ref-body {
  display: flex;
  align-items: flex-start;
  gap: 8px;
}

.ai-ref-body .ai-ref-summary {
  flex: 1;
  min-width: 0;
}

.ai-ref-thumb {
  flex-shrink: 0;
  width: 56px;
  height: 42px;
  object-fit: cover;
  border-radius: 4px;
  border: 1px solid var(--border-primary);
}

.ai-ref-thumb--av {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  font-size: 15px;
  color: var(--text-muted);
  background: var(--bg-card);
}

.ai-context-menu {
  position: fixed;
  z-index: 3300;
  min-width: 140px;
  padding: 4px;
  border-radius: 8px;
  background: var(--bg-card);
  border: 1px solid var(--border-primary);
  box-shadow: var(--shadow-card);
}

.ai-context-item {
  padding: 7px 10px;
  font-size: 13px;
  color: var(--text-primary);
  border-radius: 4px;
  cursor: pointer;
}

.ai-context-item:hover {
  background: var(--bg-secondary);
}

/* ===== Nova 主题（深色玻璃拟态）===== */
.ai-panel--nova {
  max-width: 680px;
  margin-bottom: 14px;
  background: rgba(10, 20, 22, 0.55);
  border-color: rgba(53, 224, 192, 0.2);
  box-shadow: 0 8px 40px rgba(0, 0, 0, 0.45);
  backdrop-filter: blur(16px);
  scrollbar-color: rgba(53, 224, 192, 0.4) transparent;
}

.ai-panel--nova .ai-panel-head {
  background: transparent;
  border-bottom-color: rgba(53, 224, 192, 0.16);
}

.ai-panel--nova .ai-panel-title,
.ai-panel--nova .ai-bubble,
.ai-panel--nova .ai-bubble-text {
  color: #e8f6f3;
}

.ai-panel--nova .ai-turn {
  background: rgba(255, 255, 255, 0.03);
  border-color: rgba(53, 224, 192, 0.16);
}

.ai-panel--nova .ai-turn--system {
  background: rgba(255, 77, 79, 0.08);
  border-color: rgba(255, 77, 79, 0.3);
}

.ai-panel--nova .ai-avatar {
  background: rgba(53, 224, 192, 0.12);
  border-color: rgba(53, 224, 192, 0.3);
}

.ai-panel--nova .ai-bubble--ai {
  background: rgba(255, 255, 255, 0.06);
  border-color: rgba(53, 224, 192, 0.18);
  box-shadow: none;
}

.ai-panel--nova .ai-bubble--user {
  background: linear-gradient(135deg, #35e0c0, #22a894);
  color: #04110e;
  box-shadow: 0 2px 10px rgba(53, 224, 192, 0.25);
}

.ai-panel--nova .ai-bubble--user .ai-bubble-text,
.ai-panel--nova .ai-bubble--user .ai-bubble-text :deep(p),
.ai-panel--nova .ai-bubble--user .ai-bubble-text :deep(li),
.ai-panel--nova .ai-bubble--user .ai-bubble-text :deep(h1),
.ai-panel--nova .ai-bubble--user .ai-bubble-text :deep(h2),
.ai-panel--nova .ai-bubble--user .ai-bubble-text :deep(h3),
.ai-panel--nova .ai-bubble--user .ai-bubble-text :deep(h4),
.ai-panel--nova .ai-bubble--user .ai-bubble-text :deep(strong) {
  color: #04110e;
}

.ai-panel--nova .ai-bubble--user .ai-bubble-text :deep(code) {
  background: rgba(4, 17, 14, 0.14);
  color: #04110e;
}

.ai-panel--nova .ai-bubble--user .ai-bubble-text :deep(pre) {
  background: rgba(4, 17, 14, 0.1);
  border-color: rgba(4, 17, 14, 0.22);
}

.ai-panel--nova .ai-bubble--user .ai-bubble-text :deep(pre code) {
  background: transparent;
  color: #04110e;
}

.ai-panel--nova .ai-bubble--user .ai-bubble-text :deep(a) {
  color: #04110e;
}

.ai-panel--nova .ai-bubble--user .ai-bubble-text :deep(th),
.ai-panel--nova .ai-bubble--user .ai-bubble-text :deep(td) {
  border-color: rgba(4, 17, 14, 0.22);
  color: #04110e;
}

.ai-panel--nova .ai-panel-btn {
  color: #6d8f89;
}

.ai-panel--nova .ai-panel-btn:hover {
  color: #7ff0da;
  background: rgba(53, 224, 192, 0.15);
}

.ai-panel--nova .ai-kb-select {
  color: #d8f5ef;
  background: rgba(255, 255, 255, 0.06);
  border-color: rgba(53, 224, 192, 0.25);
}

.ai-panel--nova .ai-bubble--typing {
  color: #7ff0da;
}

.ai-panel--nova .ai-ref-pill {
  background: rgba(255, 255, 255, 0.06);
  border-color: rgba(53, 224, 192, 0.25);
  color: rgba(216, 245, 239, 0.75);
}

.ai-panel--nova .ai-refs-hint {
  color: rgba(216, 245, 239, 0.6);
}

.ai-panel--nova .ai-ref-card {
  background: rgba(255, 255, 255, 0.04);
  border-color: rgba(53, 224, 192, 0.2);
}

.ai-panel--nova .ai-ref-name {
  color: #e8f6f3;
}

.ai-panel--nova .ai-ref-summary,
.ai-panel--nova .ai-ref-lines {
  color: rgba(216, 245, 239, 0.65);
}

.ai-panel--nova .ai-ref-index {
  color: #7ff0da;
}

.ai-panel--nova .ai-ref-thumb--av {
  color: #7ff0da;
  background: rgba(255, 255, 255, 0.06);
}

.ai-panel--nova .ai-ref-card.ref-card-highlight {
  box-shadow: 0 0 0 2px rgba(53, 224, 192, 0.35);
}

/* Nova 深色底下的 Markdown 反色（正文 v-html 内容） */
.ai-panel--nova .ai-bubble-text :deep(h1),
.ai-panel--nova .ai-bubble-text :deep(h2),
.ai-panel--nova .ai-bubble-text :deep(h3),
.ai-panel--nova .ai-bubble-text :deep(h4) {
  color: #e8f6f3;
}

.ai-panel--nova .ai-bubble-text :deep(code) {
  background: rgba(127, 240, 218, 0.12);
  color: #7ff0da;
}

.ai-panel--nova .ai-bubble-text :deep(pre) {
  background: rgba(0, 0, 0, 0.35);
  border-color: rgba(53, 224, 192, 0.15);
}

.ai-panel--nova .ai-bubble-text :deep(pre code) {
  color: #c8f7ee;
}

.ai-panel--nova .ai-bubble-text :deep(a) {
  color: #7ff0da;
}

.ai-panel--nova .ai-bubble-text :deep(blockquote) {
  border-left-color: rgba(53, 224, 192, 0.4);
  color: rgba(232, 246, 243, 0.75);
}

.ai-panel--nova .ai-bubble-text :deep(th),
.ai-panel--nova .ai-bubble-text :deep(td) {
  border-color: rgba(53, 224, 192, 0.25);
}

.ai-panel--nova .ai-bubble-text :deep(hr) {
  border-top-color: rgba(53, 224, 192, 0.25);
}

.ai-panel--nova .ai-bubble-text :deep(.ref-tag) {
  background: rgba(53, 224, 192, 0.12);
  color: #7ff0da;
}

.ai-panel--nova .ai-bubble-text :deep(.ref-tag:hover) {
  background: rgba(53, 224, 192, 0.25);
}

.ai-panel--nova .ai-bubble-text :deep(.file-path-link) {
  color: #7ff0da;
  border-bottom-color: rgba(127, 240, 218, 0.6);
}

.ai-panel--nova .ai-bubble-text :deep(.arch-tag) {
  background: rgba(255, 255, 255, 0.06);
  color: rgba(216, 245, 239, 0.6);
}

/* 「沉淀为 Wiki」幽灵按钮：参考来源旁的次级动作，不抢正文视觉权重 */
.ai-sink-row {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 12px;
  margin-top: 10px;
}

/* AI 回答反馈（👍/👎）：回答气泡右下角，弱显、悬停增强 */
.ai-feedback {
  display: flex;
  align-items: center;
  gap: 4px;
  opacity: 0.75;
  transition: opacity 0.2s ease;
}

.ai-feedback-hint {
  margin-left: 4px;
  font-size: 12px;
  color: var(--text-tertiary, #8a8f99);
  animation: ai-feedback-hint-in 0.2s ease;
}

@keyframes ai-feedback-hint-in {
  from { opacity: 0; transform: translateX(-2px); }
  to { opacity: 1; transform: translateX(0); }
}

.ai-sink-row:hover .ai-feedback {
  opacity: 1;
}

.ai-feedback-btn {
  appearance: none;
  border: 1px solid transparent;
  background: transparent;
  border-radius: 6px;
  padding: 2px 6px;
  font-size: 13px;
  line-height: 1.4;
  cursor: pointer;
  filter: grayscale(0.6);
  transition: all 0.15s ease;
}

.ai-feedback-btn:hover {
  background: rgba(0, 0, 0, 0.04);
  filter: grayscale(0);
}

.ai-feedback-btn--active {
  border-color: rgba(47, 107, 255, 0.45);
  background: rgba(47, 107, 255, 0.08);
  filter: grayscale(0);
}

/* 已评价：另一项置灰不可再点（每轮只允许一次，不能改选） */
.ai-feedback-btn:disabled {
  cursor: default;
}

.ai-feedback-btn:disabled:not(.ai-feedback-btn--active) {
  opacity: 0.4;
}

.ai-feedback-btn:disabled:hover {
  background: transparent;
  filter: grayscale(0.6);
}

.ai-feedback-btn--active:disabled:hover {
  background: rgba(47, 107, 255, 0.08);
  filter: grayscale(0);
}

/* nova 变体（深色底）：反馈按钮的悬停/激活底色随之调整 */
.ai-panel--nova .ai-feedback-btn:hover {
  background: rgba(255, 255, 255, 0.08);
}

.ai-panel--nova .ai-feedback-btn--active {
  border-color: rgba(216, 245, 239, 0.45);
  background: rgba(216, 245, 239, 0.1);
}

.ai-panel--nova .ai-feedback-btn:disabled:hover {
  background: transparent;
}

.ai-panel--nova .ai-feedback-btn--active:disabled:hover {
  background: rgba(216, 245, 239, 0.1);
}

.ai-sink-btn {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 4px 10px;
  font-size: 12px;
  color: #6b7a8c;
  background: transparent;
  border: 1px dashed rgba(107, 122, 140, 0.4);
  border-radius: 999px;
  cursor: pointer;
  transition: color 0.15s ease, border-color 0.15s ease, background 0.15s ease;
}

.ai-sink-btn:hover {
  color: #2f6bff;
  border-color: rgba(47, 107, 255, 0.55);
  background: rgba(47, 107, 255, 0.06);
}

/* Loading 态：写入期间置灰并屏蔽点击，防止连续点击重复沉淀 */
.ai-sink-btn--loading,
.ai-sink-btn:disabled {
  color: #8a97a8;
  border-color: rgba(107, 122, 140, 0.35);
  background: rgba(107, 122, 140, 0.08);
  cursor: progress;
}

.ai-sink-btn:disabled:hover {
  color: #8a97a8;
  border-color: rgba(107, 122, 140, 0.35);
  background: rgba(107, 122, 140, 0.08);
}

.ai-panel--nova .ai-sink-btn {
  color: rgba(216, 245, 239, 0.72);
  border-color: rgba(127, 240, 218, 0.35);
}

.ai-panel--nova .ai-sink-btn:hover {
  color: #7ff0da;
  border-color: rgba(127, 240, 218, 0.7);
  background: rgba(53, 224, 192, 0.12);
}

.ai-panel--nova .ai-sink-btn--loading,
.ai-panel--nova .ai-sink-btn:disabled,
.ai-panel--nova .ai-sink-btn:disabled:hover {
  color: rgba(216, 245, 239, 0.45);
  border-color: rgba(127, 240, 218, 0.2);
  background: rgba(53, 224, 192, 0.06);
}
</style>
