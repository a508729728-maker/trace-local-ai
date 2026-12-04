/**
 * useSearch 阶段级单测（重构回归保障）。
 *
 * 覆盖搜索状态机的 5 个关键行为约束（拆分前后必须逐字等价）：
 *   1. 300ms 防抖（immediate 提交 0ms 立即执行）
 *   2. 智能分流三分支：unknown→纯搜索 / AI意图+可用→双发 / AI意图+不可用→本地兜底
 *   3. search:results-augment 事件：文件按 path 去重、条目按 type|payload 去重、
 *      加载中暂存（知识条目）/丢弃（文件）、异 query 丢弃
 *   4. goToPage：offset 分页、保留知识库条目、兜底模式继承 forceLocal
 *   5. 看门狗：Promise 永不 settle 时 5s+1.5s 强制失败并给出提示
 *
 * 依赖隔离：searchGateway / intentService / knowledgeBaseService 全部 mock，
 * AI 会话经 SearchAIBridge 桥注入（与生产组装层一致）。
 */

import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { defineComponent, nextTick, ref } from 'vue'
import { useSearch, type UseSearchReturn } from './useSearch'
import { usePreview } from './usePreview'
import { searchGateway } from '../services/searchGateway'
import { classifyIntent } from '../services/intentService'
import type { AIMessage } from './useAIConversation'
import type { FileResult, MediaCard, PluginItem, ResultsAugmentPayload } from '../services/searchGateway'

// ===== 模块 mock（factory 必须自包含，不可引用外部变量） =====

vi.mock('../services/searchGateway', () => {
  const ok = (data: Record<string, unknown> = {}) =>
    Promise.resolve({ code: 0, msg: '', data, took: 0 })
  return {
    searchGateway: {
      buildSearchRequest: vi.fn((p: Record<string, unknown>) => ({ __req: p })),
      search: vi.fn(() => ok({ files: [], items: [], total: 0 })),
      searchMedia: vi.fn(() => ok({ items: [], total: 0, degraded: false, info: '', took: 0 })),
      getHistory: vi.fn(() => Promise.resolve([])),
      removeHistory: vi.fn(() => Promise.resolve()),
      clearHistory: vi.fn(() => Promise.resolve()),
      openFile: vi.fn(() => Promise.resolve()),
      openFolder: vi.fn(() => Promise.resolve()),
      copyPath: vi.fn(() => Promise.resolve('C:\\a.txt')),
      copyFileName: vi.fn(() => Promise.resolve('a.txt')),
      activateSearchItem: vi.fn(() => Promise.resolve()),
      getIndexStatus: vi.fn(() =>
        Promise.resolve({
          is_built: true,
          total_files: 10,
          rebuild_status: 'ok',
          error_message: '',
          pushed_sites: 0,
        })
      ),
      forceRebuild: vi.fn(() => Promise.resolve()),
      canPreview: vi.fn(() => Promise.resolve(false)),
      getPreviewData: vi.fn(() =>
        Promise.resolve({
          can_preview: true,
          category: 'text',
          mime_type: 'text/plain',
          content: '预览内容',
          name: 'a.txt',
          size: 10,
        })
      ),
      getKnowledgePreview: vi.fn(() =>
        Promise.resolve({
          can_preview: true,
          category: 'markdown',
          mime_type: 'text/markdown;charset=utf-8',
          content: '# 知识库正文',
          name: 'KB命中',
          size: 12,
        })
      ),
      getNotePreview: vi.fn(() =>
        Promise.resolve({
          can_preview: true,
          category: 'markdown',
          mime_type: 'text/markdown;charset=utf-8',
          content: '- [ ] 待办',
          name: '笔记标题',
          size: 8,
        })
      ),
      selectFile: vi.fn(() => Promise.resolve('')),
      clipboardSetText: vi.fn(() => Promise.resolve(true)),
      onResultsAugment: vi.fn(),
      offResultsAugment: vi.fn(),
      triggerVectorLLMHealth: vi.fn(() => Promise.resolve('{"code":0,"status":"ok"}')),
      // 隐式反馈一期新增网关方法（缺 mock 会让 executeSearch 同步抛错、请求发不出去）
      recordSearchEvent: vi.fn(() => Promise.resolve()),
      recordResultFeedback: vi.fn(() => Promise.resolve()),
      getResultBiasConfig: vi.fn(() => Promise.resolve({ quick_close_ms: 3000 })),
    },
  }
})

vi.mock('../services/intentService', () => ({
  classifyIntent: vi.fn(() => Promise.resolve('unknown')),
  shouldRouteToAI: vi.fn((intent: string) => intent === 'ai' || intent === 'question'),
}))

