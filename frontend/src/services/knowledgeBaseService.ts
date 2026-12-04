/**
 * 知识库 API 服务层
 *
 * 封装与 vector 插件的知识库相关钩子调用，解耦前端组件与插件的直接依赖。
 * 所有函数内部统一使用 KNOWLEDGE_PLUGIN_ID 常量，组件无需关心插件 ID。
 */
import { TriggerHook } from '../../wailsjs/go/app/PluginService'
import { t } from '../i18n'

/** 知识库插件 ID */
const KNOWLEDGE_PLUGIN_ID = 'vector'

/** ==================== 钩子事件常量（与后端 plugin.Hook* 对应） ==================== */

// ==================== Vector 插件钩子 ====================
/** LLM 对话 */
export const HOOK_VECTOR_CHAT = 'vector.chat'
/** 向量搜索 */
export const HOOK_VECTOR_SEARCH = 'vector.search'
/** 生成单个嵌入向量 */
export const HOOK_VECTOR_GENERATE_EMBEDDING = 'vector.generate_embedding'
/** 批量生成嵌入向量 */
export const HOOK_VECTOR_GENERATE_EMBEDDINGS = 'vector.generate_embeddings'
/** 获取插件状态 */
export const HOOK_VECTOR_GET_STATUS = 'vector.get_status'
/** 设置嵌入模式 */
export const HOOK_VECTOR_SET_MODE = 'vector.set_mode'
/** 获取插件配置 */
export const HOOK_VECTOR_GET_CONFIG = 'vector.get_config'
/** 下载嵌入模型 */
export const HOOK_VECTOR_DOWNLOAD_MODEL = 'vector.download_model'
/** 导入嵌入模型 */
export const HOOK_VECTOR_IMPORT_MODEL = 'vector.import_model'
/** 获取模型信息 */
export const HOOK_VECTOR_GET_MODEL_INFO = 'vector.get_model_info'
/** 索引文档 */
export const HOOK_VECTOR_INDEX = 'vector.index'
/** 获取索引状态 */
export const HOOK_VECTOR_INDEX_STATUS = 'vector.index_status'
/** 重建索引 */
export const HOOK_VECTOR_REBUILD_INDEX = 'vector.rebuild_index'
/** 清除对话历史 */
export const HOOK_VECTOR_CLEAR_HISTORY = 'vector.clear_history'
/** 获取 LLM 配置 */
export const HOOK_VECTOR_LLM_CONFIG = 'vector.llm_config'
/** 获取 LLM 提供商列表 */
export const HOOK_VECTOR_LLM_PROVIDERS = 'vector.llm_providers'
/** 校验配置 */
export const HOOK_VECTOR_VALIDATE = 'vector.validate'
/** 获取用户授权状态 */
export const HOOK_VECTOR_CONSENT_GET = 'vector.consent_get'
/** 设置用户授权状态 */
export const HOOK_VECTOR_CONSENT_SET = 'vector.consent_set'
/** 生成图片嵌入向量 */
export const HOOK_VECTOR_GENERATE_IMAGE_EMBEDDING = 'vector.generate_image_embedding'
/** 索引图片 */
export const HOOK_VECTOR_INDEX_IMAGE = 'vector.index_image'
/** 以图搜图 */
export const HOOK_VECTOR_SEARCH_BY_IMAGE = 'vector.search_by_image'
/** 以文搜图（文本向量检索图片索引，仅 CLIP 多模态模式） */
export const HOOK_VECTOR_SEARCH_IMAGE_BY_TEXT = 'vector.search_image_by_text'
/** 获取图片索引状态 */
export const HOOK_VECTOR_IMAGE_INDEX_STATUS = 'vector.image_index_status'
/** 重建图片索引 */
export const HOOK_VECTOR_REBUILD_IMAGE_INDEX = 'vector.rebuild_image_index'
/** 下载 CLIP 模型 */
export const HOOK_VECTOR_DOWNLOAD_CLIP_MODEL = 'vector.download_clip_model'
/** 获取 CLIP 模型信息 */
export const HOOK_VECTOR_CLIP_MODEL_INFO = 'vector.clip_model_info'
/** 下载 ONNX Runtime */
export const HOOK_VECTOR_DOWNLOAD_ONNXRUNTIME = 'vector.download_onnxruntime'
/** 修复 CGO 环境 */
export const HOOK_VECTOR_FIX_CGO_ENV = 'vector.fix_cgo_env'
/** 获取向量引擎设置与状态 */
export const HOOK_VECTOR_ENGINE_GET = 'vector.engine_get'
/** 设置向量引擎与参数（重启后生效） */
export const HOOK_VECTOR_ENGINE_SET = 'vector.engine_set'
/** 创建知识库逻辑快照备份（VACUUM INTO + LanceDB prune 后打包 zip） */
export const HOOK_VECTOR_BACKUP_CREATE = 'vector.backup_create'
/** 从备份恢复知识库（校验 manifest → 暂存 → 重启后生效） */
export const HOOK_VECTOR_BACKUP_RESTORE = 'vector.backup_restore'
/** 查询备份/恢复后台任务状态 */
export const HOOK_VECTOR_BACKUP_STATUS = 'vector.backup_status'

