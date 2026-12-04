/**
 * useCommandPalette - 命令面板（Raycast/Spotlight 模式）交互状态机。
 *
 * 职责边界（四层架构）：
 *   - 仅管理面板交互状态：开关、焦点窗格（文件列表 / AI 回答）、键盘导航、条目确认；
 *   - 搜索执行、AI 会话、条目激活动作全部经回调委托给组装层（DIP），
 *     与 useSearch 的意图分流 / AI 兜底链路完全复用；
 *   - 键盘监听仅面板打开期间挂载 window（capture 阶段，抢在页面默认行为之前），
 *     关闭即摘除，对常态页面零干扰。
 *
 * 键盘语义：
 *   - Enter：输入框有未提交的新查询 → 提交搜索（走 useSearch.handleSearchSubmit 意图分流）；
 *            否则激活当前高亮条目（文件/插件/知识库/历史）；
 *   - Tab / Shift+Tab：在「文件列表」与「AI 回答」两个窗格间切换焦点；
 *   - ↑ / ↓：文件窗格内循环移动高亮（AI 窗格内容随流自动滚动，无需手动导航）；
 *   - Esc：关闭面板（清空动作由调用方 onClose 处理：清输入 + 中止 AI 流式 + 清会话）。
 */
import { computed, onScopeDispose, ref, watch } from 'vue'

/** 面板条目（数据 + 激活动作闭包，动作实现在组装层，复用既有 open* 链路） */
export interface PaletteEntry {
  /** file=本地文件 / plugin=插件聚合（网址、笔记）/ knowledge=知识库 / history=搜索历史 */
  kind: 'file' | 'plugin' | 'knowledge' | 'history'
  /** 去重键（v-for key） */
  key: string
  title: string
  subtitle?: string
  activate: () => void
}

/** 焦点窗格：files=左（混合搜索结果）/ ai=右（AI 流式回答） */
export type PalettePane = 'files' | 'ai'

export interface CommandPaletteOptions {
  /** 激活当前高亮条目（Enter 无待提交新查询时） */
  onActivate: (entry: PaletteEntry) => void
  /** 提交搜索（Enter 有待提交新查询时；组装层接 handleSearchSubmit） */
  onSubmit: () => void
  /** 关闭面板（Esc；清空动作由组装层处理） */
  onClose: () => void
  /** 判定 Enter 是否属于「提交新查询」而非「激活条目」 */
  isPendingSubmit: () => boolean
  /** 列表最大可视条目数（默认 8） */
  maxVisible?: number
}

export function useCommandPalette(options: CommandPaletteOptions) {
  const open = ref(false)
  const pane = ref<PalettePane>('files')
  const activeIndex = ref(0)
  const entries = ref<PaletteEntry[]>([])

  const maxVisible = options.maxVisible ?? 8
  /** 面板列表只展示前 N 条（滚动浏览完整结果仍走主结果页） */
  const visibleEntries = computed(() => entries.value.slice(0, maxVisible))

  /** 组装层把结果切片映射为条目后灌入；条目变更时高亮复位到首条 */
  function setActiveEntries(list: PaletteEntry[]) {
    entries.value = list
    activeIndex.value = 0
  }

  function openPalette() {
    pane.value = 'files'
    activeIndex.value = 0
    open.value = true
  }

  function closePalette() {
    open.value = false
  }

  /** Tab：文件列表 ⇄ AI 回答 焦点切换 */
  function switchPane() {
    pane.value = pane.value === 'files' ? 'ai' : 'files'
  }

  /** ↑/↓ 循环移动高亮（仅文件窗格生效） */
  function moveActive(delta: number) {
    if (pane.value !== 'files') return
    const n = visibleEntries.value.length
    if (n === 0) return
    activeIndex.value = (activeIndex.value + delta + n) % n
  }

  /** Enter 分流：有待提交新查询 → 先搜索；否则激活高亮条目 */
  function confirmActive() {
    if (options.isPendingSubmit()) {
      options.onSubmit()
      return
    }
    const entry = visibleEntries.value[activeIndex.value]
    if (entry) options.onActivate(entry)
    else options.onSubmit()
  }

  function onKeydown(e: KeyboardEvent) {
    if (!open.value) return
    if (e.key === 'Escape') {
      e.preventDefault()
      e.stopPropagation()
      options.onClose()
      closePalette()
      return
    }
    if (e.key === 'Tab') {
      e.preventDefault()
      e.stopPropagation()
      switchPane()
      return
    }
    if (e.key === 'ArrowDown') {
      e.preventDefault()
      moveActive(1)
      return
    }
    if (e.key === 'ArrowUp') {
      e.preventDefault()
      moveActive(-1)
      return
    }
    if (e.key === 'Enter') {
      e.preventDefault()
      e.stopPropagation()
      confirmActive()
    }
  }

  // 键盘监听生命周期：仅打开期间挂载（capture 保证先于输入框默认行为与页面快捷键）；
  // flush: 'sync' 保证 openPalette() 后同帧按键即可被接住，无微任务空窗
  watch(open, isOpen => {
    if (isOpen) window.addEventListener('keydown', onKeydown, true)
    else window.removeEventListener('keydown', onKeydown, true)
  }, { flush: 'sync' })
  onScopeDispose(() => window.removeEventListener('keydown', onKeydown, true))

  return {
    open,
    pane,
    activeIndex,
    entries,
    visibleEntries,
    setActiveEntries,
    openPalette,
    closePalette,
    switchPane,
    moveActive,
    confirmActive,
  }
}

export type CommandPaletteReturn = ReturnType<typeof useCommandPalette>