vi.mock('../services/knowledgeBaseService', () => ({
  searchImageByImage: vi.fn(() => Promise.resolve([])),
  getDocumentContent: vi.fn(() => Promise.resolve('知识库正文')),
}))

// ===== 测试工具 =====

/** 松类型访问 mock 方法（避免生成模型类的严格类型摩擦） */
const gw = searchGateway as unknown as Record<string, ReturnType<typeof vi.fn>>
const classifyIntentMock = vi.mocked(classifyIntent)

const fileA: FileResult = { path: 'C:\\a.txt', name: 'a.txt', size: 10, modified_time: 1 }
const fileB: FileResult = { path: 'C:\\b.txt', name: 'b.txt', size: 20, modified_time: 2 }
const fileC: FileResult = { path: 'C:\\c.txt', name: 'c.txt', size: 30, modified_time: 3 }
const kbItem: PluginItem = { type: 'knowledge', title: 'KB命中', action: 'open_knowledge', payload: 'kb1|doc1' }
const noteItem: PluginItem = { type: 'note', title: '笔记标题', action: 'open_note', payload: 'note-1' }
const urlItem: PluginItem = { type: 'url', title: '示例网址', action: 'open_url', payload: 'https://example.com' }
const mediaCard: MediaCard = {
  id: 'C:\\pics\\cat.jpg',
  path: 'C:\\pics\\cat.jpg',
  name: 'cat.jpg',
  ext: '.jpg',
  media_type: 'image',
  size: 100,
  modified_time: 1_000,
  score: 0.5,
  rank: 1,
  match: 'hybrid',
  vectorized: true,
}

/**
 * 渲染空壳组件承载 useSearch：
 * useSearch 内部使用 onMounted/onUnmounted/inject/useI18n，必须挂在组件 setup 内。
 * AI 会话按生产组装层同款方式构造 SearchAIBridge 注入。
 */
function mountSearch() {
  const ai = {
    messages: ref<AIMessage[]>([]),
    analyzing: ref(false),
    errorSignal: ref(0),
    selectedKBID: ref(''),
    send: vi.fn(() => Promise.resolve()),
    cancelAnswer: vi.fn(),
  }
  const initialQuery = ref<string | undefined>(undefined)
  let search!: UseSearchReturn

  const Harness = defineComponent({
    setup() {
      search = useSearch({ ai, initialQuery })
      return () => null
    },
  })
  const wrapper = mount(Harness)
  return { wrapper, ai, initialQuery, search }
}

/** 触发一次「回车提交」搜索并等待防抖 0ms 计时器与异步链落地 */
async function submitSearch(s: UseSearchReturn, q: string) {
  s.query.value = q
  await s.handleSearchSubmit()
  await vi.advanceTimersByTimeAsync(0)
}

/** 取 onResultsAugment 注册的回调（onMounted 中注册，取最近一次） */
function getAugmentHandler() {
  const calls = gw.onResultsAugment.mock.calls
  expect(calls.length).toBeGreaterThan(0)
  return calls[calls.length - 1][0] as (payload: ResultsAugmentPayload) => void
}

beforeEach(() => {
  // 清空调用记录与一次性实现，恢复 factory 默认实现
  vi.resetAllMocks()
  // aiEnabled 等持久化键不跨用例泄漏（默认开关=开依赖干净 localStorage）
  localStorage.clear()
  ;(window as unknown as { scrollTo: unknown }).scrollTo = vi.fn()
  // 只 fake 定时器族：flushPromises 依赖 setImmediate，必须保持真实
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval'] })
})

afterEach(() => {
  vi.useRealTimers()
})

// ===== 用例 =====

describe('useSearch - 防抖与请求定形', () => {
  it('输入联想搜索走 300ms 防抖，immediate 提交 0ms 立即执行', async () => {
    const { search: s } = mountSearch()
    await vi.advanceTimersByTimeAsync(0) // 挂载链落地（checkIndexStatus 等）
    expect(s.searchEnabled.value).toBe(true)

    s.query.value = 'hello'
    s.handleSearch()
    vi.advanceTimersByTime(299)
    expect(gw.search).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(1) // 累计 300ms 触发
    expect(gw.search).toHaveBeenCalledTimes(1)
    expect(s.searched.value).toBe(true)

    // 回车提交：immediate=true → setTimeout(0) 立即执行
    s.query.value = 'world'
    s.handleSearch(true)
    await vi.advanceTimersByTimeAsync(0)
    expect(gw.search).toHaveBeenCalledTimes(2)
    expect(gw.buildSearchRequest).toHaveBeenLastCalledWith(
      expect.objectContaining({ query: 'world', limit: 20, offset: 0, timeout: 5, forceLocal: false })
    )
  })

  it('服务未就绪时不发请求，直接提示', async () => {
    gw.getIndexStatus.mockResolvedValue({
      is_built: false, total_files: 0, rebuild_status: 'idle', error_message: '', pushed_sites: 0,
    })
    const { search: s } = mountSearch()
    await vi.advanceTimersByTimeAsync(0)
    expect(s.searchEnabled.value).toBe(false)

    s.query.value = '任意'
    s.handleSearch(true)
    await vi.advanceTimersByTimeAsync(0)
    expect(gw.search).not.toHaveBeenCalled()
    expect(s.errorMessage.value).toBeTruthy()
  })
})

