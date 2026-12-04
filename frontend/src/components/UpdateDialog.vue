<script lang="ts" setup>
/**
 * 主程序更新弹窗（自持逻辑组件）。
 * 状态域在 useUpdateCheck 模块级单例内（与设置 → 关于页共享 checkingUpdate/updateInfo）；
 * 本组件常驻挂载（无外层 v-if），负责启动进度事件绑定与弹窗渲染。
 */
import { onMounted } from 'vue'
import { bindUpdateProgressListener, fmtSize, useUpdateCheck } from '../composables/useUpdateCheck'

defineProps<{ appVersion: string }>()

const { showUpdateModal, updateInfo, updateProgress, startUpdate, cancelUpdate, applyUpdate, dismissUpdateModal, downloadUpdate } = useUpdateCheck()

onMounted(() => {
  bindUpdateProgressListener()
})
</script>

<template>
  <!-- 主程序更新弹窗（三态驱动：idle 浏览 / downloading+extracting 进度 / ready 待安装 / applying 退出中 / error 重试） -->
  <div v-if="showUpdateModal && updateInfo" class="modal-overlay" @click.self="dismissUpdateModal">
    <div class="modal-card update-modal">
      <!-- 下载中 / 校验解压中 -->
      <template v-if="updateProgress.phase === 'downloading' || updateProgress.phase === 'extracting'">
        <h3>{{ updateProgress.phase === 'downloading' ? $t('app.updateDownloading') : $t('app.updateVerifying') }}</h3>
        <p class="update-modal-version" v-if="updateProgress.phase === 'downloading'">
          {{ $t('app.updateDownloaded') }} {{ fmtSize(updateProgress.downloaded) }}<template v-if="updateProgress.total"> / {{ fmtSize(updateProgress.total) }}</template>
        </p>
        <p class="update-modal-version" v-else>{{ $t('app.updateVerifyingHint') }}</p>
        <div class="update-progress-bar" :class="{ indeterminate: !updateProgress.total }">
          <div
            class="update-progress-fill"
            :style="updateProgress.total ? { width: Math.min(100, updateProgress.percent) + '%' } : {}"
          ></div>
        </div>
        <p class="update-progress-text" v-if="updateProgress.total && updateProgress.phase === 'downloading'">
          {{ Math.min(100, Math.round(updateProgress.percent)) }}%
        </p>
        <div class="modal-actions">
          <button v-if="updateProgress.phase === 'downloading'" class="btn btn-secondary" @click="cancelUpdate">{{ $t('app.cancelDownload') }}</button>
        </div>
      </template>

      <!-- 更新包就绪，等待用户确认安装 -->
      <template v-else-if="updateProgress.phase === 'ready'">
        <h3>{{ $t('app.updateReadyTitle') }}</h3>
        <p class="update-modal-version">{{ $t('app.updateReadyHint') }}</p>
        <div class="modal-actions">
          <button class="btn btn-secondary" @click="showUpdateModal = false">{{ $t('app.restartLater') }}</button>
          <button class="btn btn-primary" @click="applyUpdate">{{ $t('app.restartInstall') }}</button>
        </div>
      </template>

      <!-- 正在退出并安装 -->
      <template v-else-if="updateProgress.phase === 'applying'">
        <h3>{{ $t('app.updateApplyingTitle') }}</h3>
        <p class="update-modal-version">{{ $t('app.updateApplyingHint') }}</p>
      </template>

      <!-- 出错：提示 + 重试 -->
      <template v-else-if="updateProgress.phase === 'error'">
        <h3>{{ $t('app.updateFailedTitle') }}</h3>
        <p class="update-failed">{{ updateProgress.message || $t('app.updateFailedFallback') }}</p>
        <div class="modal-actions">
          <button class="btn btn-secondary" @click="dismissUpdateModal">{{ $t('common.close') }}</button>
          <button class="btn btn-primary" @click="startUpdate">{{ $t('common.retry') }}</button>
        </div>
      </template>

      <!-- 初始：发现新版本 -->
      <template v-else>
        <h3>{{ $t('app.newVersionFound') }}</h3>
        <i18n-t keypath="app.newVersionReleased" tag="p" class="update-modal-version" scope="global">
          <template #version><strong>v{{ updateInfo.latest_version }}</strong></template>
          <template #current><template v-if="appVersion">{{ $t('app.currentVersion', { version: appVersion }) }}</template></template>
        </i18n-t>
        <div v-if="updateInfo.release_notes" class="update-modal-notes">
          <strong>{{ $t('app.updateNotesLabel') }}</strong>
          <div class="update-notes-text">{{ updateInfo.release_notes }}</div>
        </div>
        <div class="modal-actions">
          <button class="btn btn-secondary" @click="showUpdateModal = false">{{ $t('app.notUpdateNow') }}</button>
          <button class="btn btn-primary" @click="startUpdate">{{ $t('app.updateNow') }}</button>
        </div>
        <i18n-t keypath="app.updateFallback" tag="p" class="update-modal-fallback" scope="global">
          <template #link><a href="#" @click.prevent="downloadUpdate">{{ $t('app.downloadInBrowser') }}</a></template>
        </i18n-t>
      </template>
    </div>
  </div>
</template>
<style>
/* 发现新版本弹窗 */
.update-modal .update-modal-version {
  margin-top: 12px;
  font-size: 14px;
  color: var(--text-secondary);
}
.update-modal .update-modal-notes {
  margin-top: 12px;
  padding: 10px 12px;
  background: var(--bg-card, #f8fafc);
  border-radius: 6px;
  font-size: 13px;
  color: var(--text-secondary);
}
.update-modal .update-notes-text {
  margin-top: 6px;
  white-space: pre-wrap;
  max-height: 200px;
  overflow-y: auto;
  line-height: 1.6;
}

/* 自更新进度条（total 为 0 时走不确定动画） */
.update-progress-bar {
  margin-top: 14px;
  height: 8px;
  border-radius: 4px;
  background: var(--bg-card, #e2e8f0);
  overflow: hidden;
}
.update-progress-fill {
  height: 100%;
  width: 0;
  border-radius: 4px;
  background: linear-gradient(90deg, #3b82f6, #2563eb);
  transition: width 0.3s ease;
}
.update-progress-bar.indeterminate .update-progress-fill {
  width: 30% !important;
  animation: update-indeterminate 1.2s ease-in-out infinite;
}
@keyframes update-indeterminate {
  0% { margin-left: -30%; }
  100% { margin-left: 100%; }
}
.update-modal .update-progress-text {
  margin-top: 6px;
  font-size: 13px;
  color: var(--text-secondary);
  text-align: center;
}
.update-modal .update-failed {
  margin-top: 12px;
  font-size: 13px;
  color: #dc2626;
  line-height: 1.6;
  word-break: break-all;
}
.update-modal .update-modal-fallback {
  margin-top: 12px;
  font-size: 12px;
  color: var(--text-secondary);
  text-align: center;
}
.update-modal .update-modal-fallback a {
  color: #3b82f6;
  text-decoration: none;
}
</style>
