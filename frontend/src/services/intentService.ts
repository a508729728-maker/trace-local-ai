/**
 * 统一搜索框意图路由（前端消费层）。
 *
 * 职责单一：把「用户输入」翻译成「搜索 or AI」的路由决策。
 * 判定逻辑由后端纯本地规则引擎（IntentRouter）提供，前端不重复实现规则；
 * 后端不可用/异常时一律回落 unknown（普通搜索），保证搜索主链路不受影响。
 */

import { ClassifyIntent } from '../../wailsjs/go/app/SearchService'

/** 与后端 Intent.String() 对齐的意图类别 */
export type SearchIntent = 'url' | 'path' | 'action' | 'question' | 'ai' | 'unknown'

/** 本地意图判定（后端纯规则，单次 ≤1ms）；失败回落 unknown */
export async function classifyIntent(query: string): Promise<SearchIntent> {
  const q = (query || '').trim()
  if (!q) return 'unknown'
  try {
    const intent = (await ClassifyIntent(q)) as SearchIntent
    return intent || 'unknown'
  } catch (err) {
    console.error('意图判定失败，回落普通搜索:', err)
    return 'unknown'
  }
}

/**
 * 需要自动展开 AI 面板的意图：长句/疑问长句（ai）与短问句（question）。
 * 注意：这类查询依然会先跑本地搜索并渲染结果，AI 面板是并发叠加，不是替代。
 */
export function shouldRouteToAI(intent: SearchIntent): boolean {
  return intent === 'ai' || intent === 'question'
}
