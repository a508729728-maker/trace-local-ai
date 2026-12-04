/**
 * AI 对话轮次分组（纯函数，无 Vue 依赖）。
 *
 * 视图层需要把「用户提问 + AI 回答」当成一个整体区块渲染，
 * 这样多轮对话之间才有明确的视觉隔离；把分组逻辑抽出来便于单测固化边界。
 */

/** 参与分组的最小消息契约（AIMessage 结构满足该契约） */
export interface TurnMessage {
  role: 'user' | 'assistant' | 'system'
}

/** 一轮对话：用户提问 + 对应的 AI 回答；system 消息独占一轮（错误卡） */
export interface ChatTurn<T extends TurnMessage> {
  user?: T
  assistant?: T
  system?: T
}

/**
 * 按「user → assistant」切分轮次。
 *
 * 规则：
 * - `user` 开启新一轮；
 * - 紧随其后的第一条 `assistant` 归入本轮，多余的 `assistant` 另起一轮（兜底历史脏数据）；
 * - `system` 独占一轮并截断当前轮，避免错误卡被塞进上一轮的气泡里。
 */
export function groupMessagesIntoTurns<T extends TurnMessage>(messages: readonly T[]): ChatTurn<T>[] {
  const turns: ChatTurn<T>[] = []
  let current: ChatTurn<T> | null = null

  for (const msg of messages) {
    if (msg.role === 'user') {
      current = { user: msg }
      turns.push(current)
      continue
    }
    if (msg.role === 'assistant') {
      if (current && !current.assistant && !current.system) {
        current.assistant = msg
      } else {
        current = { assistant: msg }
        turns.push(current)
      }
      continue
    }
    turns.push({ system: msg })
    current = null
  }

  return turns
}