describe('useSearch - 智能分流', () => {
  it('unknown 意图：仅本地搜索，不拉起 AI', async () => {
    const { search: s, ai } = mountSearch()
    await vi.advanceTimersByTimeAsync(0)

    await submitSearch(s, '普通关键词')
    expect(gw.search).toHaveBeenCalledTimes(1)
    expect(ai.send).not.toHaveBeenCalled()
    expect(s.currentIntent.value).toBe('unknown')
  })

  it('AI 意图且大模型可用：本地搜索与 AI 面板并发双发', async () => {
    classifyIntentMock.mockResolvedValue('question')
    const { search: s, ai } = mountSearch()
    await vi.advanceTimersByTimeAsync(0)

    await submitSearch(s, '帮我总结一下今天的会议纪要')
    expect(gw.search).toHaveBeenCalledTimes(1)
    expect(ai.send).toHaveBeenCalledTimes(1)
    expect(ai.send).toHaveBeenCalledWith('帮我总结一下今天的会议纪要')
  })

  it('AI 意图但大模型不可用：降级本地兜底（forceLocal + 顶部提示 + 不拉起 AI）', async () => {
    classifyIntentMock.mockResolvedValue('ai')
    gw.triggerVectorLLMHealth.mockResolvedValue('{"code":0,"status":"idle"}')
    const { search: s, ai } = mountSearch()
    await vi.advanceTimersByTimeAsync(0)

    // idle 状态会触发预检 600ms 重试：假时钟下需并行推进定时器，否则挂起
    s.query.value = '写一份周报'
    const submitP = s.handleSearchSubmit()
    await vi.advanceTimersByTimeAsync(700)
    await submitP
    await vi.advanceTimersByTimeAsync(0)
    expect(s.forceLocalSearch.value).toBe(true)
    expect(s.aiFallbackNotice.value).toBeTruthy()
    expect(ai.send).not.toHaveBeenCalled()
    expect(gw.buildSearchRequest).toHaveBeenLastCalledWith(
      expect.objectContaining({ forceLocal: true })
    )
    expect(gw.search).toHaveBeenCalledTimes(1)
  })

  it('AI 流式失败（errorSignal 自增）：本地无结果时自动降级本地搜索', async () => {
    const { search: s, ai } = mountSearch()
    await vi.advanceTimersByTimeAsync(0)

    await submitSearch(s, '没有命中的词')
    expect(s.results.value).toHaveLength(0)

    ai.errorSignal.value++
    await vi.advanceTimersByTimeAsync(0)
    expect(s.forceLocalSearch.value).toBe(true)
    expect(s.aiFallbackNotice.value).toBeTruthy()
    expect(gw.search).toHaveBeenCalledTimes(2)
    expect(gw.buildSearchRequest).toHaveBeenLastCalledWith(
      expect.objectContaining({ forceLocal: true })
    )
  })

  it('AI 流式失败但本地结果已在：不重复降级', async () => {
    gw.search.mockResolvedValueOnce({ code: 0, msg: '', data: { files: [fileA], items: [], total: 1 }, took: 0 })
    const { search: s, ai } = mountSearch()
    await vi.advanceTimersByTimeAsync(0)

    await submitSearch(s, '有结果的词')
    expect(s.results.value).toHaveLength(1)

    ai.errorSignal.value++
    await vi.advanceTimersByTimeAsync(0)
    expect(s.forceLocalSearch.value).toBe(false)
    expect(gw.search).toHaveBeenCalledTimes(1)
  })

  it('本地 0 条且 unknown：展示 AI 兜底横幅，用户确认后拉起 AI 并不再展示', async () => {
    const { search: s, ai } = mountSearch()
    await vi.advanceTimersByTimeAsync(0)

    await submitSearch(s, '不存在的字符串xyz')
    expect(s.showAIFallbackBanner.value).toBe(true)

    await s.handleAIFallbackAsk()
    expect(ai.send).toHaveBeenCalledWith('不存在的字符串xyz')
    expect(s.showAIFallbackBanner.value).toBe(false)
  })

  it('AI 开关关闭：AI 意图长词直接本地混合搜索（不探测、不拉起 AI）', async () => {
    classifyIntentMock.mockResolvedValue('question')
    const { search: s, ai } = mountSearch()
    await vi.advanceTimersByTimeAsync(0)

    s.setAIEnabled(false)
    await submitSearch(s, '帮我总结一下今天的会议纪要')
    expect(gw.triggerVectorLLMHealth).not.toHaveBeenCalled()
    expect(ai.send).not.toHaveBeenCalled()
    expect(gw.search).toHaveBeenCalledTimes(1)
    expect(gw.buildSearchRequest).toHaveBeenLastCalledWith(
      expect.objectContaining({ forceLocal: true })
    )
    expect(s.aiRouted.value).toBe(false)
  })

  it('AI 开关开启但未配置：显式问 AI 预检失败 → 提醒配置并本地兜底', async () => {
    gw.triggerVectorLLMHealth.mockResolvedValue('{"code":0,"status":"idle"}')
    const { search: s, ai } = mountSearch()
    await vi.advanceTimersByTimeAsync(0)

    s.query.value = '写一份周报'
    // idle 状态会触发预检 600ms 重试：假时钟下需并行推进定时器，否则挂起
    const askP = s.handleAskAI()
    await vi.advanceTimersByTimeAsync(700)
    await askP
    expect(ai.send).not.toHaveBeenCalled()
    expect(s.forceLocalSearch.value).toBe(true)
    expect(s.aiFallbackNotice.value).toBeTruthy()
    await vi.advanceTimersByTimeAsync(0) // handleSearch(true) 的 0ms 防抖落地
    expect(gw.search).toHaveBeenCalledTimes(1)
    expect(gw.buildSearchRequest).toHaveBeenLastCalledWith(
      expect.objectContaining({ forceLocal: true })
    )
  })

  it('AI 开关状态持久化到 localStorage（key: search.aiEnabled，默认开）', async () => {
    const { search: s } = mountSearch()
    await vi.advanceTimersByTimeAsync(0)
    expect(s.aiEnabled.value).toBe(true)

    s.setAIEnabled(false)
    expect(s.aiEnabled.value).toBe(false)
    expect(localStorage.getItem('search.aiEnabled')).toBe('0')

    s.setAIEnabled(true)
    expect(s.aiEnabled.value).toBe(true)
    expect(localStorage.getItem('search.aiEnabled')).toBe('1')
  })
})

