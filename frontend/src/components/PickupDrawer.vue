<template>
  <!-- 无应用型插件（已卸载）时整体隐藏，避免残留悬浮入口 -->
  <div v-if="!loading && plugins.length > 0" class="pickup-drawer">
    <!-- 悬浮按钮：固定在右侧边缘中部，任何主题下常驻 -->
    <button class="pickup-fab" :class="{ active: open }" :title="$t('pickup.title')" @click="open = !open">
      <span class="pickup-fab-icon">🧩</span>
      <span class="pickup-fab-badge" v-if="runningCount > 0">{{ runningCount }}</span>
    </button>

    <!-- 抽屉面板 -->
    <transition name="drawer-slide">
      <div v-if="open" class="pickup-panel">
        <div class="pickup-panel-header">
          <span class="pickup-panel-title">🧩 {{ $t('pickup.title') }}</span>
          <button class="pickup-close" :title="$t('pickup.collapse')" @click="open = false">×</button>
        </div>
        <div class="pickup-panel-body">
          <div class="pickup-tip">{{ $t('pickup.tip') }}</div>
          <div v-if="loading" class="pickup-empty">{{ $t('common.loading') }}</div>
          <div v-else-if="plugins.length === 0" class="pickup-empty">{{ $t('pickup.emptyPlugins') }}</div>
          <template v-else>
            <div v-for="group in grouped" :key="group.name" class="pickup-group">
              <div class="pickup-group-title">{{ group.name }}</div>
              <div v-for="p in group.items" :key="p.id" class="pickup-item" :class="{ running: p.running }">
                <div class="pickup-item-icon">{{ p.icon || '🧩' }}</div>
                <div class="pickup-item-main">
                  <div class="pickup-item-name">
                    {{ p.name }}
                    <span v-if="p.running" class="pickup-running-dot" :title="$t('pickup.running')"></span>
                  </div>
                  <div class="pickup-item-desc">{{ p.description }}</div>
                </div>
                <div class="pickup-item-actions">
                  <button
                    class="pickup-btn pickup-btn-primary"
                    :disabled="busyId === p.id"
                    @click="toggleLaunch(p)"
                  >{{ p.running ? $t('pickup.bringToFront') : $t('pickup.launch') }}</button>
                  <label class="pickup-resident" :title="p.resident ? $t('pickup.residentOnTooltip') : $t('pickup.residentOffTooltip')">
                    <input
                      type="checkbox"
                      :checked="p.resident"
                      :disabled="busyId === p.id"
                      @change="toggleResident(p, ($event.target as HTMLInputElement).checked)"
                    />
                    <span>{{ $t('pickup.resident') }}</span>
                  </label>
                </div>
              </div>
            </div>
          </template>
        </div>
        <div class="pickup-panel-footer" v-if="statusMsg">{{ statusMsg }}</div>
      </div>
    </transition>
  </div>
</template>

