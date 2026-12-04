import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { GetStatus, SetMode } from '../../wailsjs/go/app/ResourceService'
import { getShortErrorMessage } from './useErrorHandler'

// ===== 全局资源调度（节能 / 均衡 / 性能）=====
// 由主程序持有，主程序与所有插件共用；不依赖任何插件是否运行。
// 后端契约：ResourceService.GetStatus() / SetMode(mode) 均返回状态 JSON 字符串
// { mode, gear, gear_reason, ceiling }。
// 切换即时落盘并由主程序下发给插件（见 docs/技术规范/资源模式与档位联动方案_v1.0.md）。

/** 资源模式三档（与后端 power_mode 配置值一一对应） */
export type PowerMode = 'eco' | 'balanced' | 'performance'

/** 档位展示项（顺序即 UI 顺序） */
export interface PowerModeOption {
  value: PowerMode
  labelKey: string
  descKey: string
}

/** 三档展示配置（标签/说明走 i18n，避免组件内硬编码文案） */
export const POWER_MODE_OPTIONS: PowerModeOption[] = [
  { value: 'eco', labelKey: 'resource.eco', descKey: 'resource.ecoDesc' },
  { value: 'balanced', labelKey: 'resource.balanced', descKey: 'resource.balancedDesc' },
  { value: 'performance', labelKey: 'resource.performance', descKey: 'resource.performanceDesc' },
]

// 模块级单例：设置页与首页进度卡共用同一份状态，切页签不重复请求
const powerMode = ref<PowerMode>('balanced')
const powerModeGear = ref('')
const powerModeGearReason = ref('')
const powerModeLoading = ref(false)
const powerModeSaving = ref(false)
const powerModeError = ref('')

function isPowerMode(value: unknown): value is PowerMode {
  return value === 'eco' || value === 'balanced' || value === 'performance'
}

interface ResourceStatus {
  mode?: unknown
  gear?: unknown
  gear_reason?: unknown
}

function applyStatus(raw: string) {
  const parsed = JSON.parse(raw) as ResourceStatus
  if (isPowerMode(parsed?.mode)) powerMode.value = parsed.mode
  powerModeGear.value = typeof parsed?.gear === 'string' ? parsed.gear : ''
  powerModeGearReason.value = typeof parsed?.gear_reason === 'string' ? parsed.gear_reason : ''
}

export function useResourceMode() {
  const { t } = useI18n()

  /** 读取全局资源模式与当前调度档位；silent=true 用于轮询（不显示 loading，失败静默） */
  async function loadResourceMode(silent = false) {
    if (!silent) powerModeLoading.value = true
    try {
      applyStatus(await GetStatus())
      powerModeError.value = ''
    } catch (err) {
      powerModeGear.value = ''
      powerModeGearReason.value = ''
      console.warn('loadResourceMode error:', (err as Error).message)
    } finally {
      if (!silent) powerModeLoading.value = false
    }
  }

  /** 切换资源模式（乐观更新；后端拒绝则回滚并展示原因） */
  async function setPowerMode(mode: PowerMode) {
    if (mode === powerMode.value || powerModeSaving.value) return
    const previous = powerMode.value
    powerMode.value = mode
    powerModeSaving.value = true
    powerModeError.value = ''
    try {
      // 以后端回执为准（避免前端与服务端归一化结果不一致）
      applyStatus(await SetMode(mode))
    } catch (err) {
      powerMode.value = previous
      powerModeError.value = t('resource.saveFailed', {
        reason: getShortErrorMessage(err, t('resource.modeLabel')),
      })
    } finally {
      powerModeSaving.value = false
    }
  }

  return {
    powerMode,
    powerModeGear,
    powerModeGearReason,
    powerModeLoading,
    powerModeSaving,
    powerModeError,
    loadResourceMode,
    setPowerMode,
  }
}
