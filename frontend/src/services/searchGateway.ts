/**
 * searchGateway - 搜索域后端访问唯一出口（依赖倒置 DIP）。
 *
 * 职责单一：把 wailsjs 自动生成的后端绑定与搜索域类型契约收敛到一个模块，
 * 逻辑层（useSearch）与视图层（search/* 哑组件）一律只依赖本模块，
 * 不再直接 import wailsjs —— 后端绑定路径/参数变更时只需改这里。
 *
 * 设计约束：
 * - 所有方法都是「纯转发 + 请求定形」，不持有状态、不做重试/降级决策
 *   （那是 useSearch 的职责），保证 gateway 本身可被任意 mock 替换。
 * - 领域类型与后端 JSON 契约逐字对齐（原先散落在 SearchComponent.vue）。
 */

import * as searchService from '../../wailsjs/go/app/SearchService'
import * as indexService from '../../wailsjs/go/app/IndexService'
import * as previewService from '../../wailsjs/go/app/PreviewService'
import * as watcherService from '../../wailsjs/go/app/WatcherService'
import * as configService from '../../wailsjs/go/app/ConfigService'
import * as runtime from '../../wailsjs/runtime/runtime'
import { model } from '../../wailsjs/go/models'

// ===== 领域类型（与后端 JSON 契约逐字对齐） =====

/** 本地文件搜索结果 */
export interface FileResult {
  path: string
  name: string
  size: number
  modified_time: number
  from?: string
  /** 文件位于移动盘（U盘/移动硬盘） */
  is_removable?: boolean
  /** 文件所在移动盘当前未连接 */
  is_offline?: boolean
  /** 音视频切片命中区间（仅当该文件由音视频向量命中时存在） */
  media_chunk?: { start_ms: number; end_ms: number }
  /** 稳定文件标识（路径摘要，隐式反馈画像键；后端下发，缺失时不采集事件） */
  file_key?: string
  /** 召回通道（keyword / semantic；双路命中同时包含两者） */
  sources?: string[]
  /** 各通道名次（1 起） */
  source_ranks?: Record<string, number>
  /** 各通道原始分（语义为余弦，关键词为位置归一化分） */
  source_scores?: Record<string, number>
}

/** 插件/知识库聚合搜索结果项（网址/笔记/知识库等，与本地文件结果并列） */
export interface PluginItem {
  /** 结果类型：url / note / knowledge / file */
  type: string
  /** 数据来源插件 ID */
  provider?: string
  title: string
  subtitle?: string
  icon?: string
  /** 激活动作：open_url / open_note / open_knowledge / open_file */
  action: string
  /** 动作参数（URL / 笔记 ID / 知识库ID|文档ID / 文件路径） */
  payload: string
  /**
   * 可预览目标路径（知识库条目专用）：文件导入型指向原件，手写/推送型指向知识库正文 txt。
   * 为空表示无预览目标，预览入口回退到默认激活动作。
   */
  preview_path?: string
  /** 相关性得分（0-1，知识库回填条目携带；缺失表示来源未提供，前端不做阈值过滤） */
  score?: number
  score?: number
}

/**
 * 预览数据（与 model.PreviewData 逐字对齐）。
 * category=markdown 时 content 为 Markdown 正文，media_base_dir 为相对媒体基准目录。
 */
export interface PreviewData {
  can_preview: boolean
  category: string
  mime_type: string
  content: string
  name: string
  size: number
  error?: string
  text_lines?: number
  media_base_dir?: string
}

/** 聚合搜索结果分类（综合/文件/媒体/网址/笔记/知识库 Tab） */
export type SearchCategory = 'all' | 'file' | 'media' | 'url' | 'note' | 'knowledge'

/** 隐式行为事件动作（与后端 feedback.Event* 契约一致） */
export type SearchEventAction =
  | 'exposure'
  | 'click'
  | 'open'
  | 'dwell'
  | 'copy'
  | 'preview'
  | 'open_dir'
  | 'rewrite'
  | 'quick_close'

