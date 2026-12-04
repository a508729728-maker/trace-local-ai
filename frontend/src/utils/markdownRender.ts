/**
 * Markdown → 安全 HTML 的唯一渲染实现。
 *
 * 使用方：知识库查看弹窗（KnowledgeBasePage）与统一预览（PreviewHost），
 * 保证同一份 Markdown 在任何入口看到的长相完全一致：
 *   marked 解析 → 媒体相对引用归一化（normalizeMediaHtml + 基准目录）→ DOMPurify 净化。
 */
import { marked } from 'marked'
import { sanitizeHtml } from './sanitize'
import { normalizeMediaHtml } from './mediaUrl'

/** 纯文本降级：转义 HTML 并保留换行（Markdown 解析异常时兜底） */
export function plainTextToHtml(content: string): string {
  return (content || '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/\n/g, '<br>')
}

/**
 * 渲染 Markdown 为可直接 v-html 的安全 HTML。
 * @param content 原始 Markdown 正文
 * @param mediaBaseDir 正文内相对媒体引用的基准目录（空=按笔记 media/ 规则解析）
 */
export function renderMarkdownHtml(content: string, mediaBaseDir = ''): string {
  if (!content) return ''
  try {
    const parsed = marked.parse(content)
    let html = typeof parsed === 'string' ? parsed : ''
    if (html.indexOf('src') !== -1) {
      html = normalizeMediaHtml(html, mediaBaseDir)
    }
    return sanitizeHtml(html)
  } catch (err) {
    console.error('Markdown 渲染失败，降级为纯文本:', err)
    return plainTextToHtml(content)
  }
}
