/**
 * 页面级「跟随滚动」判据（纯函数，无 DOM 依赖）。
 *
 * AI 对话面板改为内容驱动高度后会不断向下生长，新内容落在视口之外，
 * 因此跟随滚动必须作用于页面而不是面板内部；此判据决定「是否该跟随」：
 * 只有用户当前就停在页面底部时才滚，上滑阅读历史时绝不抢滚动。
 */

/** 距底部容差：小于该值即视为「已贴底」，吸收像素级抖动 */
export const SCROLL_FOLLOW_SLACK_PX = 120

/**
 * 页面是否贴底（可跟随新内容）。
 *
 * @param scrollY       当前纵向滚动位置
 * @param viewportHeight 视口高度
 * @param scrollHeight  文档总高度
 * @param slack         容差，默认 120px
 */
export function isPageAtBottom(
  scrollY: number,
  viewportHeight: number,
  scrollHeight: number,
  slack: number = SCROLL_FOLLOW_SLACK_PX
): boolean {
  return scrollHeight - (scrollY + viewportHeight) < slack
}