/** 搜索响应 data 区（model.Response.data 的结构化视图） */
export interface SearchResponseData {
  files?: FileResult[]
  items?: PluginItem[]
  total?: number
  /** 文件通道命中总数（与 total 同值，显式字段，供分类 Tab 与媒体/笔记统一计数口径） */
  file_count?: number
  /** Total 是否为估算值（混合检索候选池大小，前端渲染「约 N 条」） */
  total_is_estimate?: boolean
  timeout?: boolean
  hybrid_info?: string
  error_message?: string
  /** 后端意图直通标记（v2.0）：intent=ai/question 表示已跳过本地 FTS */
  intent?: string
}

/** f3/f4/f5 结果增补事件（search:results-augment）负载 */
export interface ResultsAugmentPayload {
  query?: string
  source?: string
  files?: FileResult[]
  items?: PluginItem[]
}

/** 媒体卡片（与后端 model.MediaCard 逐字对齐） */
export interface MediaCard {
  /** = path，稳定去重键 */
  id: string
  path: string
  name: string
  /** 小写带点，如 ".jpg" */
  ext: string
  media_type: 'image' | 'video' | 'audio' | ''
  size: number
  /** Unix 毫秒 */
  modified_time: number
  width?: number
  height?: number
  /** Unix 秒 */
  taken_at?: number
  /** 缩略图磁盘路径（有则优先于原图预览） */
  thumb_path?: string
  /** RRF 融合分（仅排序/调试） */
  score: number
  /** 1-based */
  rank: number
  match: 'semantic' | 'keyword' | 'hybrid' | 'recent'
  /** 是否由向量通道命中（已在图像索引中） */
  vectorized: boolean
}

/** 媒体检索请求（与后端 model.MediaSearchRequest 逐字对齐） */
export interface MediaSearchParams {
  query?: string
  /** 空 query 且不指定类型时后端返回全部媒体（最近媒体流） */
  media_type?: 'image' | 'video' | 'audio' | 'all'
  top_k?: number
  limit?: number
  offset?: number
}

/** 媒体检索结果 data 区（与后端 model.MediaSearchResult 逐字对齐） */
export interface MediaSearchResult {
  items: MediaCard[]
  total: number
  /** Total 是否为估算值（关键词+向量 RRF 候选池大小） */
  total_is_estimate?: boolean
  /** 依赖不可用/超时：卡片仍可用，仅提示降级 */
  degraded: boolean
  info?: string
  took: number
}

// ===== Gateway =====