describe('useSearch - 结果增补事件（search:results-augment）', () => {
  it('同 query 文件按 path 去重后追加尾部（from=semantic），异 query 丢弃', async () => {
    gw.search.mockResolvedValueOnce({ code: 0, msg: '', data: { files: [fileA], items: [], total: 1 }, took: 0 })
    const { search: s } = mountSearch()
    await vi.advanceTimersByTimeAsync(0)

    await submitSearch(s, '报告')
    expect(s.results.value).toEqual([fileA])

    const augment = getAugmentHandler()
    augment({ query: '报告', source: 'semantic', files: [fileA, fileC] })
    // G3：迟到结果不参与后端 RRF，只追加尾部，不头插
    expect(s.results.value.map(f => f.path)).toEqual([fileA.path, fileC.path])
    expect(s.results.value[1].from).toBe('semantic')

    augment({ query: '别的词', files: [fileB] })
    expect(s.results.value).toHaveLength(2)
  })

  it('G3：迟到语义回填即使文件名精确命中也不得插队，只追加尾部', async () => {
    // 已有关键词结果：文件名与查询词无关（tier0）
    const weakA: FileResult = { path: 'D:\\docs\\安全检查清单.pdf', name: '安全检查清单.pdf', size: 2, modified_time: 2 }
    // 迟到语义回填：文件名精确命中查询词「报告」（tier2，旧实现会被档位重排拉到最前）
    const lateExact: FileResult = { path: 'D:\\docs\\项目报告.pdf', name: '项目报告.pdf', size: 1, modified_time: 1 }
    gw.search.mockResolvedValueOnce({ code: 0, msg: '', data: { files: [weakA], items: [], total: 1 }, took: 0 })
    const { search: s } = mountSearch()
    await vi.advanceTimersByTimeAsync(0)

    await submitSearch(s, '报告')
    expect(s.results.value.map(f => f.path)).toEqual([weakA.path])

    const augment = getAugmentHandler()
    augment({ query: '报告', source: 'semantic', files: [lateExact] })
    // 追加尾部且不重排：文件名档位不再参与前端排序（G3）
    expect(s.results.value.map(f => f.path)).toEqual([weakA.path, lateExact.path])
    expect(s.results.value[1].from).toBe('semantic')
  })

  it('异步回填文件后结果总数同步累加（避免有卡片却显示 0 条结果）', async () => {
    gw.search.mockResolvedValueOnce({ code: 0, msg: '', data: { files: [], items: [], total: 0 }, took: 0 })
    const { search: s } = mountSearch()
    await vi.advanceTimersByTimeAsync(0)

    await submitSearch(s, '架构设计')
    expect(s.results.value).toEqual([])
    expect(s.displayResultCount.value).toBe(0)
    expect(s.fileCount.value).toBe(0)

    const augment = getAugmentHandler()
    augment({ query: '架构设计', source: 'semantic', files: [fileC] })
    expect(s.results.value.map(f => f.path)).toEqual([fileC.path])
    expect(s.displayResultCount.value).toBe(1)
    // 下方「文件(n)」与顶部口径同步，不能出现「顶部 1 条、文件(0)」
    expect(s.fileCount.value).toBe(1)

    // 重复回填同一文件不重复计数
    augment({ query: '架构设计', source: 'semantic', files: [fileC] })
    expect(s.displayResultCount.value).toBe(1)
    expect(s.fileCount.value).toBe(1)
  })

  it('语义结果异步补入后顶部降级提示被覆盖为混合检索', async () => {
    gw.search.mockResolvedValueOnce({
      code: 0, msg: '', data: {
        files: [], items: [], total: 0, file_count: 0,
        hybrid_info: '关键词搜索（语义降级: circuit breaker open）',
      }, took: 0,
    })
    const { search: s } = mountSearch()
    await vi.advanceTimersByTimeAsync(0)
    await submitSearch(s, '架构设计')
    expect(s.hybridInfo.value).toContain('暂不可用')

    const augment = getAugmentHandler()
    augment({ query: '架构设计', source: 'semantic', files: [fileC] })
    // 列表里已经有 from=semantic 的卡片，顶部不能再停留在「暂不可用」
    expect(s.hybridInfo.value).toContain('语义结果已补入')
    expect(s.hybridInfo.value).not.toContain('暂不可用')
  })

  it('响应已带语义结果且 file_count=0 时，状态覆盖且计数以列表兜底', async () => {
    gw.search.mockResolvedValueOnce({
      code: 0, msg: '', data: {
        files: [{ ...fileA, from: 'semantic' }], items: [], total: 1, file_count: 0,
        hybrid_info: '关键词搜索（语义降级: circuit breaker open）',
      }, took: 0,
    })
    const { search: s } = mountSearch()
    await vi.advanceTimersByTimeAsync(0)
    await submitSearch(s, '报告')
    expect(s.hybridInfo.value).toContain('语义结果已补入')
    expect(s.hybridInfo.value).not.toContain('暂不可用')
    expect(s.fileCount.value).toBe(1)
  })

  it('知识库条目按 type|payload 去重合并', async () => {
    const { search: s } = mountSearch()
    await vi.advanceTimersByTimeAsync(0)

    await submitSearch(s, '知识检索')
    const augment = getAugmentHandler()
    augment({ query: '知识检索', items: [kbItem] })
    augment({ query: '知识检索', items: [kbItem, { ...kbItem, title: '重复项' }] })
    expect(s.pluginItems.value).toHaveLength(1)
    expect(s.pluginItems.value[0].payload).toBe(kbItem.payload)
  })

  it('加载中的增补事件：知识条目暂存、文件丢弃，搜索响应落地后补合并', async () => {
    let resolveSearch!: (v: unknown) => void
    gw.search.mockImplementationOnce(() => new Promise(r => { resolveSearch = r }))
    const { search: s } = mountSearch()
    await vi.advanceTimersByTimeAsync(0)

    s.query.value = '慢查询'
    s.handleSearch(true)
    await vi.advanceTimersByTimeAsync(0)
    expect(s.loading.value).toBe(true)

    const augment = getAugmentHandler()
    augment({ query: '慢查询', items: [kbItem] })
    augment({ query: '慢查询', files: [fileC] })
    expect(s.pluginItems.value).toEqual([])
    expect(s.results.value).toEqual([])

    resolveSearch({ code: 0, msg: '', data: { files: [fileA], items: [], total: 1 }, took: 0 })
    await vi.advanceTimersByTimeAsync(0)
    expect(s.loading.value).toBe(false)
    expect(s.results.value).toEqual([fileA])
    expect(s.pluginItems.value.map(i => i.payload)).toEqual([kbItem.payload])
  })
})

