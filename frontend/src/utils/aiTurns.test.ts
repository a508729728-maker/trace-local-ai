/**
 * aiTurns 单测：多轮对话「提问 + 回答」分组边界。
 *
 * 分组错误会导致气泡串到错误的轮次里，属于纯逻辑问题，用表驱动固定住。
 */
import { describe, expect, it } from 'vitest'
import { groupMessagesIntoTurns, type TurnMessage } from './aiTurns'

const msg = (role: TurnMessage['role'], content = ''): TurnMessage & { content: string } => ({ role, content })

describe('groupMessagesIntoTurns', () => {
  it('一串问答合并为同一轮', () => {
    const turns = groupMessagesIntoTurns([msg('user', 'Q'), msg('assistant', 'A')])
    expect(turns).toHaveLength(1)
    expect(turns[0].user?.content).toBe('Q')
    expect(turns[0].assistant?.content).toBe('A')
  })

  it('多轮对话各自成块', () => {
    const turns = groupMessagesIntoTurns([
      msg('user', 'Q1'),
      msg('assistant', 'A1'),
      msg('user', 'Q2'),
      msg('assistant', 'A2'),
    ])
    expect(turns.map((t) => [t.user?.content, t.assistant?.content])).toEqual([
      ['Q1', 'A1'],
      ['Q2', 'A2'],
    ])
  })

  it('提问后回答未到达时保留只有提问的一轮', () => {
    const turns = groupMessagesIntoTurns([msg('user', 'Q1'), msg('user', 'Q2')])
    expect(turns).toHaveLength(2)
    expect(turns[0].assistant).toBeUndefined()
    expect(turns[1].user?.content).toBe('Q2')
  })

  it('系统消息独占一轮并截断当前轮', () => {
    const turns = groupMessagesIntoTurns([
      msg('user', 'Q1'),
      msg('system', 'boom'),
      msg('assistant', 'A-after-error'),
    ])
    expect(turns).toHaveLength(3)
    expect(turns[1].system?.content).toBe('boom')
    expect(turns[1].user).toBeUndefined()
    expect(turns[2].assistant?.content).toBe('A-after-error')
  })

  it('连续两条 assistant 时多余的一条另起一轮', () => {
    const turns = groupMessagesIntoTurns([
      msg('user', 'Q1'),
      msg('assistant', 'A1'),
      msg('assistant', 'A2'),
    ])
    expect(turns).toHaveLength(2)
    expect(turns[0].assistant?.content).toBe('A1')
    expect(turns[1].user).toBeUndefined()
    expect(turns[1].assistant?.content).toBe('A2')
  })

  it('空消息列表返回空分组', () => {
    expect(groupMessagesIntoTurns([])).toEqual([])
  })

  it('同一消息对象被复用，流式内容更新可透传', () => {
    const assistant = msg('assistant', '')
    const turns = groupMessagesIntoTurns([msg('user', 'Q'), assistant])
    assistant.content = 'streamed'
    expect(turns[0].assistant?.content).toBe('streamed')
  })
})
