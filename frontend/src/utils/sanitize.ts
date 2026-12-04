/**
 * 净化 marked 渲染出的 HTML，防止 RAG/LLM 内容注入 XSS（H-27/S-10/V2 整改）。
 * 使用 DOMPurify 替代正则白名单：正则字面匹配可被实体编码绕过
 * （如 `[x](java&#09;script:alert(1))`），DOMPurify 基于浏览器 HTML 解析器
 * 先解码实体再做协议/标签清洗，从解析层面阻断 mXSS 与 javascript: 注入。
 */
import DOMPurify from 'dompurify'

// marked 渲染常用的标签白名单（其余一律剥离）
const ALLOWED_TAGS = [
  'p', 'br', 'hr',
  'strong', 'em', 'b', 'i', 'u', 's', 'del', 'ins',
  'h1', 'h2', 'h3', 'h4', 'h5', 'h6',
  'ul', 'ol', 'li',
  'a', 'code', 'pre', 'blockquote', 'span', 'div',
  'table', 'thead', 'tbody', 'tr', 'th', 'td',
  'img',
  // 内嵌媒体（知识库文档/AI 回复中的图片、音频、视频，src 已由 mediaUrl.ts 归一化为同源 /localmedia/ 地址）
  'audio', 'video', 'source',
]

const ALLOWED_ATTR = ['href', 'title', 'target', 'rel', 'src', 'alt', 'controls']

/** 允许的链接协议：只放行绝对地址与页内锚点 */
const ALLOWED_LINK_PROTOCOL = /^(?:https?:\/\/|mailto:|#)/i

/**
 * FAQ 视频嵌入模式专用：B 站官方外链播放器（player.bilibili.com）。
 * 仅在内置 FAQ 文档渲染时启用（内容由 Go embed 提供，非不可信输入）；
 * AI/RAG 回复渲染不启用，模型输出的 iframe 仍被剥离（防提示注入挂载钓鱼页）。
 */
const IFRAME_EXTRA_TAGS = ['iframe']
const IFRAME_EXTRA_ATTRS = ['style', 'allow', 'allowfullscreen', 'scrolling', 'frameborder', 'border', 'framespacing', 'marginwidth', 'marginheight']
const BILIBILI_PLAYER_SRC = /^https:\/\/player\.bilibili\.com\/player\.html(\?|$)/i

/**
 * 链接地址兜底校验：只保留规范的绝对地址。
 * 相对地址、含空白/尖括号/引号的畸形地址一律剥离 href（保留文字），
 * 否则 WebView 会把畸形地址当相对路径解析，点击后导航到
 * http://wails.localhost/… 导致整个界面被 404 顶掉。
 */
DOMPurify.addHook('afterSanitizeAttributes', (node) => {
  // iframe 嵌入模式：仅放行 B 站官方外链播放器；协议相对地址补全 https
  if (node.tagName === 'IFRAME') {
    const src = (node.getAttribute('src') || '').trim().replace(/^\/\//, 'https://')
    if (!BILIBILI_PLAYER_SRC.test(src)) {
      node.removeAttribute('src')
    } else {
      node.setAttribute('src', src)
    }
    return
  }
  if (node.tagName !== 'A') return
  const href = (node.getAttribute('href') || '').trim()
  if (!href || !ALLOWED_LINK_PROTOCOL.test(href) || /[\s<>"']/.test(href)) {
    node.removeAttribute('href')
    return
  }
  node.setAttribute('href', href)
  if (node.getAttribute('target') === '_blank') {
    node.setAttribute('rel', 'noopener noreferrer')
  }
})

export function sanitizeHtml(html: string, opts?: { allowBilibiliPlayer?: boolean }): string {
  const cfg: Record<string, unknown> = {
    ALLOWED_TAGS,
    ALLOWED_ATTR,
    ALLOW_DATA_ATTR: false,
  }
  if (opts?.allowBilibiliPlayer) {
    cfg.ADD_TAGS = IFRAME_EXTRA_TAGS
    cfg.ADD_ATTR = IFRAME_EXTRA_ATTRS
  }
  return DOMPurify.sanitize(html, cfg)
}
