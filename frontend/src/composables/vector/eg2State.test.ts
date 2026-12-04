/**
 * EG2 生命周期状态机契约门禁（v0.3.48）：
 * 锁定「插件端 eg2_state 优先」「off 态绝不为 error（兜底推导短路）」两条不变式，
 * 防止「开关关闭却显示异常」的状态矛盾复发（2026-11-11 EG2 根因回归门禁）。
 */
import { describe, it, expect, beforeEach } from 'vitest'
import { defineComponent } from 'vue'
import { mount } from '@vue/test-utils'
import { useVectorStatus } from '../useVectorStatus'
import {
  multimodalMode, eg2Ready, eg2Downloaded, eg2Downloading, eg2Loading, eg2DlError,
  eg2Importing, eg2BackendState, pluginManagerState
} from './vectorStatusStore'

/** 测试宿主：在 setup 上下文中调用 useVectorStatus，暴露组合函数供断言 */
const Host = defineComponent({
  setup(_, { expose }) {
    const status = useVectorStatus()
    expose({ status })
    return () => null
  }
})

function mountHost() {
  const wrapper = mount(Host)
  return (wrapper.vm as unknown as { status: ReturnType<typeof useVectorStatus> }).status
}

function resetEg2Store() {
  multimodalMode.value = 'off'
  eg2Ready.value = false
  eg2Downloaded.value = false
  eg2Downloading.value = false
  eg2Loading.value = false
  eg2DlError.value = ''
  eg2Importing.value = false
  eg2BackendState.value = ''
  pluginManagerState.value = 'unloaded'
}

describe('EG2 状态机（eg2State 契约）', () => {
  beforeEach(resetEg2Store)

  it('插件端 eg2_state 优先：error + 残留错误 → error', () => {
    eg2BackendState.value = 'error'
    eg2DlError.value = '所有镜像源均下载失败'
    const { eg2State } = mountHost()
    expect(eg2State.value).toBe('error')
  })

  it('插件端 eg2_state 优先：downloading 覆盖本地残留错误', () => {
    eg2BackendState.value = 'downloading'
    eg2DlError.value = '单源失败重试中'
    const { eg2State } = mountHost()
    expect(eg2State.value).toBe('downloading')
  })

  it('importing 为前端本地流程态，优先于插件端 eg2_state', () => {
    eg2BackendState.value = 'downloading'
    eg2Importing.value = true
    const { eg2State } = mountHost()
    expect(eg2State.value).toBe('importing')
  })

  it('插件端 ready 契约直达绿色徽标', () => {
    eg2BackendState.value = 'ready'
    const { eg2State } = mountHost()
    expect(eg2State.value).toBe('ready')
  })

  // —— off 短路（旧版插件未下发 eg2_state 时的兜底推导）——
  it('off 态兜底：残留错误不构成 error（核心契约）', () => {
    multimodalMode.value = 'off'
    eg2DlError.value = '下载失败: timeout'
    const { eg2State } = mountHost()
    expect(eg2State.value).toBe('not_downloaded')
  })

  it('off 态兜底：预下载完成显示 downloaded（中性预下载态）', () => {
    multimodalMode.value = 'off'
    eg2Downloaded.value = true
    eg2DlError.value = '下载失败: timeout'
    const { eg2State } = mountHost()
    expect(eg2State.value).toBe('downloaded')
  })

  it('eg2 启用态兜底：错误消息构成 error', () => {
    multimodalMode.value = 'eg2'
    eg2DlError.value = '所有镜像源均下载失败'
    const { eg2State } = mountHost()
    expect(eg2State.value).toBe('error')
  })

  it('off 态全组合扫描：兜底推导永不产出 error', () => {
    multimodalMode.value = 'off'
    const { eg2State } = mountHost()
    for (const downloaded of [false, true]) {
      for (const ready of [false, true]) {
        for (const running of [false, true]) {
          for (const loading of [false, true]) {
            for (const errMsg of ['', '下载失败: timeout', '嵌入器初始化失败']) {
              eg2Downloaded.value = downloaded
              eg2Ready.value = ready
              eg2Downloading.value = running
              eg2Loading.value = loading
              eg2DlError.value = errMsg
              expect(eg2State.value).not.toBe('error')
            }
          }
        }
      }
    }
  })

  it('插件端 eg2_state 优先级高于本地 off 短路（正常情况下后端契约保证 off 不下发 error）', () => {
    // 锁定优先级：前端尊重插件端判定（插件端 deriveEG2State 已含 off 契约，off 态不会下发 error）
    multimodalMode.value = 'off'
    eg2BackendState.value = 'error'
    const { eg2State } = mountHost()
    expect(eg2State.value).toBe('error')
  })
})
