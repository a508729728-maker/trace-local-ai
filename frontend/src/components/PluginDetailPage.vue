<script lang="ts" setup>
import { ref, onMounted, onUnmounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { GetPluginStatus, LoadPluginForConfig, StartLoadedPlugin, StopLoadedPlugin, UninstallPlugin } from '../../wailsjs/go/app/PluginInstallService'
import VectorPluginConfig from './plugins/vector.vue'
import HolomediaPluginConfig from './plugins/holomedia.vue'
import QdrantEngineConfig from './plugins/qdrant_engine.vue'
import SkillsPluginConfig from './plugins/skills.vue'
import { getShortErrorMessage } from '../composables/useErrorHandler'
import { useToast } from '../composables/useToast'
import PluginUninstallConfirm from './PluginUninstallConfirm.vue'

const props = defineProps<{ pluginId: string }>()

const { t } = useI18n()

interface PluginStatusInfo {
  id?: string
  name?: string
  state?: string
  [key: string]: unknown
}

const pluginInfo = ref<PluginStatusInfo | null>(null)
const loading = ref(true)
const unloading = ref(false)
const reloading = ref(false)
// 卸载确认弹窗显示开关
const showUninstallConfirm = ref(false)
// 子插件面板实例：面板通过 defineExpose 暴露 reload 动作时，宿主才渲染「重新加载插件」按钮
const pluginPanel = ref<any>(null)
const loadError = ref('')
const { toastMsg, toastType, showToast } = useToast()

let refreshTimer: ReturnType<typeof setInterval> | null = null

onMounted(async () => {
  await refreshPluginInfo()
  refreshTimer = setInterval(refreshPluginInfo, 3000)
})

onUnmounted(() => {
  if (refreshTimer) clearInterval(refreshTimer)
})

async function refreshPluginInfo() {
  try {
    const status = await GetPluginStatus(props.pluginId)
    pluginInfo.value = status
    loadError.value = ''
  } catch (err) {
    pluginInfo.value = null
    loadError.value = getShortErrorMessage(err, t('pluginDetail.query'))
  } finally {
    loading.value = false
  }
}

function getPluginComponent(id: string) {
  // 注册键可能是商城行 id（如 2），此时用 internal_id（工厂 id）匹配配置组件
  const key = pluginInfo.value?.internal_id || id
  if (key === 'vector') return VectorPluginConfig
  if (key === 'holomedia') return HolomediaPluginConfig
  if (key === 'qdrant_engine') return QdrantEngineConfig
  if (key === 'skills') return SkillsPluginConfig
  return null
}

function getStateName(state: string): string {
  const names: Record<string, string> = {
    unloaded: t('pluginDetail.stateUnloaded'),
    loaded: t('pluginDetail.stateLoaded'),
    running: t('pluginDetail.stateRunning'),
    error: t('pluginDetail.stateError'),
    stopped: t('pluginDetail.stateStopped'),
  }
  return names[state] || state
}

async function handleStart() {
  try {
    if (pluginInfo.value?.state === 'unloaded' || pluginInfo.value?.state === 'loaded') {
      await LoadPluginForConfig(props.pluginId)
    }
    // StartLoadedPlugin 后端走 StartPluginByUser：清除手动停止标记，恢复自愈语义
    await StartLoadedPlugin(props.pluginId)
    showToast(t('pluginDetail.toastStarted'), 'success')
    await refreshPluginInfo()
  } catch (err) {
    showToast(getShortErrorMessage(err, t('pluginDetail.start')), 'error')
  }
}

async function handleStop() {
  try {
    await StopLoadedPlugin(props.pluginId)
    showToast(t('pluginDetail.toastStopped'), 'success')
    await refreshPluginInfo()
  } catch (err) {
    showToast(getShortErrorMessage(err, t('pluginDetail.stop')), 'error')
  }
}

/** 重新加载插件：动作由插件面板自身实现（如智能工坊的「停止 → 重新 Init + 注册 hooks → 停在已加载」），
 *  宿主只负责按钮位置与禁用态，不介入语义。 */
async function handleReload() {
  const panel = pluginPanel.value
  if (!panel?.reload || reloading.value) return
  reloading.value = true
  try {
    await panel.reload()
    await refreshPluginInfo()
  } catch (err) {
    showToast(getShortErrorMessage(err, t('pluginDetail.reload')), 'error')
  } finally {
    reloading.value = false
  }
}

async function confirmUninstall(keepData: boolean) {
  showUninstallConfirm.value = false
  if (unloading.value) return
  unloading.value = true
  try {
    await UninstallPlugin(props.pluginId, keepData)
    showToast(keepData ? t('pluginDetail.toastUninstalledKeepData') : t('pluginDetail.toastUninstalled'), 'success')
  } catch (err) {
    showToast(getShortErrorMessage(err, t('pluginDetail.uninstall')), 'error')
  } finally {
    unloading.value = false
  }
}
</script>

<template>
  <div class="plugin-detail">
    <div v-if="loading" class="pd-loading">{{ $t('common.loading') }}</div>
    <div v-else-if="!pluginInfo" class="pd-empty">{{ loadError || $t('pluginDetail.pluginInfoNotFound') }}</div>
    <div v-else class="pd-content">
      <div class="pd-header">
        <div class="pd-info">
          <h2>{{ pluginInfo.name }}</h2>
          <span class="pd-version">v{{ pluginInfo.version }}</span>
          <span class="pd-state" :class="pluginInfo.blocked ? 'blocked' : pluginInfo.state">{{ pluginInfo.blocked ? $t('pluginDetail.stateBlocked') : getStateName(pluginInfo.state) }}</span>
        </div>
        <div class="pd-actions">
          <button
            v-if="pluginInfo.state === 'unloaded' || pluginInfo.state === 'loaded' || pluginInfo.state === 'stopped'"
            class="pd-btn pd-btn-start"
            @click="handleStart"
          >{{ $t('pluginDetail.start') }}</button>
          <button
            v-if="pluginInfo.state === 'running'"
            class="pd-btn pd-btn-stop"
            @click="handleStop"
          >{{ $t('pluginDetail.stop') }}</button>
          <button
            v-if="pluginInfo.state === 'error' && !pluginPanel?.reload"
            class="pd-btn pd-btn-start"
            @click="handleStart"
          >{{ $t('pluginDetail.reload') }}</button>
          <button
            v-if="pluginPanel?.reload"
            class="pd-btn pd-btn-reload"
            :disabled="reloading"
            :title="$t('pluginDetail.reloadPluginTooltip')"
            @click="handleReload"
          >{{ reloading ? $t('common.loading') : $t('pluginDetail.reloadPlugin') }}</button>
          <button
            class="pd-btn pd-btn-uninstall"
            :disabled="unloading"
            @click="showUninstallConfirm = true"
          >{{ unloading ? $t('pluginDetail.uninstalling') : $t('pluginDetail.uninstall') }}</button>
        </div>
      </div>
      <!-- 待配置（规范 §2.3）：与生命周期正交，不显示为「错误」；补齐配置后由用户显式启动 -->
      <div v-if="pluginInfo.blocked" class="pd-blocked-hint">
        {{ $t('pluginDetail.blockedHint', { reason: pluginInfo.blocked_reason || $t('pluginDetail.stateBlocked') }) }}
      </div>
      <div v-if="getPluginComponent(pluginId)" class="pd-config">
        <component :is="getPluginComponent(pluginId)" ref="pluginPanel" />
      </div>
      <div v-else class="pd-no-config">
        <p>{{ $t('pluginDetail.noConfigItems') }}</p>
      </div>
    </div>
    <PluginUninstallConfirm
      v-if="showUninstallConfirm"
      :plugin-name="pluginInfo?.name || props.pluginId"
      :plugin-id="props.pluginId"
      @confirm="confirmUninstall"
      @cancel="showUninstallConfirm = false"
    />
    <Transition name="toast">
      <div v-if="toastMsg" class="toast" :class="toastType">{{ toastMsg }}</div>
    </Transition>
  </div>
</template>

<style scoped>
.plugin-detail {
  display: flex;
  flex-direction: column;
  gap: 16px;
}
.pd-loading, .pd-empty, .pd-no-config {
  text-align: center;
  padding: 48px 24px;
  color: var(--text-muted);
  font-size: 14px;
}
.pd-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
  padding-bottom: 16px;
  border-bottom: 1px solid var(--border-accent);
}
.pd-info {
  display: flex;
  align-items: center;
  gap: 10px;
}
.pd-info h2 {
  font-size: 18px;
  color: var(--text-primary);
  margin: 0;
}
.pd-version {
  font-size: 12px;
  color: var(--text-muted);
  background: var(--primary-light);
  padding: 2px 8px;
  border-radius: 10px;
}
.pd-state {
  font-size: 12px;
  padding: 2px 10px;
  border-radius: 10px;
  font-weight: 500;
}
.pd-state.running {
  background: rgba(72, 187, 120, 0.1);
  color: #48bb78;
}
.pd-state.loaded {
  background: rgba(59, 130, 246, 0.1);
  color: #3b82f6;
}
.pd-state.unloaded {
  background: var(--bg-secondary);
  color: var(--text-muted);
}
.pd-state.error {
  background: rgba(255, 77, 79, 0.1);
  color: #ff4d4f;
}
/* 待配置：与「错误」区分（配置前置条件，不是故障） */
.pd-state.blocked {
  background: rgba(250, 173, 20, 0.12);
  color: #d48806;
}
.pd-blocked-hint {
  margin: 12px 0 0;
  padding: 10px 14px;
  border-radius: var(--border-radius);
  background: rgba(250, 173, 20, 0.1);
  border: 1px solid rgba(250, 173, 20, 0.35);
  color: #b8860b;
  font-size: 13px;
  line-height: 1.6;
}
.pd-actions {
  display: flex;
  gap: 8px;
}
.pd-btn {
  padding: 6px 16px;
  border-radius: var(--border-radius);
  font-size: 13px;
  font-weight: 500;
  cursor: pointer;
  border: none;
  transition: all var(--transition-speed);
}
.pd-btn-start {
  background: var(--primary-color);
  color: white;
}
.pd-btn-start:hover {
  opacity: 0.9;
}
.pd-btn-stop {
  background: var(--bg-secondary);
  color: var(--text-secondary);
  border: 1px solid var(--border-primary);
}
.pd-btn-stop:hover {
  border-color: var(--primary-color);
  color: var(--primary-color);
}
.pd-btn-reload {
  background: var(--bg-secondary);
  color: var(--text-secondary);
  border: 1px solid var(--border-primary);
}
.pd-btn-reload:hover {
  border-color: var(--primary-color);
  color: var(--primary-color);
}
.pd-btn-reload:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}
.pd-btn-uninstall {
  background: transparent;
  color: var(--text-muted);
  border: 1px solid transparent;
}
.pd-btn-uninstall:hover {
  color: #ff4d4f;
  border-color: rgba(255, 77, 79, 0.3);
}
.pd-btn-uninstall:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}
.pd-config {
  margin-top: 8px;
}
.toast {
  position: fixed;
  bottom: 24px;
  left: 50%;
  transform: translateX(-50%);
  padding: 10px 24px;
  border-radius: 8px;
  font-size: 13px;
  font-weight: 500;
  z-index: 1000;
  box-shadow: 0 4px 16px rgba(0, 0, 0, 0.15);
}
.toast.success {
  background: #48bb78;
  color: white;
}
.toast.error {
  background: #ff4d4f;
  color: white;
}
</style>
