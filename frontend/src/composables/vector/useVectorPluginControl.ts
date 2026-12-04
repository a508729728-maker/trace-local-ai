/**
 * vector 域插件生命周期 + HTTP 健康端口 + 状态轮询控制。
 *
 * 说明：四类轮询定时器（statusTimer/indexStatusTimer/imageIndexTimer/httpStatusTimer）
 * 与其操作函数同处本模块，保证全局只有一份定时器状态。
 */
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { TriggerHook, GetVectorPluginHealthPort } from '../../../wailsjs/go/app/PluginService'
import { LoadPluginForConfig, StopLoadedPlugin, StartLoadedPlugin, GetPluginStatus } from '../../../wailsjs/go/app/PluginInstallService'
import {
  pluginManagerState, restartingPlugin, autoRecovering,
  healthPort, httpStatusAvailable, indexCount, imageIndexCount,
  fetchWithTimeout, withTimeout
} from './vectorStatusStore'
import { setStatus, addNotification, clearModuleNotifications } from './useVectorNotifications'
import { useVectorModelStatus } from './useVectorModelStatus'

// —— 轮询定时器与端口重试状态（模块级单例）——
let statusTimer: ReturnType<typeof setInterval> | null = null
let indexStatusTimer: ReturnType<typeof setInterval> | null = null
let imageIndexTimer: ReturnType<typeof setInterval> | null = null
let httpStatusTimer: ReturnType<typeof setInterval> | null = null
let currentPollingInterval = 5000

let healthPortRetryCount = 0
const HEALTH_PORT_RETRY_DELAYS = [2000, 4000, 8000]
const HEALTH_PORT_POLL_INTERVAL_SUCCESS = 30000
const HEALTH_PORT_POLL_INTERVAL_PENDING = 3000

/**
 * 重启连续失败计数：达到阈值后提示升级为引导性文案（禁用再启用 / 卸载重装），
 * 避免「重启 → 失败 → 重启」无出口循环。成功重启即清零。
 */
const RESTART_FAIL_GUIDE_THRESHOLD = 3
let restartFailCount = 0

