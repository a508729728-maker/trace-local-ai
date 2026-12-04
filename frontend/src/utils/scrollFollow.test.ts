/**
 * scrollFollow 单测：页面贴底判据。
 *
 * 该判据决定「流式输出时是否自动跟随滚动」，判错会导致用户读历史时
 * 被强行拽到底部，因此用表驱动把边界固定住。
 */
import { describe, expect, it } from 'vitest'
import { SCROLL_FOLLOW_SLACK_PX, isPageAtBottom } from './scrollFollow'

describe('isPageAtBottom', () => {
  it('刚好贴底时跟随', () => {
    expect(isPageAtBottom(1000, 800, 1800)).toBe(true)
  })

  it('距底部小于容差时仍视为贴底', () => {
    expect(isPageAtBottom(1000, 800, 1800 + SCROLL_FOLLOW_SLACK_PX - 1)).toBe(true)
  })

  it('距底部超过容差（用户上滑阅读）时不跟随', () => {
    expect(isPageAtBottom(700, 800, 1800)).toBe(false)
  })

  it('内容不足一屏时视为贴底', () => {
    expect(isPageAtBottom(0, 800, 800)).toBe(true)
  })

  it('支持自定义容差', () => {
    expect(isPageAtBottom(700, 800, 1800, 400)).toBe(true)
    expect(isPageAtBottom(700, 800, 1800, 50)).toBe(false)
  })
})