describe('useSearch - 分页', () => {
  it('goToPage：offset 分页正确，新条目替换非知识库结果但保留知识库条目', async () => {
    gw.search.mockResolvedValueOnce({
      code: 0, msg: '', data: { files: [fileA], items: [kbItem, urlItem], total: 40 }, took: 0,
    })
    const { search: s } = mountSearch()
    await vi.advanceTimersByTimeAsync(0)

    await submitSearch(s, '多页关键词')
    expect(s.pluginItems.value).toHaveLength(2)

    gw.search.mockResolvedValueOnce({
      code: 0, msg: '', data: { files: [fileB], items: [urlItem], total: 40 }, took: 0,
    })
    await s.goToPage(2)
    expect(gw.search).toHaveBeenCalledTimes(2)
    expect(gw.buildSearchRequest).toHaveBeenLastCalledWith(
      expect.objectContaining({ offset: 20, forceLocal: false })
    )
    expect(s.results.value).toEqual([fileB])
    expect(s.pluginItems.value.map(i => i.payload)).toEqual([urlItem.payload, kbItem.payload])
  })

  it('兜底模式下翻页继承 forceLocal（后端据此跳过 AI 意图直通）', async () => {
    classifyIntentMock.mockResolvedValue('ai')
    gw.triggerVectorLLMHealth.mockResolvedValue('{"code":0,"status":"idle"}')
    gw.search.mockResolvedValueOnce({
      code: 0, msg: '', data: { files: [fileA], items: [], total: 40 }, took: 0,
    })
    const { search: s } = mountSearch()
    await vi.advanceTimersByTimeAsync(0)

    // idle 状态会触发预检 600ms 重试：假时钟下需并行推进定时器，否则挂起
    s.query.value = '写一份周报'
    const submitP = s.handleSearchSubmit()
    await vi.advanceTimersByTimeAsync(700)
    await submitP
    await vi.advanceTimersByTimeAsync(0)
    expect(s.forceLocalSearch.value).toBe(true)

    await s.goToPage(2)
    expect(gw.buildSearchRequest).toHaveBeenLastCalledWith(
      expect.objectContaining({ offset: 20, forceLocal: true })
    )
  })

  it('越界页码直接忽略', async () => {
    gw.search.mockResolvedValueOnce({
      code: 0, msg: '', data: { files: [fileA], items: [], total: 20 }, took: 0,
    })
    const { search: s } = mountSearch()
    await vi.advanceTimersByTimeAsync(0)

    await submitSearch(s, '单页词')
    await s.goToPage(2)
    expect(gw.search).toHaveBeenCalledTimes(1)
  })
})

