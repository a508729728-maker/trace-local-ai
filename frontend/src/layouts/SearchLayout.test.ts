/**
 * SearchLayout 单测：视图切换时各区块的落位。
 *
 * 布局改动最容易回归的点是「split 下搜索框是否通栏」「stack 下三区块顺序是否错位」，
 * 这两点都是可直接断言的结构契约。
 */
import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import SearchLayout from './SearchLayout.vue'

const slots = {
  search: '<div class="stub-search" />',
  ai: '<div class="stub-ai" />',
  content: '<div class="stub-content" />',
}

const mountLayout = (mode: 'stack' | 'split' | 'minimal', withAI = true) =>
  mount(SearchLayout, {
    props: { mode },
    slots: withAI ? slots : { search: slots.search, content: slots.content },
  })

describe('SearchLayout', () => {
  it('stack：顺序为 搜索 → AI → 结果', () => {
    const wrapper = mountLayout('stack')
    const children = Array.from(wrapper.element.children).map((el) => el.className)
    expect(children).toEqual(['layout-search', 'stub-ai', 'layout-main'])
    expect(wrapper.find('aside.layout-ai').exists()).toBe(false)
  })

  it('split：搜索区独立成行，AI 移入右侧 aside', () => {
    const wrapper = mountLayout('split')
    const search = wrapper.find('.layout-search')
    expect(search.exists()).toBe(true)
    expect(search.find('.stub-search').exists()).toBe(true)

    const aside = wrapper.find('aside.layout-ai')
    expect(aside.exists()).toBe(true)
    expect(aside.find('.stub-ai').exists()).toBe(true)

    // 搜索框不再被关在左列里
    expect(wrapper.find('.layout-main .stub-search').exists()).toBe(false)
  })

  it('split：无 AI 插槽时不渲染右侧空栏', () => {
    const wrapper = mountLayout('split', false)
    expect(wrapper.find('aside.layout-ai').exists()).toBe(false)
  })

  it('minimal：不渲染 AI 区块与右栏', () => {
    const wrapper = mountLayout('minimal')
    expect(wrapper.find('.stub-ai').exists()).toBe(false)
    expect(wrapper.find('aside.layout-ai').exists()).toBe(false)
    expect(wrapper.find('.stub-content').exists()).toBe(true)
  })
})
