/**
 * useSearchImpression - 搜索结果「实际可见」曝光采集（一期隐式反馈）。
 *
 * 为什么不用「渲染完成即曝光」：列表渲染 → 用户滚动 → 真正看到是有时间差的，
 * 渲染完成就计数会把长列表下方从未看过的结果算成曝光，污染分母。
 *
 * 规则（与《普通搜索隐式反馈权重方案_v1.0》一致）：
 * - 只有展示名次前 10 名参与（rank = 分页偏移 + 列表下标 + 1）；
 * - IntersectionObserver 可见（≥50% 面积）连续 ≥500ms 才计一次；
 * - 会话内按「查询 + 文件摘要」去重，同一结果不重复计曝光；
 * - 新搜索/结果集变化会重建观察器并取消上一轮未完成计时；
 * - 窗口失焦/页面隐藏立即取消计时，避免后台把不可见当可见。
 */
import { onBeforeUnmount, onMounted, watch, type Ref } from 'vue'
import type { FileResult } from '../services/searchGateway'

/** 可见时长阈值：连续可见 500ms 才计曝光 */
export const IMPRESSION_VISIBLE_MS = 500
/** 曝光只统计前 10 名 */
export const IMPRESSION_MAX_RANK = 10
/** 会话去重集合上限，超出后整体清空（只影响去重精度，不影响功能） */
const SESSION_DEDUPE_LIMIT = 2000

/** 会话级去重：跨列表实例复用，切换分类 Tab 再回来不会重复计曝光 */
const sessionReported = new Set<string>()

export interface UseSearchImpressionOptions {
  /** 当前查询（会话去重键的一部分） */
  queryKey: () => string
  /** 分页偏移：展示名次 = offset + index + 1 */
  rankOffset: () => number
  /** 命中一条曝光（已满足可见时长且已去重） */
  onImpression: (file: FileResult, rank: number) => void
}

/**
 * 在容器内为带 data-result-index 的元素绑定可见性观察。
 * 容器/结果集由调用方提供，本 composable 只负责「何时算看到」。
 */
export function useSearchImpression(
  container: Ref<HTMLElement | null>,
  results: () => FileResult[],
  options: UseSearchImpressionOptions
) {
  let observer: IntersectionObserver | null = null
  let generation = 0
  const timers = new Map<string, ReturnType<typeof setTimeout>>()

  function clearTimers() {
    timers.forEach(timer => clearTimeout(timer))
    timers.clear()
  }

  function disconnect() {
    generation++
    clearTimers()
    observer?.disconnect()
    observer = null
  }

  /** 重建观察器：结果集/查询/分页变化时调用，旧一轮计时立即作废 */
  function bind() {
    disconnect()
    const root = container.value
    if (!root || typeof IntersectionObserver === 'undefined') return

    const myGeneration = generation
    observer = new IntersectionObserver(entries => {
      if (myGeneration !== generation) return
      for (const entry of entries) {
        const el = entry.target as HTMLElement
        const index = Number(el.dataset.resultIndex ?? '-1')
        if (!Number.isInteger(index) || index < 0) continue
        const file = results()[index]
        if (!file) continue

        const rank = options.rankOffset() + index + 1
        if (rank < 1 || rank > IMPRESSION_MAX_RANK) continue

        const key = `${options.queryKey()}|${file.file_key || file.path}`
        if (sessionReported.has(key)) continue

        if (entry.isIntersecting) {
          if (timers.has(key)) continue
          timers.set(key, setTimeout(() => {
            timers.delete(key)
            report(key, file, rank)
          }, IMPRESSION_VISIBLE_MS))
        } else {
          const timer = timers.get(key)
          if (timer) {
            clearTimeout(timer)
            timers.delete(key)
          }
        }
      }
    }, { threshold: 0.5 })

    root.querySelectorAll<HTMLElement>('[data-result-index]').forEach(el => observer?.observe(el))
  }

  function report(key: string, file: FileResult, rank: number) {
    if (sessionReported.size >= SESSION_DEDUPE_LIMIT) sessionReported.clear()
    sessionReported.add(key)
    options.onImpression(file, rank)
  }

  watch(
    () => `${options.queryKey()}|${options.rankOffset()}|${results().map(f => f.path).join('|')}`,
    bind,
    { flush: 'post' }
  )

  // 窗口失焦/页面隐藏：取消未完成计时（后台不可见，不能算曝光）
  const onBlur = () => clearTimers()
  const onFocus = () => bind()
  const onVisibility = () => {
    if (document.hidden) clearTimers()
    else bind()
  }

  onMounted(() => {
    bind()
    window.addEventListener('blur', onBlur)
    window.addEventListener('focus', onFocus)
    document.addEventListener('visibilitychange', onVisibility)
  })

  onBeforeUnmount(() => {
    window.removeEventListener('blur', onBlur)
    window.removeEventListener('focus', onFocus)
    document.removeEventListener('visibilitychange', onVisibility)
    disconnect()
  })

  return { bind, disconnect }
}
