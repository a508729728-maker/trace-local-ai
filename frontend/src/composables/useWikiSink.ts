import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { SinkWiki } from '../../wailsjs/go/app/AIService'

/** 判重命中的已有知识库文档 */
export interface WikiSinkExisting {
  kbId: string
  docId: string
  title: string
  score: number
}

/** 沉淀成功后的轻提示（target 非空时点击可跳转到该文档） */
export interface WikiSinkToast {
  text: string
  target: { kbId: string; docId: string } | null
}

/** 覆盖 / 追加 / 新建 */
export type WikiSinkMode = 'overwrite' | 'append' | 'new'

/**
 * 「沉淀为 Wiki」交互状态机（AI 对话底部按钮 → 后端两段式调用）。
 *
 * 第一段：只带 content（+当前知识库），后端做 Top1 RAG 判重：
 *   - 相似度 > 0.85 → 返回 conflict，弹「覆盖 / 追加 / 新建」；
 *   - 否则直接新建并返回文档 ID。
 * 第二段：用户选定后带 mode/docId 再调一次完成写入。
 */
export function useWikiSink() {
  const { t } = useI18n()

  const busy = ref(false)
  const dialogVisible = ref(false)
  const conflict = ref<WikiSinkExisting | null>(null)
  const toast = ref<WikiSinkToast | null>(null)

  // 待落库的正文：三选一弹窗期间暂存，用户选定后复用
  let pending: { content: string; kbId: string } | null = null
  let toastTimer: ReturnType<typeof setTimeout> | null = null

  function dismissToast() {
    if (toastTimer) {
      clearTimeout(toastTimer)
      toastTimer = null
    }
    toast.value = null
  }

  function showToast(text: string, target: WikiSinkToast['target'] = null) {
    dismissToast()
    toast.value = { text, target }
    // 可跳转的提示多留几秒，避免用户还没点到就消失
    toastTimer = setTimeout(() => {
      toast.value = null
      toastTimer = null
    }, target ? 8000 : 4000)
  }

  async function call(req: { content: string; kbId: string; mode?: string; docId?: string }) {
    busy.value = true
    try {
      const result = await SinkWiki({
        title: '',
        content: req.content,
        kbId: req.kbId || '',
        mode: req.mode || '',
        docId: req.docId || ''
      })

      if (result.status === 'conflict' && result.existing) {
        conflict.value = result.existing
        dialogVisible.value = true
        return
      }

      if (result.status === 'need_kb') {
        // 后端没有任何可用知识库（插件假死 / 用户还没建库）：提示后中断，不弹失败弹窗
        pending = null
        showToast(t('app.wikiSinkNoKb'))
        return
      }

      pending = null
      const target = result.docId ? { kbId: result.kbId, docId: result.docId } : null
      showToast(
        t('app.wikiSinkSuccess', { name: result.kbName || result.title || '' }),
        target
      )
    } catch (err) {
      pending = null
      showToast(
        t('app.wikiSinkFailed', { message: err instanceof Error ? err.message : String(err) })
      )
    } finally {
      busy.value = false
    }
  }

  /**
   * 点击「沉淀为 Wiki」：content 为当前 AI 回复原文，kbId 为当前选中的知识库。
   * kbId 为空时交给后端自动挑选可用知识库（pickKnowledgeBase 取第一个库），
   * 只有后端确实没有任何知识库时才回 need_kb——前端不再提前拦截，避免被误判为功能失效。
   */
  async function sink(payload: { content: string; kbId?: string }) {
    const content = (payload?.content || '').trim()
    if (!content || busy.value) return
    const kbId = (payload.kbId || '').trim()
    pending = { content, kbId }
    conflict.value = null
    await call({ content, kbId })
  }

  /** 用户在冲突弹窗中选择处理方式 */
  async function choose(mode: WikiSinkMode) {
    if (!pending || busy.value) return
    const base = conflict.value
    dialogVisible.value = false
    if (mode === 'new') {
      await call({ content: pending.content, kbId: pending.kbId, mode })
      return
    }
    await call({
      content: pending.content,
      kbId: base?.kbId || pending.kbId,
      mode,
      docId: base?.docId || ''
    })
  }

  function closeDialog() {
    dialogVisible.value = false
    conflict.value = null
    pending = null
  }

  return { busy, dialogVisible, conflict, toast, sink, choose, closeDialog, dismissToast }
}
