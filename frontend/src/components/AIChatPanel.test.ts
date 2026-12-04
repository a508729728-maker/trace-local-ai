/**
 * AIChatPanel 单测：多轮对话的区块隔离、左右气泡、参考来源展开。
 *
 * 这些是用户直接看到的契约（一轮一块、提问靠右、回答靠左、参考来源直接展开在回答下方），
 * 用组件测试固化，避免后续调整样式时把信息层级改回去。
 */
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import AIChatPanel from './AIChatPanel.vue'
import type { AIMessage } from '../composables/useAIConversation'
import type { Reference } from '../services/knowledgeBaseService'

vi.mock('../composables/usePreview', () => ({
  usePreview: () => ({ openFile: vi.fn() }),
}))

const ref = (index: number, name: string): Reference => ({
  index,
  source_file: `C:\\docs\\${name}`,
  title: name,
  chunk_id: `c${index}`,
  content: `片段 ${index}`,
  score: 0.9,
})

const mountPanel = (messages: AIMessage[], extra: Record<string, unknown> = {}) =>
  mount(AIChatPanel, {
    props: { messages, loading: false, showKbSelector: false, ...extra },
    global: { stubs: { ThinkingBlock: true } },
  })

describe('AIChatPanel 轮次区块', () => {
  it('一轮问答渲染为单个区块，提问靠右、回答靠左', () => {
    const wrapper = mountPanel([
      { role: 'user', content: '问题一' },
      { role: 'assistant', content: '回答一' },
    ])

    const turns = wrapper.findAll('.ai-turn')
    expect(turns).toHaveLength(1)
    expect(turns[0].find('.ai-row--user .ai-bubble--user').exists()).toBe(true)
    expect(turns[0].find('.ai-row--ai .ai-bubble--ai').exists()).toBe(true)
    expect(turns[0].find('.ai-avatar').exists()).toBe(true)
  })

  it('两轮问答渲染为两个独立区块', () => {
    const wrapper = mountPanel([
      { role: 'user', content: '问题一' },
      { role: 'assistant', content: '回答一' },
      { role: 'user', content: '问题二' },
      { role: 'assistant', content: '回答二' },
    ])
    expect(wrapper.findAll('.ai-turn')).toHaveLength(2)
  })

  it('系统消息独占区块并带错误态样式', () => {
    const wrapper = mountPanel([
      { role: 'user', content: '问题一' },
      { role: 'system', content: '出错了' },
    ])
    const systemTurn = wrapper.find('.ai-turn--system')
    expect(systemTurn.exists()).toBe(true)
    expect(systemTurn.text()).toContain('出错了')
  })

  it('等待回答时展示左侧思考气泡', () => {
    const wrapper = mountPanel([{ role: 'user', content: '问题一' }], {
      loading: true,
      statusText: '正在深度检索…',
    })
    const typing = wrapper.find('.ai-bubble--typing')
    expect(typing.exists()).toBe(true)
    expect(typing.text()).toContain('正在深度检索')
  })

  it('流式占位（回答为空）时不渲染空气泡，只显示思考气泡', () => {
    const wrapper = mountPanel(
      [
        { role: 'user', content: '问题一' },
        { role: 'assistant', content: '' },
      ],
      { loading: true }
    )
    expect(wrapper.findAll('.ai-bubble--ai')).toHaveLength(1)
    expect(wrapper.find('.ai-bubble--typing').exists()).toBe(true)
  })

  it('首字到达后思考气泡让位给真实回答', () => {
    const wrapper = mountPanel(
      [
        { role: 'user', content: '问题一' },
        { role: 'assistant', content: '正在输出' },
      ],
      { loading: true }
    )
    expect(wrapper.find('.ai-bubble--typing').exists()).toBe(false)
    expect(wrapper.find('.ai-bubble--ai').text()).toContain('正在输出')
  })
})