// ==================== RAG 知识库钩子 ====================
/** 列出知识库 */
export const HOOK_RAG_LIST_KB = 'rag.list_kb'
/** 创建知识库 */
export const HOOK_RAG_CREATE_KB = 'rag.create_kb'
/** 更新知识库（名称/描述/标签/分块参数） */
export const HOOK_RAG_UPDATE_KB = 'rag.update_kb'
/** 删除知识库 */
export const HOOK_RAG_DELETE_KB = 'rag.delete_kb'
/** 获取知识库统计信息 */
export const HOOK_RAG_GET_KB_STATS = 'rag.get_kb_stats'
/** 获取知识库文档列表 */
export const HOOK_RAG_GET_DOCUMENTS = 'rag.get_documents'
/** 添加文档（批量导入） */
export const HOOK_RAG_ADD_DOCUMENTS = 'rag.add_documents'
/** 创建文档（手动撰写） */
export const HOOK_RAG_CREATE_DOCUMENT = 'rag.create_document'
/** 移除文档 */
export const HOOK_RAG_REMOVE_DOCUMENTS = 'rag.remove_documents'
/** 重建索引 */
export const HOOK_RAG_REBUILD_INDEX = 'rag.rebuild_index'
/** 获取文档内容 */
export const HOOK_RAG_GET_DOCUMENT_CONTENT = 'rag.get_document_content'
/** AI 扩写 */
export const HOOK_RAG_AI_EXPAND = 'rag.ai_expand'
/** AI 润色 */
export const HOOK_RAG_AI_POLISH = 'rag.ai_polish'
/** 知识库对话 */
export const HOOK_RAG_CHAT = 'rag.chat'
/** 全库搜索 */
export const HOOK_RAG_SEARCH_ALL = 'rag.search_all'

// ==================== Reranker 钩子 ====================
/** 重排序 */
export const HOOK_RERANK_RERANK = 'rerank.rerank'
/** 配置重排序器 */
export const HOOK_RERANK_CONFIGURE = 'rerank.configure'
/** 获取重排序器状态 */
export const HOOK_RERANK_STATUS = 'rerank.status'

/** ==================== TypeScript 接口定义 ==================== */

/** 知识库信息 */
export interface KnowledgeBase {
  /** 知识库 ID */
  id: string
  /** 知识库名称 */
  name: string
  /** 知识库描述 */
  description: string
  /** 知识库标签（逗号分隔） */
  tags: string
  /** 嵌入模式：light / local / online / custom */
  embed_mode: string
  /** LLM 模型名称 */
  llm_model: string
  /** 分块大小 */
  chunk_size: number
  /** 分块重叠 */
  chunk_overlap: number
  /** 创建时间 */
  created_at: string
  /** 更新时间 */
  updated_at: string
  /** 文档数量 */
  doc_count: number
  /** 分块数量 */
  chunk_count: number
}

/** 知识库文档信息 */
export interface KnowledgeDocument {
  /** 文档 ID */
  id: string
  /** 所属知识库 ID */
  kb_id: string
  /** 源文件路径（manual 文档指向 KB 自身 docs/<id>.txt） */
  source_path: string
  /** manual 推送文档的真实来源路径（推送方本地原件），仅推送时携带，可为空 */
  origin_path?: string
  /** 文件名 */
  file_name: string
  /** 文件大小 */
  file_size: number
  /** 文件类型 */
  file_type: string
  /** 状态：pending / indexing / ready / error */
  status: string
  /** 错误信息 */
  error_msg: string
  /** 分块数量 */
  chunk_count: number
  /** 索引完成时间 */
  indexed_at: string
  /** 创建时间 */
  created_at: string
}

