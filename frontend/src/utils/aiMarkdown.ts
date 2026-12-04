/**
 * AI 对话 Markdown 渲染共用管线（简约主题侧边 AI 助手 / Nova 起始页对话共用）。
 * 渲染链：[来源N] 占位 → marked 解析 → DOMPurify 净化（H-27）→ 还原可点击引用标签 → 文件路径链接。
 */
import { marked } from 'marked'
import { sanitizeHtml } from './sanitize'
import { normalizeMediaHtml } from './mediaUrl'
import { OpenFile } from '../../wailsjs/go/app/SearchService'
import { t } from '../i18n'

marked.setOptions({
  breaks: true,
  gfm: true
})

/** HTML 转义（渲染降级兜底用） */
function escapeHtml(s: string): string {
  return s.replace(/[&<>"']/g, (c) =>
    ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c] as string)
  )
}

/**
 * 渲染 Markdown 内容，处理引用标签和文件路径链接。
 * mediaBaseDir 用于把正文中的相对媒体引用（笔记 media/<file>、文档同目录相对路径）
 * 归一化为可加载地址；传入引用卡的 source_file 目录即可让 AI 回复内嵌媒体正常显示。
 * 任何一步抛错都降级为转义后的纯文本，绝不向 Vue 渲染层抛异常。
 */
export function formatAIMarkdown(content: string, mediaBaseDir?: string): string {
  // 容错：消息内容异常（undefined/null/对象）时不抛错，避免渲染中断导致整个界面消失
  const text = typeof content === 'string' ? content : content == null ? '' : String(content)

  try {
    // 先处理 [来源N] 标记，替换为占位符避免被 Markdown 解析。
    // 占位符必须避开 Markdown 语法：早期用 `__REFTAG_0__` 时，双下划线正是加粗语法，
    // marked 会解析成 <strong>REFTAG_0</strong>，导致下方还原阶段字符串匹配失败、
    // 占位符泄漏为加粗裸文本（[来源N] 前有空格/标点时必现）。改用 @@ 包裹。
    const refTagMap: Record<string, string> = {}
    const processed = text.replace(/\[来源(\d+)\]/g, (match) => {
      const key = `@@REFTAG_${Object.keys(refTagMap).length}@@`
      refTagMap[key] = match
      return key
    })

    // marked v5+ 异步模式下 parse 可能返回 Promise，非字符串一律按空处理
    const parsed = marked.parse(processed)
    let html = typeof parsed === 'string' ? parsed : ''

    // 媒体 src 归一化必须在 sanitize 之前：产物为同源 /localmedia/… 相对地址，
    // 可通过 DOMPurify 默认 URI 白名单；LLM 照搬的 file:/// 与相对路径在此统一改写
    if (html.indexOf('src') !== -1) {
      html = normalizeMediaHtml(html, mediaBaseDir)
    }

    html = sanitizeHtml(html)

    // 还原 [来源N] 标记为可点击的 span
    for (const [key, value] of Object.entries(refTagMap)) {
      const index = value.match(/\d+/)?.[0] || '1'
      html = html.replace(key, `<span class="ref-tag" data-ref-index="${index}">${t('aiMarkdown.refTag', { index })}</span>`)
    }

    // 架构辅助模式标签（方案 §3.3/§5.2）：后端校验后正文中已含纯文本标记，
    // 此处仅包裹视觉样式（文本不变，P0 不区分宿主，样式随宿主组件定义）
    html = html.split('（待确认）').join('<span class="arch-tag arch-tag-pending">（待确认）</span>')
    html = html.split('（通用知识）').join('<span class="arch-tag arch-tag-generic">（通用知识）</span>')

    // 处理文件路径链接（仅改写文本节点，绝不触碰 HTML 属性）
    return linkifyFilePaths(html)
  } catch (err) {
    console.error('[aiMarkdown] formatAIMarkdown 渲染失败，降级为纯文本:', err)
    return escapeHtml(text).replace(/\n/g, '<br>')
  }
}

/**
 * 按旧→新编号映射替换正文 [来源N] 标注（流式收尾用）。
 * 流式正文已实时发出、后端无法回改：ai-stream-done 携带 referenceRemap
 * （remap[旧Index] = 新Index，0-based；-1 = 该编号未保留、标注已由后端 sanitize 删除）。
 * 前端据此把正文旧标注统一替换为新编号，与压缩后的来源卡编号对齐；
 * 映射缺失（越界/-1）时保留原标注，绝不误删正文内容。
 */