export const searchGateway = {
  /**
   * 构建标准搜索请求（排序/分页/超时/兜底 trace_id 全部在此定形）。
   * trace_id 非空 = 跳过后端 AI 意图直通，强制走本地 FTS+语义（大模型不可用兜底）。
   */
  buildSearchRequest(params: {
    query: string
    sortBy: string
    limit: number
    offset: number
    timeout: number
    forceLocal: boolean
  }): model.SearchRequest {
    return new model.SearchRequest({
      query: params.query,
      filters: new model.SearchFilters({}),
      sort_by: params.sortBy,
      sort_order: 'desc',
      limit: params.limit,
      offset: params.offset,
      timeout: params.timeout,
      trace_id: params.forceLocal ? 'ui-ai-fallback' : ''
    })
  },

  /** 混合检索（关键词 + 语义 + 插件聚合，后端 500ms 插件超时兜底） */
  search(req: model.SearchRequest) {
    return searchService.Search(req)
  },

  /**
   * 主程序统一媒体检索（P1）：图片以文搜图走向量语义，视频/音频走文件名关键词。
   * 空 query 且不指定 media_type 时返回「最近媒体流」（按修改时间倒序）。
   * 依赖不可用不抛错：结果带 degraded=true，卡片照常返回。
   */
  searchMedia(params: MediaSearchParams) {
    return searchService.SearchMedia({
      query: params.query || '',
      media_type: params.media_type || '',
      top_k: params.top_k || 0,
      limit: params.limit || 0,
      offset: params.offset || 0
    })
  },

  /**
   * 搜索结果反馈（阶段四）：只上报「查询 + 结果模态 + 动作」，后端按查询类型本地聚合计数，
   * 用于微调语义通道权重。不落查询原文与文件路径。
   */
  recordResultFeedback(params: {
    query: string
    modality: string
    action: 'click' | 'like' | 'dislike'
  }) {
    return searchService.RecordSearchFeedback({
      query: params.query,
      modality: params.modality,
      action: params.action
    })
  },

  /**
   * 隐式行为事件（一期）：曝光/点击/打开/停留/复制/预览/打开目录/改写查询/秒关。
   * 只上报查询与文件摘要（file_key），不落明文路径；总开关关闭时后端直接丢弃。
   */
  recordSearchEvent(params: {
    query: string
    action: SearchEventAction
    fileKey?: string
    rank?: number
    prevQuery?: string
  }) {
    return searchService.RecordSearchEvent({
      query: params.query,
      action: params.action,
      file_key: params.fileKey || '',
      rank: params.rank || 0,
      prev_query: params.prevQuery || ''
    })
  },

  /** 文件级隐式反馈配置（总开关 + 秒关阈值，阈值默认 3000ms） */
  getResultBiasConfig() {
    return configService.GetResultBiasConfig()
  },

  // --- 搜索历史 ---
  getHistory(limit: number) {
    return searchService.GetHistory(limit)
  },
  removeHistory(item: string) {
    return searchService.RemoveHistory(item)
  },
  clearHistory() {
    return searchService.ClearHistory()
  },

  // --- 文件动作 ---
  openFile(path: string) {
    return searchService.OpenFile(path)
  },
  openFolder(path: string) {
    return searchService.OpenFolder(path)
  },
  /** 复制路径（返回规范化文本，由调用方写入剪贴板） */
  copyPath(path: string) {
    return searchService.CopyPath(path)
  },
  copyFileName(path: string) {
    return searchService.CopyFileName(path)
  },

  /**
   * 激活插件聚合结果：统一交给后端 ActivateSearchItem 按 action 分发。
   * open_url（ShellExecuteW 拉起浏览器）/ open_note（唤起笔记插件窗口）/
   * open_file（系统默认程序）。动作-类型映射全部收敛在后端，
   * 前端不做任何路径/URL 拼接，避免契约漂移。
   */
  activateSearchItem(item: PluginItem) {
    return searchService.ActivateSearchItem({
      type: item.type,
      provider: item.provider || '',
      title: item.title,
      subtitle: item.subtitle || '',
      icon: item.icon || '',
      action: item.action,
      payload: item.payload
    })
  },

  // --- 索引状态 ---
  getIndexStatus() {
    return indexService.GetIndexStatus()
  },
  forceRebuild() {
    return indexService.ForceRebuild()
  },

  // --- 预览（文件 / 知识库文档 / 笔记统一出口） ---
  canPreview(path: string) {
    return previewService.CanPreview(path)
  },
  /** 文件预览数据（图片/PDF/Office/脑图/Adobe/文本） */
  getPreviewData(path: string): Promise<PreviewData> {
    return previewService.GetPreviewData(path)
  },
  /** 知识库文档预览：后端优先返回原件（富类型），否则返回 Markdown 正文 */
  getKnowledgePreview(kbId: string, docId: string): Promise<PreviewData> {
    return previewService.GetKnowledgePreview(kbId, docId)
  },
  /** 笔记预览：由 notes 插件按需返回 Markdown 正文 */
  getNotePreview(noteId: string): Promise<PreviewData> {
    return previewService.GetNotePreview(noteId)
  },

  // --- 系统能力 ---
  /** 系统文件选择对话框 */
  selectFile(title: string, pattern: string) {
    return watcherService.SelectFile(title, pattern)
  },
  clipboardSetText(text: string) {
    return runtime.ClipboardSetText(text)
  },

  // --- 事件 ---
  /** f3/f4/f5 结果增补事件：语义后台回填 / AI 参考文件反向注入 / 知识库 RAG 回填 */
  onResultsAugment(handler: (payload: ResultsAugmentPayload) => void) {
    return runtime.EventsOn('search:results-augment', handler)
  },
  offResultsAugment() {
    runtime.EventsOff('search:results-augment')
  },

  // --- 插件桥接（动态 import，插件未安装不阻塞主包） ---
  /**
   * 大模型健康自检（vector.llm_health hook）。
   * 返回原始 JSON 串：idle=未配置 / failed=连接失败 / ok / checking。
   * 可用性判定策略（只拦明确证据）由 useSearch 负责。
   */
  async triggerVectorLLMHealth(): Promise<string> {
    const { TriggerHook } = await import('../../wailsjs/go/app/PluginService')
    return TriggerHook('vector', 'vector.llm_health', '{}')
  },
}
