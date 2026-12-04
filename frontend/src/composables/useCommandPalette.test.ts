/**
 * useCommandPalette 单测（命令面板交互状态机）。
 *
 * 覆盖关键行为约束：
 *   1. Enter 分流：待提交新查询 → onSubmit；已提交 → 激活高亮条目；
 *      无条目且无待提交 → onSubmit 兜底
 *   2. Tab 在文件/AI 两窗格间切换焦点
 *   3. ↑/↓ 在文件窗格内循环移动高亮；条目变更时高亮复位
 *   4. Esc 关闭面板并回调 onClose（清空动作由组装层处理）
 *   5. 键盘监听仅在打开期间挂载 window，关闭后摘除（零常态干扰）
 *   6. visibleEntries 按 maxVisible 截断
 */

import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { defineComponent } from 'vue'
import { useCommandPalette, type CommandPaletteOptions, type PaletteEntry } from './useCommandPalette'

function entry(title: string, kind: PaletteEntry['kind'] = 'file'): PaletteEntry {
  return { kind, key: `${kind}:${title}`, title, activate: vi.fn() }
}

function mountPalette(options: Partial<CommandPaletteOptions> = {}) {
  const opts: CommandPaletteOptions = {
    onActivate: vi.fn(),
    onSubmit: vi.fn(),
    onClose: vi.fn(),
    isPendingSubmit: () => false,
    maxVisible: 3,
    ...options,
  }
  let palette!: ReturnType<typeof useCommandPalette>
  const Harness = defineComponent({
    setup() {
      palette = useCommandPalette(opts)
      return () => null
    },
  })
  mount(Harness)
  return { palette, opts }
}

/** 以真实 DOM 事件流经 window 监听器（capture）派发按键 */
function pressKey(key: string, init: KeyboardEventInit = {}) {
  window.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true, ...init }))
}

function fireKey(target: EventTarget, key: string, init: KeyboardEventInit = {}) {
  target.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true, ...init }))
}

beforeEach(() => {
  document.body.innerHTML = ''
})

describe('命令面板：开关与键盘监听生命周期', () => {
  it('未打开时键盘事件不产生任何效果（监听未挂载）', () => {
    const { palette, opts } = mountPalette()
    palette.setActiveEntries([entry('a.txt'), entry('b.txt')])
    fireKey(window, 'Enter')
    fireKey(window, 'Escape')
    expect(opts.onSubmit).not.toHaveBeenCalled()
    expect(opts.onClose).not.toHaveBeenCalled()
    expect(palette.open.value).toBe(false)
  })

  it('Esc 关闭面板并回调 onClose；关闭后监听摘除', () => {
    const { palette, opts } = mountPalette()
    palette.openPalette()
    expect(palette.open.value).toBe(true)
    fireKey(window, 'Escape')
    expect(opts.onClose).toHaveBeenCalledTimes(1)
    expect(palette.open.value).toBe(false)
    // 关闭后再次派发 Esc：不再触发回调（监听已摘除）
    fireKey(window, 'Escape')
    expect(opts.onClose).toHaveBeenCalledTimes(1)
  })

  it('Ctrl+K 语义由 App 层处理；面板只响应 Tab/Esc/箭头/Enter', () => {
    const { palette, opts } = mountPalette()
    palette.openPalette()
    fireKey(window, 'k', { ctrlKey: true })
    expect(opts.onClose).not.toHaveBeenCalled()
    expect(palette.open.value).toBe(true)
  })
})

describe('命令面板：Enter 提交/激活分流', () => {
  it('待提交新查询：Enter 走 onSubmit（意图分流搜索）', () => {
    const { palette, opts } = mountPalette({
      isPendingSubmit: () => true,
    })
    palette.setActiveEntries([entry('a.txt')])
    palette.openPalette()
    fireKey(window, 'Enter')
    expect(opts.onSubmit).toHaveBeenCalledTimes(1)
    expect(opts.onActivate).not.toHaveBeenCalled()
  })

  it('已提交（结果就绪）：Enter 激活当前高亮条目', () => {
    const { palette, opts } = mountPalette()
    const a = entry('a.txt')
    const b = entry('b.txt')
    palette.setActiveEntries([a, b])
    palette.openPalette()
    fireKey(window, 'ArrowDown')
    fireKey(window, 'Enter')
    expect(opts.onActivate).toHaveBeenCalledTimes(1)
    expect(opts.onActivate).toHaveBeenCalledWith(b)
  })

  it('无条目且无待提交：Enter 兜底走 onSubmit', () => {
    const { palette, opts } = mountPalette()
    palette.setActiveEntries([])
    palette.openPalette()
    fireKey(window, 'Enter')
    expect(opts.onSubmit).toHaveBeenCalledTimes(1)
    expect(opts.onActivate).not.toHaveBeenCalled()
  })

  it('激活动作闭包由条目自带（组装层注入 open* 链路）', () => {
    // 生产组装层的 onActivate 即 entry => entry.activate()，此处同构验证转发链
    const { palette } = mountPalette({ onActivate: e => e.activate() })
    const a = entry('a.txt')
    palette.setActiveEntries([a])
    palette.openPalette()
    fireKey(window, 'Enter')
    expect(a.activate).toHaveBeenCalledTimes(1)
  })
})

describe('命令面板：Tab 焦点窗格与箭头导航', () => {
  it('Tab 在文件列表 ⇄ AI 回答间循环切换', () => {
    const { palette } = mountPalette()
    palette.openPalette()
    expect(palette.pane.value).toBe('files')
    fireKey(window, 'Tab')
    expect(palette.pane.value).toBe('ai')
    fireKey(window, 'Tab')
    expect(palette.pane.value).toBe('files')
  })

  it('↑/↓ 循环移动高亮；AI 窗格下不移动', () => {
    const { palette } = mountPalette()
    palette.setActiveEntries([entry('a'), entry('b'), entry('c')])
    palette.openPalette()
    expect(palette.activeIndex.value).toBe(0)
    fireKey(window, 'ArrowDown')
    expect(palette.activeIndex.value).toBe(1)
    fireKey(window, 'ArrowUp')
    fireKey(window, 'ArrowUp')
    expect(palette.activeIndex.value).toBe(2) // 0 → 反向绕回末尾
    fireKey(window, 'ArrowDown')
    expect(palette.activeIndex.value).toBe(0) // 正向绕回首条
    fireKey(window, 'Tab') // 切到 AI 窗格
    fireKey(window, 'ArrowDown')
    expect(palette.activeIndex.value).toBe(0) // AI 窗格不移动高亮
  })

  it('条目变更（新搜索结果）时高亮复位到首条', () => {
    const { palette } = mountPalette()
    palette.setActiveEntries([entry('a'), entry('b')])
    palette.openPalette()
    fireKey(window, 'ArrowDown')
    expect(palette.activeIndex.value).toBe(1)
    palette.setActiveEntries([entry('x'), entry('y')])
    expect(palette.activeIndex.value).toBe(0)
  })
})

describe('命令面板：visibleEntries 截断', () => {
  it('仅展示前 maxVisible 条（滚动浏览完整结果走主结果页）', () => {
    const { palette } = mountPalette({ maxVisible: 3 })
    palette.setActiveEntries([entry('1'), entry('2'), entry('3'), entry('4'), entry('5')])
    expect(palette.entries.value).toHaveLength(5)
    expect(palette.visibleEntries.value).toHaveLength(3)
    expect(palette.visibleEntries.value[2].title).toBe('3')
  })
})
