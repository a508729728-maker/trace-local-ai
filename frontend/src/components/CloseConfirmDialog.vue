<script lang="ts" setup>
/**
 * 关闭确认弹窗（自持逻辑组件）。
 * 监听后端 OnBeforeClose 推送的 window:close-requested 事件并自行维护
 * 弹窗可见性 / 行为选择（直接退出 or 最小化到托盘）/ 记住选择。
 */
import { onMounted, ref } from 'vue'

const showCloseDialog = ref(false)
const rememberCloseChoice = ref(false)
const closeBehavior = ref<'exit' | 'tray'>('exit')

// ===== 监听窗口关闭事件（后端 OnBeforeClose 触发）；组件常驻挂载，仅绑定一次 =====
onMounted(() => {
  void (async () => {
    try {
      const { EventsOn } = await import('../../wailsjs/runtime/runtime')
      EventsOn('window:close-requested', () => {
        // 先回执"已收到"，证明页面存活：后端超时收不到回执会判定前端已失效并强制退出
        void import('../../wailsjs/go/app/WindowService')
          .then(({ AckCloseRequest }) => AckCloseRequest())
          .catch(() => {})
        showCloseDialog.value = true
      })
    } catch (err) {
      console.error('Failed to listen close event:', err)
    }
  })()
})

async function handleConfirmClose() {
  const WindowService = await import('../../wailsjs/go/app/WindowService')

  // 如果用户勾选了"记住选择"，保存偏好（失败必须留痕，否则表现为"记住了但下次仍弹窗"）
  if (rememberCloseChoice.value) {
    try {
      await WindowService.SetCloseBehavior(closeBehavior.value)
    } catch (err) {
      console.error('Failed to save close behavior:', err)
    }
  }

  if (closeBehavior.value === 'exit') {
    // 直接退出 → 调用后端 QuitApp（触发 runtime.Quit → OnShutdown）
    await WindowService.QuitApp()
  } else {
    // 最小化到托盘 → 调用后端 MinimizeToTray（隐藏窗口）
    await WindowService.MinimizeToTray()
  }
  showCloseDialog.value = false
}

function handleCancelClose() {
  showCloseDialog.value = false
}
</script>

<template>
  <!-- 关闭确认弹窗 -->
  <div v-if="showCloseDialog" class="modal-overlay" @click.self="handleCancelClose">
    <div class="modal-card close-dialog">
      <h3>{{ $t('app.closeDialogTitle') }}</h3>
      <p>{{ $t('app.closeDialogHint') }}</p>

      <div class="close-options">
        <label class="close-option" :class="{ selected: closeBehavior === 'exit' }">
          <input type="radio" value="exit" v-model="closeBehavior" />
          <span class="option-label">
            <span class="option-title">{{ $t('app.closeExit') }}</span>
            <span class="option-desc">{{ $t('app.closeExitDesc') }}</span>
          </span>
        </label>
        <label class="close-option" :class="{ selected: closeBehavior === 'tray' }">
          <input type="radio" value="tray" v-model="closeBehavior" />
          <span class="option-label">
            <span class="option-title">{{ $t('app.closeTray') }}</span>
            <span class="option-desc">{{ $t('app.closeTrayDesc') }}</span>
          </span>
        </label>
      </div>

      <label class="remember-choice">
        <input type="checkbox" v-model="rememberCloseChoice" />
        <span>{{ $t('app.rememberChoice') }}</span>
      </label>

      <div class="modal-actions">
        <button class="btn btn-secondary" @click="handleCancelClose">{{ $t('common.cancel') }}</button>
        <button class="btn btn-primary" @click="handleConfirmClose">{{ $t('common.ok') }}</button>
      </div>
    </div>
  </div>
</template>
<style>
/* ===== 关闭确认弹窗样式 ===== */
.close-dialog {
  max-width: 400px;
}

.close-options {
  display: flex;
  flex-direction: column;
  gap: 10px;
  margin: 16px 0;
}

.close-option {
  display: flex;
  align-items: flex-start;
  gap: 10px;
  padding: 12px 14px;
  border-radius: var(--border-radius);
  border: 2px solid var(--border-primary);
  cursor: pointer;
  transition: all var(--transition-speed);
}

.close-option:hover {
  border-color: var(--primary-color);
  background: var(--primary-light);
}

.close-option.selected {
  border-color: var(--primary-color);
  background: rgba(22, 119, 255, 0.06);
}

.close-option input[type="radio"] {
  margin-top: 3px;
  accent-color: var(--primary-color);
}

.option-label {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.option-title {
  font-size: 14px;
  font-weight: 600;
  color: var(--text-primary);
}

.option-desc {
  font-size: 12px;
  color: var(--text-muted);
}

.remember-choice {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 13px;
  color: var(--text-secondary);
  cursor: pointer;
  margin: 4px 0 8px;
}

.remember-choice input[type="checkbox"] {
  accent-color: var(--primary-color);
}
</style>
