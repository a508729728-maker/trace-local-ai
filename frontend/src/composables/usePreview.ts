/**
 * usePreview - 全应用统一预览控制器（模块级单例）。
 *
 * 预览目标收敛为四类（与后端 PreviewService 契约一一对应）：
 *   file    本地文件（搜索结果 / AI 引用 / 任意路径）
 *   kb-doc  知识库文档（后端优先原件富类型，否则 Markdown 正文）
 *   note    笔记（notes 插件按需返回 Markdown 正文）
 *   text    调用方直接给出的 Markdown 文本（弹窗内自包含内容）
 *
 * 使用方式：任意组件调用 open* 即可，渲染统一由 App.vue 挂载的 PreviewHost 完成，
 * 全应用只有一套预览状态与一个预览弹层，避免各页面各写一份。
 */
import { ref } from 'vue'
import { searchGateway, type PreviewData } from '../services/searchGateway'

/** 预览目标（判别联合：kind 决定数据来源） */
export type PreviewTarget =
  | { kind: 'file'; path: string; name?: string }
  | { kind: 'kb-doc'; kbId: string; docId: string; name?: string }
  | { kind: 'note'; noteId: string; name?: string }
  | { kind: 'text'; content: string; name?: string; mediaBaseDir?: string }

// ===== 单例状态（所有页面共享） =====
const visible = ref(false)
const loading = ref(false)
const data = ref<PreviewData | null>(null)
const error = ref('')
/** 头部标题：优先调用方给出的业务名称（文档名/笔记标题），否则用后端返回的 name */
const title = ref('')
/** 仅本地文件目标有值：控制「打开文件 / 打开所在文件夹」按钮 */
const filePath = ref('')

/** 请求序号：目标切换后旧请求的响应直接丢弃，避免串台 */
let requestSeq = 0

/** 文本目标在本地构造 Markdown 预览数据（与后端 markdown 分支同构） */
function textPreviewData(target: Extract<PreviewTarget, { kind: 'text' }>): PreviewData {
  const content = target.content || ''
  return {
    can_preview: true,
    category: 'markdown',
    mime_type: 'text/markdown;charset=utf-8',
    content,
    name: target.name || '',
    size: new TextEncoder().encode(content).length,
    media_base_dir: target.mediaBaseDir || ''
  }
}

/** 按目标类型取预览数据 */
async function fetchPreview(target: PreviewTarget): Promise<PreviewData> {
  switch (target.kind) {
    case 'file':
      return searchGateway.getPreviewData(target.path)
    case 'kb-doc':
      return searchGateway.getKnowledgePreview(target.kbId, target.docId)
    case 'note':
      return searchGateway.getNotePreview(target.noteId)
    case 'text':
      return textPreviewData(target)
  }
}

/** 打开预览（统一入口） */
async function open(target: PreviewTarget): Promise<void> {
  const seq = ++requestSeq
  visible.value = true
  loading.value = true
  data.value = null
  error.value = ''
  title.value = target.name || ''
  filePath.value = target.kind === 'file' ? target.path : ''

  try {
    const result = await fetchPreview(target)
    if (seq !== requestSeq) return
    if (!result) {
      error.value = ''
      return
    }
    if (!result.can_preview) {
      error.value = result.error || ''
      return
    }
    data.value = result
    if (!title.value) title.value = result.name || ''
  } catch (err) {
    if (seq !== requestSeq) return
    error.value = (err as Error)?.message || ''
  } finally {
    if (seq === requestSeq) loading.value = false
  }
}

/** 预览本地文件 */
function openFile(path: string, name?: string) {
  return open({ kind: 'file', path, name })
}

/** 预览知识库文档（原件优先，正文兜底由后端决定） */
function openKnowledge(kbId: string, docId: string, name?: string) {
  return open({ kind: 'kb-doc', kbId, docId, name })
}

/** 预览笔记（notes 插件运行时可用） */
function openNote(noteId: string, name?: string) {
  return open({ kind: 'note', noteId, name })
}

/** 预览调用方自带的 Markdown 文本 */
function openText(content: string, name?: string, mediaBaseDir?: string) {
  return open({ kind: 'text', content, name, mediaBaseDir })
}

/** 关闭预览（并让在途请求失效） */
function close() {
  requestSeq++
  visible.value = false
  loading.value = false
  data.value = null
  error.value = ''
  title.value = ''
  filePath.value = ''
}

/** 统一预览控制器（单例状态，重复调用返回同一份） */
export function usePreview() {
  return {
    visible,
    loading,
    data,
    error,
    title,
    filePath,
    open,
    openFile,
    openKnowledge,
    openNote,
    openText,
    close
  }
}