describe('useSearch - 看门狗与清理', () => {
  it('后端 Promise 永不 settle：5s+1.5s 强制失败并给出提示', async () => {
    gw.search.mockImplementationOnce(() => new Promise(() => {}))
    const { search: s } = mountSearch()
    await vi.advanceTimersByTimeAsync(0)

    s.query.value = '卡死的关键词'
    s.handleSearch(true)
    await vi.advanceTimersByTimeAsync(0)
    expect(s.loading.value).toBe(true)

    await vi.advanceTimersByTimeAsync(6_500) // 5s 预算 + 1.5s 余量
    expect(s.loading.value).toBe(false)
    expect(s.errorMessage.value).toBeTruthy()
  })

  it('组件卸载：注销 augment 事件监听（防止销毁后回调访问失效状态）', async () => {
    const { wrapper } = mountSearch()
    await vi.advanceTimersByTimeAsync(0)
    wrapper.unmount()
    expect(gw.offResultsAugment).toHaveBeenCalledTimes(1)
  })
})

describe('useSearch - 知识库结果激活', () => {
  it('openKnowledgeItem：解析 payload 并回调上层，不走插件激活链路', async () => {
    let onOpenKnowledge: ((p: { kbId: string; docId: string }) => void) | undefined
    const received: Array<{ kbId: string; docId: string }> = []
    const Harness = defineComponent({
      setup() {
        const ai = {
          messages: ref<AIMessage[]>([]),
          analyzing: ref(false),
          errorSignal: ref(0),
          selectedKBID: ref(''),
          send: vi.fn(() => Promise.resolve()),
          cancelAnswer: vi.fn(),
        }
        const s = useSearch({
          ai,
          onOpenKnowledge: p => {
            received.push(p)
          },
        })
        onOpenKnowledge = s.openKnowledgeItem
        return () => null
      },
    })
    mount(Harness)

    onOpenKnowledge!(kbItem)
    expect(received).toEqual([{ kbId: 'kb1', docId: 'doc1' }])
    expect(gw.activateSearchItem).not.toHaveBeenCalled()

    // payload 缺失：直接忽略
    onOpenKnowledge!({ ...kbItem, payload: '' })
    expect(received).toHaveLength(1)
  })

  it('nextTick 集成冒烟：composable 状态可被模板消费', async () => {
    const { search: s } = mountSearch()
    await vi.advanceTimersByTimeAsync(0)
    await nextTick()
    expect(s.initializing.value).toBe(false)
    expect(s.displayResultCount.value).toBe(0)
  })
})

