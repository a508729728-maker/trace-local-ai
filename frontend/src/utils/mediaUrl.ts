/**
 * 本地媒体 URL 解析工具（知识库预览 / AI 回复内嵌媒体共用）。
 *
 * 背景：主窗口 origin 为 http://wails.localhost/，Chromium 禁止 http 页面加载
 * file:// 资源。主程序 AssetServer 提供回落通道 /localmedia/<base64url(绝对路径)>
 * （internal/app/local_media.go）：绝对路径 + 媒体扩展名白名单 + Range 流式，
 * 因此所有本地媒体统一转成该同源 URL 加载。
 *
 * 引用来源（相对路径基准）：
 *   - md 文档导入知识库：相对引用基于文档所在目录（source_path 的目录）；
 *   - 笔记推送知识库：正文以 media/<文件名> 相对引用，基准为笔记插件媒体目录
 *     （<plugins>/notes/runtime_cache/notes/media，经 PluginService.NotesMediaDir 下发）。
 */
import { NotesMediaDir } from '../../wailsjs/go/app/PluginService'

/** ==================== 媒体类型判定（与后端 plugin/media_kind.go 白名单对齐） ==================== */

const IMAGE_EXTS = ['jpg', 'jpeg', 'jfif', 'png', 'gif', 'bmp', 'webp', 'tiff', 'tif', 'ico', 'svg', 'avif', 'heic', 'heif']
const VIDEO_EXTS = ['mp4', 'avi', 'mkv', 'mov', 'wmv', 'flv', 'webm', 'm4v', 'mpg', 'mpeg', '3gp', 'ts', 'rmvb', 'rm']
const AUDIO_EXTS = ['mp3', 'wav', 'flac', 'aac', 'ogg', 'wma', 'm4a', 'opus', 'aiff', 'ape', 'amr', 'mid', 'midi']

export type MediaKind = 'image' | 'video' | 'audio' | ''