export function remapSourceLabels(text: string, remap: number[]): string {
  if (!text || !remap || remap.length === 0) return text
  return text.replace(/\[来源\s*(\d+)\]/g, (match, num) => {
    const n = parseInt(num, 10)
    if (!Number.isFinite(n) || n < 1 || n > remap.length || remap[n - 1] < 0) return match
    return `[来源${remap[n - 1] + 1}]`
  })
}

/** 文件路径匹配（含可选的"文件路径:"前缀） */
const FILE_PATH_RE = /(?:文件路径:\s*)?([A-Za-z]:\\[^\s<>&|",;：，]+|[A-Za-z]:\/[^\s<>&|",;：，]+|\/[^\s<>&|",;：，]+\.[a-zA-Z0-9]+)/g

/**
 * 将正文中的文件路径包成可点击的 span。
 *
 * 关键约束：只在文本节点上做替换。早期实现直接在 HTML 字符串上跑替换，
 * 会把链接地址里的路径片段（如 http://a.com/dir/file.md）也换成标签，
 * 标签内容被注入 href 属性后变成 `htt<span class="…"` 这类畸形地址，
 * 点击即导航到 http://wails.localhost/… 导致整个界面被 404 顶掉。
 */
function linkifyFilePaths(html: string): string {
  const doc = new DOMParser().parseFromString(html, 'text/html')
  const walker = doc.createTreeWalker(doc.body, NodeFilter.SHOW_TEXT)
  const textNodes: Text[] = []
  while (walker.nextNode()) {
    const node = walker.currentNode as Text
    const parent = node.parentElement
    // 链接与代码块内的文本不改写：避免破坏链接目标、污染代码内容
    if (!parent || parent.closest('a, code, pre')) continue
    textNodes.push(node)
  }

  for (const node of textNodes) {
    const source = node.nodeValue || ''
    FILE_PATH_RE.lastIndex = 0
    if (!FILE_PATH_RE.test(source)) continue
    FILE_PATH_RE.lastIndex = 0

    const frag = doc.createDocumentFragment()
    let cursor = 0
    let match: RegExpExecArray | null
    while ((match = FILE_PATH_RE.exec(source)) !== null) {
      const path = match[1]
      if (match.index > cursor) frag.appendChild(doc.createTextNode(source.slice(cursor, match.index)))
      const link = doc.createElement('span')
      link.className = 'file-path-link'
      link.setAttribute('data-path', path.replace(/[,，;；:：]+$/, ''))
      link.title = t('aiMarkdown.openFileTitle')
      link.textContent = path
      frag.appendChild(link)
      cursor = match.index + match[0].length
    }
    if (cursor < source.length) frag.appendChild(doc.createTextNode(source.slice(cursor)))
    node.parentNode?.replaceChild(frag, node)
  }

  return doc.body.innerHTML
}

/** 引用标签点击的接管钩子：面板可借此滚动定位到回答下方展开的对应引用卡片 */
export interface AIMarkdownClickOptions {
  onRefTag?: (index: number) => void
}

/**
 * AI 正文点击代理（配合 formatAIMarkdown 的 v-html 使用）：
 * 文件路径链接 → 打开文件；引用标签 → 交给 onRefTag 处理，
 * 未注入钩子时回退为滚动到页面上对应的参考文件卡片并高亮。
 */
export async function handleAIMarkdownClick(
  e: MouseEvent,
  options: AIMarkdownClickOptions = {}
): Promise<void> {
  const target = e.target as HTMLElement
  if (target.classList.contains('file-path-link')) {
    const path = target.getAttribute('data-path')
    if (path) {
      try {
        await OpenFile(path)
      } catch (err) {
        console.error('Failed to open file:', err)
      }
    }
  } else if (target.classList.contains('ref-tag')) {
    const refIndex = target.getAttribute('data-ref-index')
    if (!refIndex) return
    if (options.onRefTag) {
      options.onRefTag(Number(refIndex))
      return
    }
    // 回退：滚动到对应的引用卡片（按类名+序号定位，兼容侧边助手与 Nova 参考文件卡片）
    const refCard = document.querySelector(
      `.ref-card[data-ref-index="${refIndex}"], .nova-ref-card[data-ref-index="${refIndex}"], .ai-ref-card[data-ref-index="${refIndex}"]`
    )
    if (refCard) {
      refCard.scrollIntoView({ behavior: 'smooth', block: 'center' })
      refCard.classList.add('ref-card-highlight')
      setTimeout(() => refCard.classList.remove('ref-card-highlight'), 2000)
    }
  }
}

/** 从路径提取文件名 */
export function getFileBaseName(path: string): string {
  return path.split(/[/\\]/).pop() || path
}