/** 引用来源 */
export interface Reference {
  /** 引用序号 */
  index: number
  /** 源文件路径 */
  source_file: string
  /** 文档展示标题（manual 推送文档为原标题，可为空，缺失时回退 source_file 基名） */
  title?: string
  /** 分块 ID */
  chunk_id: string
  /** 引用内容 */
  content: string
  /** 相似度分数 */
  score: number
  /** 起始行号 */
  line_start: number
  /** 结束行号 */
  line_end: number
}

/** ==================== 核心 API 函数 ==================== */

/**
 * 基础钩子触发函数
 *
 * 封装 TriggerHook 调用，统一使用 KNOWLEDGE_PLUGIN_ID，
 * 自动处理参数序列化与结果解析。
 *
 * @param event - 钩子事件名称，如 'rag.list_kb'
 * @param params - 请求参数对象
 * @returns 解析后的响应数据
 * @throws 当钩子调用失败或后端返回错误时抛出异常
 */
export async function triggerKBHook<T = Record<string, unknown>>(
  event: string,
  params: Record<string, unknown> = {}
): Promise<T> {
  const result = await TriggerHook(KNOWLEDGE_PLUGIN_ID, event, JSON.stringify(params))
  const parsed = JSON.parse(result) as T & { error?: string }
  if (parsed && parsed.error) {
    throw new Error(parsed.error)
  }
  return parsed
}

/**
 * 获取知识库列表
 * @returns 知识库数组
 */
export async function listKnowledgeBases(): Promise<KnowledgeBase[]> {
  const result = await triggerKBHook(HOOK_RAG_LIST_KB)
  return result?.kbs ?? []
}

/**
 * 创建知识库
 * @param params - 创建参数（name, description, tags, chunk_size, chunk_overlap 等）
 * @returns 创建结果
 */
export async function createKnowledgeBase(params: {
  name: string
  description?: string
  tags?: string
  chunk_size?: number
  chunk_overlap?: number
}): Promise<KnowledgeBase & { status?: string }> {
  return await triggerKBHook<KnowledgeBase & { status?: string }>(HOOK_RAG_CREATE_KB, params)
}

/**
 * 删除知识库
 * @param kbId - 知识库 ID
 */
export async function deleteKnowledgeBase(kbId: string): Promise<void> {
  await triggerKBHook(HOOK_RAG_DELETE_KB, { kb_id: kbId })
}

/**
 * 更新知识库（名称/描述/标签/分块参数）
 * @param kbId - 知识库 ID
 * @param params - 更新参数（name, description, tags, chunk_size, chunk_overlap）
 * @returns 更新后的知识库信息
 */
export async function updateKnowledgeBase(
  kbId: string,
  params: {
    name: string
    description?: string
    tags?: string
    chunk_size?: number
    chunk_overlap?: number
  }
): Promise<KnowledgeBase & { status?: string }> {
  return await triggerKBHook<KnowledgeBase & { status?: string }>(HOOK_RAG_UPDATE_KB, {
    kb_id: kbId,
    ...params
  })
}

/**
 * 获取知识库文档列表
 * @param kbId - 知识库 ID
 * @returns 文档数组
 */
export async function getDocuments(kbId: string): Promise<KnowledgeDocument[]> {
  const result = await triggerKBHook<{ documents: KnowledgeDocument[] }>(HOOK_RAG_GET_DOCUMENTS, { kb_id: kbId })
  return result?.documents ?? []
}

/**
 * 批量添加文档（导入文件）
 * @param kbId - 知识库 ID
 * @param paths - 文件路径数组
 * @returns 导入结果（含 added、failed 计数）
 */
export async function addDocuments(kbId: string, paths: string[]): Promise<{ added: number; failed: number }> {
  return await triggerKBHook<{ added: number; failed: number }>(HOOK_RAG_ADD_DOCUMENTS, { kb_id: kbId, paths })
}

/**
 * 创建文档（手动撰写）
 * @param kbId - 知识库 ID
 * @param title - 文档标题
 * @param content - 文档内容
 * @param docId - 可选，编辑时传入已有文档 ID
 * @returns 创建结果
 */
export async function createDocument(
  kbId: string,
  title: string,
  content: string,
  docId?: string
): Promise<void> {
  await triggerKBHook(HOOK_RAG_CREATE_DOCUMENT, {
    kb_id: kbId,
    title,
    content,
    doc_id: docId || ''
  })
}