describe('useSearch - 预览入口（统一预览控制器）', () => {
  const preview = usePreview()

  afterEach(() => {
    preview.close()
  })

  it('知识库条目：预览交给后端统一出口，前端只传 kbId/docId', async () => {
    const { search: s } = mountSearch()
    await vi.advanceTimersByTimeAsync(0)

    s.showKnowledgeContextMenu({ clientX: 1, clientY: 2 } as MouseEvent, kbItem)
    s.previewKnowledgeItem(kbItem)

    expect(gw.getKnowledgePreview).toHaveBeenCalledWith('kb1', 'doc1')
    // 菜单随动作收起
    expect(s.knowledgeContextMenu.value.visible).toBe(false)

    // 等统一预览控制器的异步链落地
    await vi.advanceTimersByTimeAsync(0)
    expect(preview.visible.value).toBe(true)
    expect(preview.data.value?.category).toBe('markdown')
    expect(preview.title.value).toBe('KB命中')
  })

  it('笔记条目：右键预览走 notes 插件数据通道，菜单互斥', async () => {
    const { search: s } = mountSearch()
    await vi.advanceTimersByTimeAsync(0)

    s.showKnowledgeContextMenu({ clientX: 1, clientY: 2 } as MouseEvent, kbItem)
    s.showNoteContextMenu({ clientX: 3, clientY: 4 } as MouseEvent, noteItem)
    expect(s.noteContextMenu.value.visible).toBe(true)
    expect(s.knowledgeContextMenu.value.visible).toBe(false)

    s.previewNoteItem(noteItem)
    expect(gw.getNotePreview).toHaveBeenCalledWith('note-1')
    expect(s.noteContextMenu.value.visible).toBe(false)
  })

  it('文件结果：可预览走统一预览，不可预览回退为打开文件', async () => {
    gw.canPreview.mockResolvedValue(true)
    const { search: s } = mountSearch()
    await vi.advanceTimersByTimeAsync(0)

    await s.previewFile(fileA)
    expect(gw.getPreviewData).toHaveBeenCalledWith('C:\\a.txt')
    expect(gw.openFile).not.toHaveBeenCalled()

    gw.canPreview.mockResolvedValue(false)
    await s.previewFile(fileB)
    expect(gw.openFile).toHaveBeenCalledWith('C:\\b.txt')
  })

  it('右键菜单：可预览性按文件判定，与插件进程无关', async () => {
    gw.canPreview.mockResolvedValue(true)
    const { search: s } = mountSearch()
    await vi.advanceTimersByTimeAsync(0)

    await s.showContextMenu({ clientX: 10, clientY: 20 } as MouseEvent, fileA)
    expect(s.contextMenu.value.previewAvailable).toBe(true)

    // 判定期间菜单关闭：即使判定为可预览，也不把值写到已关闭的菜单上
    gw.canPreview.mockResolvedValue(true)
    const pending = s.showContextMenu({ clientX: 0, clientY: 0 } as MouseEvent, fileB)
    s.contextMenu.value.visible = false
    await pending
    expect(s.contextMenu.value.previewAvailable).toBe(false)
  })

  it('知识库条目：右键菜单与文件结果同一套交互，动作后自动收起', async () => {
    const { search: s } = mountSearch()
    await vi.advanceTimersByTimeAsync(0)

    s.showKnowledgeContextMenu({ clientX: 30, clientY: 40 } as MouseEvent, kbItem)
    expect(s.knowledgeContextMenu.value.visible).toBe(true)
    expect(s.knowledgeContextMenu.value.item.payload).toBe(kbItem.payload)
    // 右键知识库时，文件菜单让位（同一时刻只存在一个菜单）
    expect(s.contextMenu.value.visible).toBe(false)

    s.openKnowledgeItem(kbItem)
    expect(s.knowledgeContextMenu.value.visible).toBe(false)
  })
})