export function useVectorPluginControl() {
  const { t } = useI18n()
  const { updateModelStatus, pluginActuallyRunning, syncManagerState } = useVectorModelStatus()

  /** 状态指示：根据管理器状态决定圆点样式与文案 */
  const statusIndicatorClass = computed(() => ({
    running: pluginActuallyRunning.value,
    loaded: pluginManagerState.value === 'loaded',
    error: pluginManagerState.value === 'error',
    loading: restartingPlugin.value
  }))

  function statusIndicatorText(): string {
    if (restartingPlugin.value) return t('common.loading')
    switch (pluginManagerState.value) {
      case 'running': return t('vector.pluginRunning')
      case 'loaded': return t('vector.pluginLoadedNotStarted')
      case 'error': return t('vector.pluginStateError')
      default: return t('vector.pluginUnloaded')
    }
  }

  // —— 健康检查端口（HTTP 通道：绕过 RPC 管道阻塞）——

  async function fetchHealthPort() {
    try {
      const port = await GetVectorPluginHealthPort()
      if (port > 0) {
        if (port !== healthPort.value) {
          healthPort.value = port
          httpStatusAvailable.value = false
          await testHttpEndpoint()
        }
        healthPortRetryCount = 0
        adjustHealthPollInterval(true)
        return
      }
      scheduleHealthPortRetry()
    } catch {
      healthPort.value = 0
      httpStatusAvailable.value = false
      scheduleHealthPortRetry()
    }
  }

  function scheduleHealthPortRetry() {
    if (healthPortRetryCount < HEALTH_PORT_RETRY_DELAYS.length) {
      const delay = HEALTH_PORT_RETRY_DELAYS[healthPortRetryCount]
      healthPortRetryCount++
      setTimeout(() => {
        fetchHealthPort()
      }, delay)
      adjustHealthPollInterval(false)
    } else {
      healthPortRetryCount = 0
      adjustHealthPollInterval(true)
    }
  }

  function adjustHealthPollInterval(success: boolean) {
    if (httpStatusTimer) {
      clearInterval(httpStatusTimer)
      httpStatusTimer = null
    }
    const interval = success ? HEALTH_PORT_POLL_INTERVAL_SUCCESS : HEALTH_PORT_POLL_INTERVAL_PENDING
    httpStatusTimer = setInterval(fetchHealthPort, interval)
  }

  async function testHttpEndpoint() {
    if (healthPort.value === 0) {
      httpStatusAvailable.value = false
      return
    }
    try {
      const response = await fetchWithTimeout(`http://127.0.0.1:${healthPort.value}/health`, 3000)
      if (response.ok) {
        httpStatusAvailable.value = true
      } else {
        httpStatusAvailable.value = false
      }
    } catch {
      httpStatusAvailable.value = false
    }
  }

  async function updateIndexStatusViaHTTP() {
    if (healthPort.value === 0 || !httpStatusAvailable.value) {
      return
    }
    try {
      const response = await fetchWithTimeout(`http://127.0.0.1:${healthPort.value}/status`, 3000)
      if (!response.ok) {
        return
      }
      const parsed = await response.json()
      if (parsed.count !== undefined && parsed.count >= 0) {
        indexCount.value = parsed.count
      }
      if (parsed.status === 'building' && currentPollingInterval !== 15000) {
        currentPollingInterval = 15000
        restartIndexTimers()
      } else if (parsed.status !== 'building' && currentPollingInterval === 15000) {
        currentPollingInterval = 5000
        restartIndexTimers()
      }
    } catch {
      httpStatusAvailable.value = false
      await fetchHealthPort()
    }
  }

  // —— 索引状态轮询 ——

  async function updateIndexStatus() {
    if (httpStatusAvailable.value) {
      await updateIndexStatusViaHTTP()
      return
    }
    try {
      const result = await withTimeout(TriggerHook('vector', 'vector.index_status', '{}'), 5000)
      const parsed = JSON.parse(result)
      if (parsed.count !== undefined && parsed.count >= 0) {
        indexCount.value = parsed.count
      }
      if (parsed.status === 'building' && currentPollingInterval !== 15000) {
        currentPollingInterval = 15000
        restartIndexTimers()
      } else if (parsed.status !== 'building' && currentPollingInterval === 15000) {
        currentPollingInterval = 5000
        restartIndexTimers()
      }
    } catch {
      // 修复：index_status 超时不代表插件未加载，不应修改 pluginEnabled
      // pluginEnabled 由 updateModelStatus() 通过 vector.get_status 钩子单独管理
      // 此处仅静默忽略索引状态查询超时，不影响插件状态显示
    }
  }

  /** 重启索引状态定时器（切换轮询频率时调用） */
  function restartIndexTimers() {
    if (indexStatusTimer) clearInterval(indexStatusTimer)
    if (imageIndexTimer) clearInterval(imageIndexTimer)
    indexStatusTimer = setInterval(updateIndexStatus, currentPollingInterval)
    imageIndexTimer = setInterval(updateImageIndexStatus, currentPollingInterval)
  }

  async function updateImageIndexStatus() {
    // 方案二：优先通过 HTTP /metrics 端点获取图像索引状态（绕过 RPC 管道）
    if (httpStatusAvailable.value && healthPort.value > 0) {
      try {
        const response = await fetchWithTimeout(`http://127.0.0.1:${healthPort.value}/metrics`, 3000)
        if (response.ok) {
          const parsed = await response.json()
          if (parsed.image_count !== undefined) {
            imageIndexCount.value = parsed.image_count
          }
          return
        }
      } catch {
        // HTTP 失败，降级到 RPC
      }
    }
    try {
      const result = await TriggerHook('vector', 'vector.image_index_status', '{}')
      const parsed = JSON.parse(result)
      if (parsed.count !== undefined) {
        imageIndexCount.value = parsed.count
      }
    } catch {
    }
  }

  // —— 插件生命周期 ——

  /** 重新加载插件（重新 Init + 注册 hooks 以修复坏状态）。
   *  重载前实际在运行 → 重载后自动恢复启动（避免点完"重新加载"插件仍卡在 loaded，
   *  切换/调用全部报 plugin not running，被迫卸载重装）；
   *  重载前未运行（首次安装/手动停止/明确禁用）→ 保持 loaded 待用户启动：
   *  手动停止是明确的运行意图，重新加载不得凭 enabled 自动拉起
   *  （2026-10-21 用户反馈「手动停止后被系统抢权限拉起」）；
   *  enabled 只表示「下次应用启动时自动加载」，不等于「立即运行」。
   *  设计原则「加载≠启动」：未启动的插件不会以轻量模式空转向量化 */
  async function restartPlugin() {
    if (restartingPlugin.value) return
    restartingPlugin.value = true
    setStatus('global', t('vector.reloadingPlugin'), 'info', { permanent: true })
    try {
      // 记录重载前的运行状态（查询失败按未运行处理，保持原语义）
      let wasRunning = false
      try {
        const st = await GetPluginStatus('vector')
        wasRunning = st?.state === 'running'
      } catch { /* ignore */ }
      // Step 1: 停止插件（幂等：未运行视为已停止，直接成功）
      await StopLoadedPlugin('vector')
      // 等待进程退出
      await new Promise(resolve => setTimeout(resolve, 3000))
      // Step 2: 重新加载（重新 Init + 注册 hooks，重置插件内部坏状态）
      await LoadPluginForConfig('vector')
      // Step 3: 重载前实际在运行 → 自动恢复启动；未运行保持 loaded 由用户决定
      const shouldStart = wasRunning
      if (shouldStart) {
        await StartLoadedPlugin('vector')
      }
      restartFailCount = 0
      clearModuleNotifications('global')
      addNotification('global', shouldStart ? t('vector.reloadSuccessRunning') : t('vector.reloadSuccess'), 'success')
      await updateModelStatus()
    } catch (err) {
      // 连续失败 ≥ 阈值：重启已无出口（后端自愈亦未能恢复），升级为引导性文案，
      // 建议禁用后重新启用或卸载重装，避免用户在「重启 → 失败」循环里打转
      restartFailCount += 1
      const message = restartFailCount >= RESTART_FAIL_GUIDE_THRESHOLD
        ? t('vector.reloadFailedGuided', { error: String(err) })
        : t('vector.reloadFailed', { error: String(err) })
      setStatus('global', message, 'error', { permanent: true })
    } finally {
      restartingPlugin.value = false
    }
  }

  /**
   * 自动恢复插件通信：出现「hook 未注册 / 进程未启动」类通信错误时，
   * 按「停止(如已加载) → 重新加载(Init+注册 hooks) → 启动」幂等全链路自愈，免去手动处理。
   * 已停止态（loaded）不自愈：loaded = 明确的停止意图（用户手动停止 / 启动前待命），
   * 通信报错本质是「插件没在跑」而非故障，自动拉起会违背停止意图——
   * 此时不做任何生命周期动作，仅提示用户手动启动；仅 running（进程在但 hooks 未注册，
   * 启动过渡态）与 unloaded（从未加载，首次使用）才全链路自愈。
   * 禁用态（enabled=false）不再一票否决：本函数仅在用户显式操作（切换向量模式等）失败后触发，
   * 操作本身即「要使用插件」的明确意图，自启用优先于遗留禁用态——
   * StartLoadedPlugin 成功后后端会持久化 enabled=true，旧数据遗留的禁用态随之自动修正；
   * 如需禁用插件请前往插件管理页操作。返回是否恢复成功。
   */
  async function autoRecoverVectorPlugin(): Promise<boolean> {
    if (autoRecovering.value) return false
    autoRecovering.value = true
    try {
      let st: { state?: string; enabled?: boolean } = {}
      try {
        st = (await GetPluginStatus('vector')) ?? {}
      } catch {
        return false
      }
      // 已停止态（loaded=安装后待启用 / stopped=用户手动停止）：尊重停止意图，
      // 不自动拉起（v0.7.9 实机日志确认：手动停止后点模式切换 → set_mode 报
      // "plugin not running" → 旧逻辑无条件 Start 违背停止意图）
      if (st.state === 'loaded' || st.state === 'stopped') {
        // loaded=安装后待启动（新装最常见），stopped=用户手动停止；两者都不自动拉起。
        // 文案必须区分：给新装用户看「手动停止」会误导
        if (st.state === 'loaded') {
          setStatus('global', t('vector.pluginNotStarted'), 'info', { autoDismissOnReady: true })
        } else {
          setStatus('global', t('vector.pluginStoppedNoAutoStart'), 'warning', { permanent: true, autoDismissOnReady: true })
        }
        return false
      }
      setStatus('global', t('vector.autoRecoveringComm'), 'info', { permanent: true })
      // 仅已加载（可能存在子进程）时先停止；unloaded 态 Stop 是空操作且白等 3 秒
      if (st.state && st.state !== 'unloaded') {
        await StopLoadedPlugin('vector')
        await new Promise(resolve => setTimeout(resolve, 3000))
      }
      await LoadPluginForConfig('vector')
      await StartLoadedPlugin('vector')
      clearModuleNotifications('global')
      addNotification('global', t('vector.autoRecoverSuccess'), 'success')
      // 等待插件内部就绪
      await new Promise(resolve => setTimeout(resolve, 1500))
      await syncManagerState()
      return pluginManagerState.value === 'running'
    } catch (err) {
      console.error('autoRecoverVectorPlugin failed:', err)
      setStatus('global', t('vector.autoRecoverFailed', { error: String(err) }), 'error', { permanent: true })
      return false
    } finally {
      autoRecovering.value = false
    }
  }

  // —— 底座轮询生命周期 ——

  /** 底座 4 轮询定时器统一启动（vector.vue onMounted 调用；llmHealthTimer 由组件自管） */
  function startPolling() {
    statusTimer = setInterval(updateModelStatus, 2000)
    indexStatusTimer = setInterval(updateIndexStatus, currentPollingInterval)
    imageIndexTimer = setInterval(updateImageIndexStatus, currentPollingInterval)
    // HTTP 健康检查端口轮询（每30秒检查一次端口是否变化）
    httpStatusTimer = setInterval(fetchHealthPort, HEALTH_PORT_POLL_INTERVAL_SUCCESS)
  }

  /** 底座 4 轮询定时器统一停止（vector.vue onUnmounted 调用） */
  function stopAllTimers() {
    if (statusTimer) {
      clearInterval(statusTimer)
      statusTimer = null
    }
    if (indexStatusTimer) {
      clearInterval(indexStatusTimer)
      indexStatusTimer = null
    }
    if (imageIndexTimer) {
      clearInterval(imageIndexTimer)
      imageIndexTimer = null
    }
    if (httpStatusTimer) {
      clearInterval(httpStatusTimer)
      httpStatusTimer = null
    }
  }

  return {
    statusIndicatorClass, statusIndicatorText,
    fetchHealthPort,
    restartPlugin, autoRecoverVectorPlugin,
    updateIndexStatus, updateImageIndexStatus,
    startPolling, stopAllTimers
  }
}
