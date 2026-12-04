/**
 * filenameTier - 文件名命中档位（P2 检索排序修复）
 *
 * 与 Go 端 internal/execution/ranker.go 的 FilenameTier 同规则移植（规则唯一来源在 Go 端，
 * 此处保持一致用于前端合并后重排）。用途：异步语义/知识库回填（search:results-augment）
 * 合并进结果列表后，把文件名精确命中的结果稳定前置，防止弱相关回填压过精确命中。
 *
 * 档位定义：
 *   2 = 归一化 query 是归一化 basename 的子串，或全部 query token 命中 basename
 *   1 = 任一 token 命中 basename
 *   0 = 未命中
 */

/** 归一化时剔除的「无词义」连接符；`+` `#` 等必须保留——否则 C++ / C# 会被归一化成 c 互相误命中 */
const SEPARATORS = new Set(['-', '_', '.', '·', '—', '–', '　'])

/** 归一化用于文件名匹配的字符串：小写 + 去分隔符与空白 */
export function normalizeFilenameForMatch(s: string): string {
  let out = ''
  for (const ch of s.toLowerCase()) {
    if (/\s/.test(ch) || SEPARATORS.has(ch)) continue
    out += ch
  }
  return out
}

/** 查询分词：按空白与分隔符切分后逐个归一化（与 Go filenameQueryTokens 同口径） */
function filenameQueryTokens(query: string): string[] {
  const tokens: string[] = []
  for (const f of query.split(/[\s\-_.·—–　]+/)) {
    const t = normalizeFilenameForMatch(f)
    if (t) tokens.push(t)
  }
  return tokens
}

/** 取 basename（兼容 / 与 \ 两种分隔符，对应 Go filepath.Base） */
function baseName(p: string): string {
  const i = Math.max(p.lastIndexOf('/'), p.lastIndexOf('\\'))
  return i >= 0 ? p.slice(i + 1) : p
}

/** 取扩展名（含点，无点则空串，对应 Go filepath.Ext） */
function extName(base: string): string {
  const i = base.lastIndexOf('.')
  return i >= 0 ? base.slice(i) : ''
}

/**
 * filenameTier 计算 query 对 path 的文件名命中档位。
 * 例：01-架构设计方案.md 的 basename 归一化为 "01架构设计方案"；
 * query="架构设计" → 2（子串命中）；query="架构 支付" → 1（仅一个 token 命中）。
 */
export function filenameTier(query: string, path: string): number {
  let q = query.trim()
  if (!q || !path) return 0
  const base = baseName(path)
  const ext = extName(base)
  // 用户可能输入带扩展名的完整文件名（如 "01-架构设计方案.md"）：扩展名与目标文件
  // 一致时先剥离，否则归一化后多出的 "md" 会破坏子串匹配。
  if (ext && q.length > ext.length && q.toLowerCase().endsWith(ext.toLowerCase())) {
    q = q.slice(0, q.length - ext.length)
  }
  // basename 去扩展名后再归一化：扩展名的 "." 属于分隔符，直接归一化会残留 "md"
  const baseNorm = normalizeFilenameForMatch(ext ? base.slice(0, base.length - ext.length) : base)
  if (!baseNorm) return 0
  const nq = normalizeFilenameForMatch(q)
  if (nq && baseNorm.includes(nq)) return 2
  const tokens = filenameQueryTokens(q)
  if (tokens.length === 0) return 0
  let hits = 0
  for (const tok of tokens) {
    if (baseNorm.includes(tok)) hits++
  }
  if (hits === 0) return 0
  return hits === tokens.length ? 2 : 1
}

/**
 * sortByFilenameTier 档位前置稳定排序：档位高的元素前移，档内保持输入顺序。
 * 对应 Go 端 SortByFilenameTier；差异：Go 原位重排，此处返回新数组（Vue 响应式友好）。
 * items 不足 2 条或 query 为空时原样返回（不改写引用）。
 */
export function sortByFilenameTier<T>(items: T[], query: string, getPath: (item: T) => string): T[] {
  if (items.length < 2 || !query) return items
  return items
    .map((item, i) => ({ item, i, tier: filenameTier(query, getPath(item)) }))
    .sort((a, b) => b.tier - a.tier || a.i - b.i)
    .map(x => x.item)
}