describe('useSearch - 主程序媒体检索', () => {
  it('提交搜索时并行调用 searchMedia（media_type=all，limit=40），媒体计入头部总数但不混入文件分页总数', async () => {
    gw.searchMedia.mockResolvedValueOnce({
      code: 0, msg: '', data: { items: [mediaCard], total: 1, degraded: false, info: '', took: 1 }, took: 0,
    })
    const { search: s } = mountSearch()
    await vi.advanceTimersByTimeAsync(0)

    await submitSearch(s, '猫')
    await vi.advanceTimersByTimeAsync(0)

    expect(gw.searchMedia).toHaveBeenCalledWith({
      query: '猫', media_type: 'all', limit: 40, top_k: 24,
    })
    expect(s.mediaItems.value).toHaveLength(1)
    expect(s.mediaTotal.value).toBe(1)
    expect(s.mediaDegraded.value).toBe(false)
    // 口径统一：头部总数 = 文件(0) + 媒体(1) + 插件(0)；文件分页总数仍不受媒体污染
    expect(s.displayResultCount.value).toBe(1)
    expect(s.total.value).toBe(0)
  })

  it('degraded=true 只写媒体区提示，不写 errorMessage', async () => {
    gw.searchMedia.mockResolvedValueOnce({
      code: 0, msg: '', data: { items: [mediaCard], total: 1, degraded: true, info: 'vector plugin unavailable', took: 1 }, took: 0,
    })
    const { search: s } = mountSearch()
    await vi.advanceTimersByTimeAsync(0)

    await submitSearch(s, '海边日落')
    await vi.advanceTimersByTimeAsync(0)

    expect(s.mediaDegraded.value).toBe(true)
    expect(s.mediaInfo.value).toBe('vector plugin unavailable')
    expect(s.errorMessage.value).toBe('')
    expect(s.results.value).toEqual([])
  })

  it('媒体通道抛错：降级提示，不污染主结果', async () => {
    gw.searchMedia.mockRejectedValueOnce(new Error('boom'))
    const { search: s } = mountSearch()
    await vi.advanceTimersByTimeAsync(0)

    await submitSearch(s, '猫')
    await vi.advanceTimersByTimeAsync(0)

    expect(s.mediaDegraded.value).toBe(true)
    expect(s.mediaInfo.value).toBe('boom')
    expect(s.mediaItems.value).toEqual([])
    expect(s.errorMessage.value).toBe('')
  })

  it('改词后旧查询的媒体响应被丢弃（序号 + 查询词双校验）', async () => {
    let resolveOld!: (v: unknown) => void
    gw.searchMedia.mockImplementationOnce(() => new Promise(r => { resolveOld = r }))
    const { search: s } = mountSearch()
    await vi.advanceTimersByTimeAsync(0)

    await submitSearch(s, '旧词')
    s.query.value = '新词'
    s.handleSearch(true)
    await vi.advanceTimersByTimeAsync(0)

    resolveOld({ code: 0, msg: '', data: { items: [mediaCard], total: 1, degraded: false, info: '', took: 1 }, took: 0 })
    await vi.advanceTimersByTimeAsync(0)

    expect(s.mediaItems.value).toEqual([])
    expect(s.mediaTotal.value).toBe(0)
  })

  it('已有媒体结果时不再展示「让 AI 帮您回答」横幅', async () => {
    gw.searchMedia.mockResolvedValueOnce({
      code: 0, msg: '', data: { items: [mediaCard], total: 1, degraded: false, info: '', took: 1 }, took: 0,
    })
    const { search: s } = mountSearch()
    await vi.advanceTimersByTimeAsync(0)

    await submitSearch(s, '只有媒体命中的词')
    await vi.advanceTimersByTimeAsync(0)

    expect(s.results.value).toEqual([])
    expect(s.mediaItems.value).toHaveLength(1)
    expect(s.showAIFallbackBanner.value).toBe(false)
  })
})

describe('useSearch - 语义降级文案分级', () => {
  // 背景：busy（建索引中，正常状态）与熔断故障共用一句英文 reason，
  // 用户只能看到"语义检索老是暂不可用"。busy 必须归因为构建中、稍候自愈。
  const searchWithInfo = async (info: string) => {
    gw.search.mockResolvedValueOnce({
      code: 0, msg: '', data: { files: [], items: [], total: 0, hybrid_info: info }, took: 0,
    })
    const { search: s } = mountSearch()
    await vi.advanceTimersByTimeAsync(0)
    await submitSearch(s, '测试')
    await vi.advanceTimersByTimeAsync(0)
    return s
  }

  it('busy（构建索引中）归因为稍候自愈，不报暂不可用', async () => {
    const s = await searchWithInfo('关键词搜索（语义降级: vector plugin busy building index）')
    expect(s.hybridInfo.value).toContain('正在构建索引')
    expect(s.hybridInfo.value).not.toContain('暂不可用')
  })

  it('熔断/插件不可用归因为暂不可用已降级', async () => {
    const s = await searchWithInfo('关键词搜索（语义降级: circuit breaker open）')
    expect(s.hybridInfo.value).toContain('暂不可用')
  })

  it('非降级信息原样保留', async () => {
    const s = await searchWithInfo('关键词 + 语义混合检索')
    expect(s.hybridInfo.value).toBe('关键词 + 语义混合检索')
  })
})