<script lang="ts" setup>
import { ref, computed, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { ListAppPlugins, LaunchAppPlugin, SetAppPluginResident } from '../../wailsjs/go/app/PluginService'

interface AppPluginInfo {
  id: string
  name: string
  version: string
  description: string
  category: string
  icon: string
  enabled: boolean
  running: boolean
  resident: boolean
  auto_start: boolean
  window?: { width: number; height: number; min_width: number; min_height: number; resizable: boolean }
}

const { t } = useI18n()

const open = ref(false)
const loading = ref(true)
const plugins = ref<AppPluginInfo[]>([])
const busyId = ref('')
const statusMsg = ref('')

const runningCount = computed(() => plugins.value.filter((p) => p.running).length)

/** 按 "拾趣 / 子类" 分组展示 */
const grouped = computed(() => {
  const groups = new Map<string, AppPluginInfo[]>()
  for (const p of plugins.value) {
    let g = t('pickup.defaultGroup')
    if (p.category && p.category.includes('/')) {
      g = p.category.split('/')[0].trim()
    }
    if (!groups.has(g)) groups.set(g, [])
    groups.get(g)!.push(p)
  }
  return Array.from(groups.entries()).map(([name, items]) => ({ name, items }))
})

async function refresh() {
  try {
    // null 兜底：Go 侧返回 nil 时按空列表处理，避免模板 plugins.length 报错导致抽屉残留
    plugins.value = (await ListAppPlugins()) || []
  } catch (err) {
    // 列表获取失败同样清空 → 无应用型插件时抽屉/FAB 立即隐藏，绝不残留
    plugins.value = []
    statusMsg.value = t('pickup.loadListFailed')
  } finally {
    loading.value = false
  }
}

async function toggleLaunch(p: AppPluginInfo) {
  busyId.value = p.id
  statusMsg.value = ''
  try {
    if (p.running) {
      await LaunchAppPlugin(p.id)
      statusMsg.value = t('pickup.promptedWindow', { name: p.name })
    } else {
      await LaunchAppPlugin(p.id)
      statusMsg.value = t('pickup.started', { name: p.name })
    }
  } catch (err) {
    statusMsg.value = t('pickup.actionFailed', { error: String(err) })
  } finally {
    busyId.value = ''
    refresh()
  }
}

async function toggleResident(p: AppPluginInfo, checked: boolean) {
  busyId.value = p.id
  statusMsg.value = ''
  try {
    await SetAppPluginResident(p.id, checked)
    statusMsg.value = checked
      ? t('pickup.residentEnabled', { name: p.name })
      : t('pickup.residentDisabled', { name: p.name })
  } catch (err) {
    statusMsg.value = t('pickup.settingsFailed', { error: String(err) })
  } finally {
    busyId.value = ''
    refresh()
  }
}

onMounted(() => {
  refresh()
  // 周期性刷新：插件安装/卸载后 FAB 与列表自动同步（无需重启主程序）
  const timer = window.setInterval(() => {
    refresh()
  }, 3000)
  // 组件卸载时清理（App.vue 顶层常驻，通常不会触发）
  ;(window as any).__pickupDrawerCleanup = () => window.clearInterval(timer)
})
</script>

<style scoped>
/* 抽屉独立中性样式：固定定位 + 自定义配色，不随主题 CSS 变量变化 */
.pickup-drawer {
  position: fixed;
  top: 0;
  right: 0;
  bottom: 0;
  width: 0;
  z-index: 9999;
  pointer-events: none;
  font-family: 'Segoe UI', 'Microsoft YaHei', system-ui, sans-serif;
}

.pickup-fab {
  pointer-events: auto;
  position: absolute;
  right: 0;
  top: 50%;
  transform: translateY(-50%);
  width: 34px;
  height: 56px;
  border: none;
  border-radius: 12px 0 0 12px;
  background: linear-gradient(180deg, #4a5a8a, #37466f);
  color: #fff;
  cursor: pointer;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 2px;
  box-shadow: -2px 0 8px rgba(0, 0, 0, 0.35);
  transition: background 0.2s;
}
.pickup-fab:hover,
.pickup-fab.active {
  background: linear-gradient(180deg, #5b6fa8, #43538a);
}
.pickup-fab-icon {
  font-size: 17px;
  line-height: 1;
}
.pickup-fab-badge {
  position: absolute;
  top: -6px;
  right: -6px;
  min-width: 16px;
  height: 16px;
  border-radius: 8px;
  background: #e5484d;
  color: #fff;
  font-size: 10px;
  line-height: 16px;
  text-align: center;
  padding: 0 4px;
}

.pickup-panel {
  pointer-events: auto;
  position: absolute;
  top: 50%;
  right: 34px;
  transform: translateY(-50%);
  width: 300px;
  max-height: 80vh;
  display: flex;
  flex-direction: column;
  background: #23232b;
  border: 1px solid #3a3a46;
  border-radius: 12px 0 0 12px;
  box-shadow: -6px 0 24px rgba(0, 0, 0, 0.45);
  color: #e6e6ef;
  overflow: hidden;
}

.pickup-panel-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 12px 14px;
  background: #2a2a34;
  border-bottom: 1px solid #3a3a46;
  font-weight: 600;
  font-size: 14px;
}
.pickup-close {
  border: none;
  background: transparent;
  color: #9a9aad;
  font-size: 18px;
  cursor: pointer;
  padding: 0 4px;
}
.pickup-close:hover {
  color: #fff;
}

.pickup-panel-body {
  flex: 1;
  overflow-y: auto;
  padding: 10px 12px;
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.pickup-tip {
  font-size: 11px;
  color: #9a9aad;
  line-height: 1.6;
  padding-bottom: 6px;
  border-bottom: 1px dashed #3a3a46;
}
.pickup-empty {
  color: #9a9aad;
  text-align: center;
  padding: 20px 0;
  font-size: 12px;
}

.pickup-group-title {
  font-size: 12px;
  color: #8a8a9d;
  font-weight: 600;
  margin-top: 4px;
}
.pickup-item {
  display: flex;
  align-items: flex-start;
  gap: 10px;
  padding: 10px;
  background: #2a2a34;
  border: 1px solid #3a3a46;
  border-radius: 10px;
}
.pickup-item.running {
  border-color: #4a7a5a;
}
.pickup-item-icon {
  font-size: 20px;
  flex: none;
  width: 30px;
  text-align: center;
}
.pickup-item-main {
  flex: 1;
  min-width: 0;
}
.pickup-item-name {
  font-size: 13px;
  font-weight: 600;
  display: flex;
  align-items: center;
  gap: 6px;
}
.pickup-running-dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: #46a758;
  display: inline-block;
}
.pickup-item-desc {
  font-size: 11px;
  color: #9a9aad;
  margin-top: 3px;
  line-height: 1.5;
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}
.pickup-item-actions {
  flex: none;
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  gap: 6px;
}
.pickup-btn {
  padding: 4px 12px;
  border-radius: 6px;
  border: 1px solid #4a5a8a;
  background: #37466f;
  color: #fff;
  font-size: 12px;
  cursor: pointer;
}
.pickup-btn:hover:not(:disabled) {
  background: #43538a;
}
.pickup-btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}
.pickup-resident {
  display: flex;
  align-items: center;
  gap: 4px;
  font-size: 11px;
  color: #9a9aad;
  cursor: pointer;
}
.pickup-resident input {
  accent-color: #5b8cff;
}

.pickup-panel-footer {
  padding: 8px 14px;
  border-top: 1px solid #3a3a46;
  background: #2a2a34;
  font-size: 11px;
  color: #b8b8cc;
}

.drawer-slide-enter-active,
.drawer-slide-leave-active {
  transition: transform 0.2s ease, opacity 0.2s ease;
}
.drawer-slide-enter-from,
.drawer-slide-leave-to {
  transform: translateY(-50%) translateX(20px);
  opacity: 0;
}
</style>
