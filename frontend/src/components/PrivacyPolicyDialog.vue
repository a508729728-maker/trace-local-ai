<script lang="ts" setup>
/**
 * 《隐私政策》全文弹窗（本地内置，离线可读）。
 * 背景：完整隐私政策此前只托管在线上页面，断网/站点异常时用户打不开（实测 404），
 * 而纯本地软件的核心承诺必须离线可验证。本组件内置全文，线上链接仅作
 * 「查看最新版本」的辅助入口。
 * 注意：本文件即隐私政策的本地真源，内容变更需同步 policyVersion 与线上页面。
 */
import { useI18n } from 'vue-i18n'

defineProps<{
  visible: boolean
  policyVersion: string
  onlineUrl: string
}>()

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'open-online'): void
}>()

const { t } = useI18n()
</script>

<template>
  <div v-if="visible" class="modal-overlay" @click.self="emit('close')">
    <div class="modal-card privacy-policy-dialog">
      <div class="privacy-policy-header">
        <h3>{{ $t('app.privacyPolicyFullTitle', { version: policyVersion || '1.0' }) }}</h3>
        <button class="privacy-policy-close" @click="emit('close')">×</button>
      </div>
      <div class="privacy-policy-body">
        <p class="policy-updated">{{ $t('app.privacyPolicyUpdated') }}</p>

        <h4>一、引言与适用范围</h4>
        <p>本政策适用于「合橱瑰・寻迹」桌面软件（以下简称"本软件"）。本软件以本地运行为核心：文件索引、搜索、媒体库管理均在本机完成。仅在您明确授权的 AI 助手与插件商城两项功能中，才会与云端服务发生数据交互。</p>

        <h4>二、我们处理的信息</h4>
        <p><strong>1. 本地文件索引</strong>：为提供检索服务，本软件会在本机读取您指定目录的文件名、路径与内容并建立索引。索引数据（app.db、向量索引）全部存储于本机应用数据目录，<strong>不会上传您的文件内容</strong>。</p>
        <p><strong>2. AI 助手（分项授权）</strong>：您主动提问时，您输入的问题及相关检索片段会发送至大模型服务商（字节跳动等，可能传输至境外服务器）用于生成回答。该功能默认关闭，您可在设置中随时关闭 AI 以阻断数据传输。</p>
        <p><strong>3. 插件商城（分项授权）</strong>：访问商城时会处理您的账号信息与购买记录，用于订单与插件授权管理。</p>
        <p><strong>4. 运行日志与更新</strong>：本软件会检查版本更新并在本机记录必要运行日志，<strong>日志不含文件内容</strong>；匿名诊断信息仅在您单独同意后发送。</p>

        <h4>三、信息的存储与安全</h4>
        <p>您的数据（索引、配置、日志）默认仅存于本机。我们不在自有服务器留存您的文件内容、搜索记录或 AI 对话内容。建议您妥善保管本机数据，并使用本软件提供的备份功能定期备份。</p>

        <h4>四、您的选择与控制</h4>
        <p>首次启动时您可选择同意或拒绝本政策。拒绝后进入受限模式：不扫描、不索引、不加载插件，仅保留单文件检索。AI 与商城为独立分项授权，均可在设置中随时开启或关闭；关闭全局授权即停止全部云端交互。</p>

        <h4>五、未成年人保护</h4>
        <p>本软件不面向未成年人提供服务，不主动收集未成年人信息。</p>

        <h4>六、政策更新</h4>
        <p>本政策更新时会在软件内提示，重大变更将要求您重新授权。最新版本以线上页面为准（需联网）。</p>

        <h4>七、联系我们</h4>
        <p>如对本政策有疑问，可通过插件商城官网留言与我们联系。</p>
      </div>
      <div class="privacy-policy-footer">
        <a class="privacy-policy-online" @click="emit('open-online')">{{ $t('app.privacyPolicyOnlineLink') }}</a>
        <button class="btn btn-primary" @click="emit('close')">{{ $t('common.close') }}</button>
      </div>
    </div>
  </div>
</template>

<style>
/* ===== 隐私政策全文弹窗（本地内置，离线可读） ===== */
.privacy-policy-dialog {
  max-width: 640px;
  display: flex;
  flex-direction: column;
  max-height: 80vh;
}
.privacy-policy-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 8px;
}
.privacy-policy-header h3 {
  margin: 0;
}
.privacy-policy-close {
  background: none;
  border: none;
  font-size: 22px;
  line-height: 1;
  color: var(--text-secondary);
  cursor: pointer;
  padding: 0 4px;
}
.privacy-policy-close:hover {
  color: var(--text-primary);
}
.privacy-policy-body {
  overflow-y: auto;
  flex: 1;
  padding-right: 6px;
}
.privacy-policy-body .policy-updated {
  font-size: 12px;
  color: var(--text-tertiary, var(--text-secondary));
  margin-bottom: 12px;
}
.privacy-policy-body h4 {
  font-size: 14px;
  color: var(--text-primary);
  margin: 16px 0 6px;
}
.privacy-policy-body p {
  font-size: 13px;
  line-height: 1.8;
  color: var(--text-secondary);
  margin: 0 0 8px;
}
.privacy-policy-footer {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-top: 12px;
  padding-top: 12px;
  border-top: 1px solid var(--border-primary);
}
.privacy-policy-online {
  font-size: 13px;
  color: var(--primary-color);
  text-decoration: underline;
  cursor: pointer;
}
.privacy-policy-online:hover {
  color: var(--primary-hover);
}
</style>