/**
 * 移除文档
 * @param kbId - 知识库 ID
 * @param docIds - 要移除的文档 ID 数组
 */
export async function removeDocuments(kbId: string, docIds: string[]): Promise<void> {
  await triggerKBHook(HOOK_RAG_REMOVE_DOCUMENTS, { kb_id: kbId, doc_ids: docIds })
}

/**
 * 重建知识库索引
 * @param kbId - 知识库 ID
 */
export async function rebuildIndex(kbId: string): Promise<void> {
  await triggerKBHook(HOOK_RAG_REBUILD_INDEX, { kb_id: kbId })
}

/**
 * 获取文档内容
 * @param kbId - 知识库 ID
 * @param docId - 文档 ID
 * @returns 文档内容字符串
 */
export async function getDocumentContent(kbId: string, docId: string): Promise<string> {
  const result = await triggerKBHook(HOOK_RAG_GET_DOCUMENT_CONTENT, { kb_id: kbId, doc_id: docId })
  return result?.content ?? ''
}

/**
 * AI 扩写
 * @param prompt - 扩写提示
 * @param context - 上下文内容（已有文档内容）
 * @returns 扩写后的文本
 */
export async function aiExpand(prompt: string, context?: string): Promise<string> {
  const result = await triggerKBHook(HOOK_RAG_AI_EXPAND, { prompt, context })
  return result?.text ?? ''
}

/**
 * AI 润色
 * @param content - 待润色内容
 * @returns 润色后的文本
 */
export async function aiPolish(content: string): Promise<string> {
  const result = await triggerKBHook(HOOK_RAG_AI_POLISH, { content })
  return result?.text ?? ''
}

/**
 * 知识库对话
 * @param kbId - 知识库 ID
 * @param message - 用户消息
 * @param topK - 返回的顶部结果数，默认 5
 * @param minScore - 最低相似度分数，默认 0.3
 * @returns 对话结果（含 reply、references）
 */
export async function chatKB(
  kbId: string,
  message: string,
  topK: number = 5,
  minScore: number = 0.3
): Promise<{ reply: string; references: Reference[] }> {
  return await triggerKBHook<{ reply: string; references: Reference[] }>(HOOK_RAG_CHAT, {
    kb_id: kbId,
    message,
    top_k: topK,
    min_score: minScore
  })
}

/** 图片搜索结果条目 */
export interface ImageSearchHit {
  file_id: string
  score: number
}

/**
 * 以文搜图：用自然语言描述检索图片索引
 * @param query - 自然语言查询
 * @param topK - 返回的顶部结果数，默认 10
 * @param minScore - 最低相似度分数，默认 0.3
 * @returns 图片路径 + 相似度 列表
 */
export async function searchImageByText(
  query: string,
  topK: number = 10,
  minScore: number = 0.3
): Promise<ImageSearchHit[]> {
  const result = await triggerKBHook<{ code?: number; hits?: ImageSearchHit[]; detail?: string; message?: string }>(
    HOOK_VECTOR_SEARCH_IMAGE_BY_TEXT,
    {
      query,
      top_k: topK,
      min_score: minScore
    }
  )
  if (result && result.code !== undefined && result.code !== 0) {
    throw new Error(result.detail || result.message || t('knowledgeService.searchImageByTextFailed'))
  }
  return result?.hits ?? []
}

/**
 * 以图搜图：用本地图片路径生成图片向量检索图片索引
 * @param imagePath - 查询图片的本地路径
 * @param topK - 返回的顶部结果数，默认 10
 * @param minScore - 最低相似度分数，默认 0.3
 * @returns 图片路径 + 相似度 列表
 */
export async function searchImageByImage(
  imagePath: string,
  topK: number = 10,
  minScore: number = 0.3
): Promise<ImageSearchHit[]> {
  const result = await triggerKBHook<{ code?: number; hits?: ImageSearchHit[]; detail?: string; message?: string }>(HOOK_VECTOR_SEARCH_BY_IMAGE, {
    image_path: imagePath,
    top_k: topK,
    min_score: minScore
  })
  if (result && result.code !== undefined && result.code !== 0) {
    throw new Error(result.detail || result.message || t('knowledgeService.searchImageByImageFailed'))
  }
  return result?.hits ?? []
}
