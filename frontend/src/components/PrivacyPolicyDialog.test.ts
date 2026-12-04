/**
 * PrivacyPolicyDialog 单测：纯本地软件必须离线可读隐私政策全文。
 *
 * 背景：完整协议此前只托管在线上页面，断网或站点异常时打不开（实测该 URL 已 404）。
 * 本组件内置全文，线上链接仅作为「查看最新版本」的用户主动动作，
 * 因此渲染时不得发起任何网络请求。
 */
import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import PrivacyPolicyDialog from './PrivacyPolicyDialog.vue'

const mountDialog = () =>
  mount(PrivacyPolicyDialog, {
    props: { visible: true, policyVersion: '1.0', onlineUrl: 'https://example.invalid/policy.html' },
  })

describe('PrivacyPolicyDialog 本地全文', () => {
  it('visible=true 时渲染协议全文与主要章节', () => {
    const wrapper = mountDialog()
    const text = wrapper.text()
    expect(text).toContain('隐私政策')
    expect(text).toContain('本地文件索引')
    expect(text).toContain('AI 助手（分项授权）')
    expect(text).toContain('您的选择与控制')
  })

  it('渲染过程不发起网络请求（离线可读）', () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch' as never).mockImplementation(() => {
      throw new Error('不应在渲染隐私政策时发起网络请求')
    })
    const wrapper = mountDialog()
    expect(wrapper.text()).toContain('隐私政策')
    expect(fetchSpy).not.toHaveBeenCalled()
    fetchSpy.mockRestore()
  })

  it('点击在线链接仅触发事件，由父组件决定是否跳转', async () => {
    const wrapper = mountDialog()
    await wrapper.find('.privacy-policy-online').trigger('click')
    expect(wrapper.emitted('open-online')).toHaveLength(1)
  })

  it('visible=false 时不渲染', () => {
    const wrapper = mount(PrivacyPolicyDialog, {
      props: { visible: false, policyVersion: '1.0', onlineUrl: '' },
    })
    expect(wrapper.find('.privacy-policy-dialog').exists()).toBe(false)
  })
})
