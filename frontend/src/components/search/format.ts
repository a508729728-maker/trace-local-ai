/**
 * 搜索结果展示用纯格式化函数（无状态、无依赖，供各哑组件共用）。
 * 逻辑逐字搬运自原 SearchComponent.vue，拆分时不做任何行为变更。
 */

/** 将本地文件路径转为前端可加载的 file:// URL */
export function toFileUrl(path: string): string {
  return 'file:///' + path.replace(/\\/g, '/')
}

/** 从路径中提取文件名 */
export function fileNameFromPath(path: string): string {
  const parts = path.split(/[\\/]/)
  return parts[parts.length - 1] || path
}

export const formatSize = (size: number): string => {
  if (size < 1024) return `${size} B`
  if (size < 1024 * 1024) return `${(size / 1024).toFixed(1)} KB`
  if (size < 1024 * 1024 * 1024) return `${(size / (1024 * 1024)).toFixed(1)} MB`
  return `${(size / (1024 * 1024 * 1024)).toFixed(1)} GB`
}

export const formatDate = (timestamp: number): string => {
  if (!timestamp) return ''
  const date = new Date(timestamp)
  return date.toLocaleString()
}

/** 毫秒 → mm:ss（超过 1 小时用 hh:mm:ss），用于音视频切片的命中时间段展示 */
export const formatClock = (ms: number): string => {
  const total = Math.max(0, Math.floor(ms / 1000))
  const h = Math.floor(total / 3600)
  const m = Math.floor((total % 3600) / 60)
  const s = total % 60
  const pad = (n: number) => String(n).padStart(2, '0')
  return h > 0 ? `${pad(h)}:${pad(m)}:${pad(s)}` : `${pad(m)}:${pad(s)}`
}

/** 音视频切片命中区间 → "00:35 - 01:05" */
export const formatTimeRange = (startMs: number, endMs: number): string =>
  `${formatClock(startMs)} - ${formatClock(endMs)}`
