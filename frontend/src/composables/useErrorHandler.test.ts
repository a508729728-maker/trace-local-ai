/**
 * useErrorHandler 单测：错误文案必须按操作上下文分类。
 *
 * 背景：实测点「清理失效记录」（纯插件内 SQL，与大模型无关）时，插件忙碌导致
 * RPC 失败，却被统一翻译成「AI 助手暂不可用，请检查智能工坊插件的大模型配置」，
 * 用户误以为清理功能依赖大模型。aiContext=false 必须改指插件本身。
 */
import { describe, expect, it } from 'vitest'
import { getShortErrorMessage } from './useErrorHandler'

describe('getShortErrorMessage 按操作上下文分类', () => {
  it('AI 上下文：插件不可用仍指向大模型配置', () => {
    const msg = getShortErrorMessage(new Error('component unavailable'), 'AI 问答')
    expect(msg).toContain('大模型配置')
  })

  it('非 AI 上下文：插件不可用不得提大模型配置', () => {
    const msg = getShortErrorMessage(new Error('component unavailable'), '清理失效记录', { aiContext: false })
    expect(msg).not.toContain('大模型')
    expect(msg).toContain('智能工坊尚未就绪')
  })

  it('非 AI 上下文：插件忙碌超时走通用超时文案，不指向 AI', () => {
    const msg = getShortErrorMessage(new Error('context deadline exceeded'), '清理失效记录', { aiContext: false })
    expect(msg).not.toContain('AI')
    expect(msg).toContain('响应超时')
  })

  it('AI 上下文：插件忙碌超时给出 AI 专用提示', () => {
    const msg = getShortErrorMessage(new Error('context deadline exceeded'), 'AI 问答')
    expect(msg).toContain('AI 助手响应超时')
  })
})