/** 按扩展名判定媒体类型；非媒体返回 '' */
export function mediaKindOf(src: string): MediaKind {
  const name = (src || '').split(/[/\\?#]/).pop() || ''
  const i = name.lastIndexOf('.')
  if (i < 0) return ''
  const ext = name.slice(i + 1).toLowerCase()
  if (IMAGE_EXTS.indexOf(ext) >= 0) return 'image'
  if (VIDEO_EXTS.indexOf(ext) >= 0) return 'video'
  if (AUDIO_EXTS.indexOf(ext) >= 0) return 'audio'
  return ''
}

/** ==================== 笔记媒体目录（惰性预取 + 同步缓存） ==================== */

let notesMediaDir = ''
let notesMediaDirReady = false

// 模块加载即发起绑定调用：主窗口启动后很快就有值，后续渲染直接用缓存
void Promise.resolve()
  .then(() => NotesMediaDir())
  .then((dir) => {
    notesMediaDir = (dir || '').trim()
    notesMediaDirReady = true
  })
  .catch(() => {
    notesMediaDirReady = true
  })

/** 等待笔记媒体目录就绪（预览弹窗打开前可 await，规避首帧竞态） */
export async function ensureNotesMediaDir(): Promise<void> {
  if (notesMediaDirReady) return
  await Promise.resolve()
    .then(() => NotesMediaDir())
    .then((dir) => {
      notesMediaDir = (dir || '').trim()
    })
    .catch(() => {})
  notesMediaDirReady = true
}

/** ==================== URL 构造 ==================== */

/** UTF-8 安全的 base64url（RawURLEncoding：无 padding，+/ → -_） */
function base64UrlEncode(s: string): string {
  const bytes = new TextEncoder().encode(s)
  let bin = ''
  for (let i = 0; i < bytes.length; i++) bin += String.fromCharCode(bytes[i])
  return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
}

/** 绝对磁盘路径 → 同源本地媒体 URL（/localmedia/<base64url>） */
export function localMediaUrl(absPath: string): string {
  return '/localmedia/' + base64UrlEncode(absPath.replace(/\//g, '\\'))
}

/** Windows 路径拼接（baseDir 为空时返回空串） */
function joinWinPath(baseDir: string, rel: string): string {
  if (!baseDir) return ''
  const sep = baseDir.endsWith('\\') || baseDir.endsWith('/') ? '' : '\\'
  return baseDir + sep + rel.replace(/\//g, '\\')
}

/**
 * 解析媒体引用为可加载 URL。
 * 规则依次为：data:/http(s) 原样；/localmedia/ 原样；file:/// 提取路径；
 * Windows 绝对路径直取；media/ 前缀走笔记媒体目录；其余相对路径基于 baseDir。
 * 解析失败（baseDir 缺失等）返回 ''，由调用方决定占位展示。
 */
export function resolveMediaSrc(rawSrc: string, baseDir?: string): string {
  const src = (rawSrc || '').trim().replace(/^[<"']+|[>"']+$/g, '')
  if (!src) return ''
  if (/^(data:|https?:\/\/)/i.test(src)) return src
  if (src.startsWith('/localmedia/')) return src
  if (/^file:/i.test(src)) {
    let p = src.replace(/^file:\/\//i, '')
    try {
      p = decodeURIComponent(p)
    } catch {
      /* 保持原样 */
    }
    p = p.replace(/^\/([A-Za-z]:)/, '$1') // file:///C:/x → C:/x
    return localMediaUrl(p)
  }
  if (/^[A-Za-z]:[\\/]/.test(src) || src.startsWith('\\\\')) {
    return localMediaUrl(src)
  }
  if (/^media\//i.test(src)) {
    if (!notesMediaDir) return ''
    return localMediaUrl(joinWinPath(notesMediaDir, src.slice(6)))
  }
  if (baseDir) {
    return localMediaUrl(joinWinPath(baseDir, src))
  }
  return ''
}

/** ==================== 文本中的媒体引用提取（引用卡缩略图用） ==================== */

export interface MediaRef {
  /** 原始引用（未解析） */
  src: string
  /** 媒体类型 */
  kind: MediaKind
}

const MD_IMAGE_RE = /!\[[^\]]*\]\(\s*<?([^)\s>]+)>?[^)]*\)/g
const HTML_MEDIA_RE = /<(?:img|video|audio|source)\b[^>]*?\bsrc\s*=\s*["']([^"']+)["']/gi

/**
 * 从文本（chunk/引用内容）中提取第一个媒体引用。
 * 覆盖 Markdown 图片语法与 img/video/audio/source 标签两种形态。
 */
export function extractFirstMediaRef(text: string): MediaRef | null {
  if (!text) return null
  let m: RegExpExecArray | null
  MD_IMAGE_RE.lastIndex = 0
  while ((m = MD_IMAGE_RE.exec(text)) !== null) {
    const kind = mediaKindOf(m[1])
    if (kind) return { src: m[1], kind }
  }
  HTML_MEDIA_RE.lastIndex = 0
  while ((m = HTML_MEDIA_RE.exec(text)) !== null) {
    const kind = mediaKindOf(m[1])
    if (kind) return { src: m[1], kind }
  }
  return null
}

/** ==================== HTML 媒体归一化（sanitize 之前跑） ==================== */

/** 音视频扩展名集合（img 标签指向音视频时替换为对应播放器标签） */
const VIDEO_SRC_RE = /\.(mp4|avi|mkv|mov|wmv|flv|webm|m4v|mpg|mpeg|3gp|ts|rmvb|rm)$/i
const AUDIO_SRC_RE = /\.(mp3|wav|flac|aac|ogg|wma|m4a|opus|aiff|ape|amr|mid|midi)$/i

/**
 * 归一化 HTML 中媒体标签的 src（img/video/audio/source）。
 * 在 DOMPurify 净化之前调用：产物为同源相对地址 /localmedia/…，可直接通过
 * DOMPurify 默认 URI 白名单；img 指向音视频文件时改写为带 controls 的播放器标签。
 */
export function normalizeMediaHtml(html: string, baseDir?: string): string {
  if (!html || html.indexOf('src') === -1) return html
  let doc: Document
  try {
    doc = new DOMParser().parseFromString(html, 'text/html')
  } catch {
    return html
  }

  const mediaNodes = Array.from(doc.querySelectorAll('img, video, audio, source'))
  for (const node of mediaNodes) {
    const raw = node.getAttribute('src')
    if (!raw) continue
    const resolved = resolveMediaSrc(raw, baseDir)
    if (!resolved) {
      node.removeAttribute('src')
      continue
    }
    node.setAttribute('src', resolved)

    // img 指向音视频 → 替换为播放器标签（Markdown 对 ![](x.mp4) 只会产出 img）
    if (node.tagName === 'IMG') {
      const isVideo = VIDEO_SRC_RE.test(resolved.split('?')[0])
      const isAudio = !isVideo && AUDIO_SRC_RE.test(resolved.split('?')[0])
      if (isVideo || isAudio) {
        const player = doc.createElement(isVideo ? 'video' : 'audio')
        player.setAttribute('controls', '')
        player.setAttribute('src', resolved)
        node.replaceWith(player)
      }
    }
  }
  return doc.body.innerHTML
}
