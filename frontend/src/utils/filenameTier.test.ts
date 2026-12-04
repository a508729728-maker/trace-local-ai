/**
 * filenameTier.test.ts - 文件名命中档位单测（P2）
 * 规则与 Go 端 internal/execution/ranker.go FilenameTier 逐条对齐。
 */

import { describe, it, expect } from 'vitest'
import { filenameTier, normalizeFilenameForMatch, sortByFilenameTier } from './filenameTier'

describe('filenameTier（与 Go ranker.FilenameTier 同规则）', () => {
  it('归一化：小写 + 去分隔符与空白，保留 +/#', () => {
    expect(normalizeFilenameForMatch('01-架构_设计 方案.MD')).toBe('01架构设计方案md')
    expect(normalizeFilenameForMatch('C++ 笔记.md')).toBe('c++笔记md')
  })

  it('tier2：归一化 query 是 basename 的子串', () => {
    expect(filenameTier('架构设计', 'D:\\docs\\01-架构设计方案.md')).toBe(2)
  })

  it('tier2：查询带一致扩展名时先剥离再匹配', () => {
    expect(filenameTier('01-架构设计方案.md', 'D:\\docs\\01-架构设计方案.md')).toBe(2)
  })

  it('tier2：全部 query token 命中 basename', () => {
    expect(filenameTier('架构 方案', 'D:\\docs\\01-架构设计方案.md')).toBe(2)
  })

  it('tier1：任一 token 命中（非全部）', () => {
    expect(filenameTier('架构 支付', 'D:\\docs\\01-架构设计方案.md')).toBe(1)
  })

  it('tier0：未命中 / 空查询 / 空路径', () => {
    expect(filenameTier('支付', 'D:\\docs\\01-架构设计方案.md')).toBe(0)
    expect(filenameTier('', 'D:\\docs\\01-架构设计方案.md')).toBe(0)
    expect(filenameTier('架构', '')).toBe(0)
  })

  it('sortByFilenameTier：高档前置、档内保持原序、返回新数组', () => {
    const items = [
      { path: 'D:\\a\\安全检查清单.pdf' },
      { path: 'D:\\a\\项目报告.pdf' },
      { path: 'D:\\a\\架构评审纪要.pdf' },
      { path: 'D:\\a\\报告-终版.pdf' },
    ]
    const sorted = sortByFilenameTier(items, '报告', x => x.path)
    expect(sorted.map(x => x.path)).toEqual([
      'D:\\a\\项目报告.pdf', // tier2，原序在前
      'D:\\a\\报告-终版.pdf', // tier2
      'D:\\a\\安全检查清单.pdf', // tier0，档内原序
      'D:\\a\\架构评审纪要.pdf',
    ])
    expect(items[0].path).toBe('D:\\a\\安全检查清单.pdf') // 原数组不被改写
  })
})