describe('AIChatPanel 页面跟随滚动', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  /** 固定页面几何：滚动位置 / 视口高 / 文档总高，返回 scrollTo spy */
  function stubPage(scrollY: number, viewport: number, total: number) {
    const scrollTo = vi.fn()
    vi.stubGlobal('scrollTo', scrollTo)
    Object.defineProperty(window, 'scrollY', { configurable: true, value: scrollY })
    Object.defineProperty(window, 'innerHeight', { configurable: true, value: viewport })
    Object.defineProperty(document.documentElement, 'scrollHeight', { configurable: true, value: total })
    return scrollTo
  }

  it('页面贴底时，新内容把页面一起向下带', async () => {
    const scrollTo = stubPage(1200, 800, 2000)
    const wrapper = mountPanel([{ role: 'user', content: '问题一' }])

    await wrapper.setProps({ messages: [{ role: 'user', content: '问题一' }, { role: 'assistant', content: '答' }] })
    await nextTick()
    await nextTick()

    expect(scrollTo).toHaveBeenCalled()
  })

  it('用户上滑阅读历史时绝不抢滚动', async () => {
    const scrollTo = stubPage(200, 800, 2000)
    const wrapper = mountPanel([{ role: 'user', content: '问题一' }])

    await wrapper.setProps({ messages: [{ role: 'user', content: '问题一' }, { role: 'assistant', content: '答' }] })
    await nextTick()
    await nextTick()

    expect(scrollTo).not.toHaveBeenCalled()
  })
})

describe('AIChatPanel 引用来源', () => {
  const messages: AIMessage[] = [
    { role: 'user', content: '问题一' },
    {
      role: 'assistant',
      content: '回答一，见 [来源1]',
      // 后端 Reference.Index 为 0-based 连续编号，卡片展示/定位时 +1 对齐正文 1-based 标注
      references: [ref(0, 'a.md'), ref(1, 'b.md')],
    },
  ]

  // 右键菜单 Teleport 到 body，每个用例后清理残留节点
  afterEach(() => {
    document.querySelectorAll('.ai-context-menu').forEach((el) => el.remove())
  })

  it('引用直接展开在回答下方：胶囊做标题，卡片列表不折叠', () => {
    const wrapper = mountPanel(messages)

    const pill = wrapper.find('.ai-ref-pill')
    expect(pill.exists()).toBe(true)
    expect(pill.text()).toContain('参考了 2 个文件')
    // 胶囊是标题标签，不再是可点击按钮
    expect(pill.element.tagName).not.toBe('BUTTON')

    // 引用卡片直接渲染在气泡内，无抽屉、无遮罩
    const cards = wrapper.findAll('.ai-ref-card')
    expect(cards).toHaveLength(2)
    expect(cards[0].text()).toContain('a.md')
    expect(cards[1].text()).toContain('b.md')
    expect(wrapper.find('.ai-bubble--ai .ai-refs').exists()).toBe(true)
    expect(document.body.querySelector('.ai-drawer-mask')).toBeNull()
    expect(document.body.querySelector('.ai-drawer')).toBeNull()
  })

  it('无引用的回答不渲染参考来源区', () => {
    const wrapper = mountPanel([
      { role: 'user', content: '问题一' },
      { role: 'assistant', content: '回答一' },
    ])
    expect(wrapper.find('.ai-refs').exists()).toBe(false)
  })

  it('点击正文 [来源N] 标签滚动定位并高亮对应卡片', async () => {
    const scrollIntoView = vi.fn()
    Element.prototype.scrollIntoView = scrollIntoView
    const wrapper = mountPanel(messages)

    const tag = wrapper.find('.ai-bubble--ai .ref-tag')
    expect(tag.exists()).toBe(true)
    await tag.trigger('click')
    await nextTick()
    await nextTick()

    expect(scrollIntoView).toHaveBeenCalled()
    const target = wrapper.find('.ai-ref-card[data-ref-index="1"]')
    expect(target.classes()).toContain('ref-card-highlight')
  })

  it('长引用摘要默认 4 行截断，可展开全文且不触发卡片跳转', async () => {
    const longRef: Reference = {
      ...ref(1, 'warranty.md'),
      content: '主要部件保修 12 个月、易损件保修 3 个月，人为损坏不在保修范围内。'.repeat(8),
    }
    const wrapper = mountPanel([
      { role: 'user', content: '保修政策是什么' },
      { role: 'assistant', content: '详见 [来源1]', references: [longRef] },
    ])

    const summary = wrapper.find('.ai-ref-summary')
    expect(summary.classes()).not.toContain('ai-ref-summary--expanded')

    const btn = wrapper.find('.ai-ref-expand')
    expect(btn.exists()).toBe(true)
    expect(btn.text()).toContain('展开全文')

    await btn.trigger('click')
    await nextTick()

    expect(wrapper.find('.ai-ref-summary').classes()).toContain('ai-ref-summary--expanded')
    expect(wrapper.find('.ai-ref-expand').text()).toContain('收起')
    // @click.stop：展开不应冒泡成"打开源文件"
    expect(wrapper.emitted('open-ref')).toBeUndefined()
  })
})
