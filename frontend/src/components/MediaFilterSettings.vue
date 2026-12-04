﻿﻿﻿﻿﻿<template>
  <div class="mf-page">
    <!-- 页面介绍：辅助说明，统一降级为 muted -->
    <p class="mf-page-desc">{{ $t('holomedia.filterSubtitle') }}</p>

    <div v-if="loading" class="mf-loading">{{ $t('common.loading') }}</div>

    <template v-else>
      <!-- ===== 卡片 1：尺寸与体积限制（两项并排，节省纵向空间） ===== -->
      <UiCard :title="$t('holomedia.filterCardLimit')" compact>
        <div class="mf-grid-2">
          <div class="mf-field">
            <div class="mf-field-head">
              <label class="mf-label">{{ $t('holomedia.filterMinSideLabel') }}</label>
              <span class="mf-inline">
                <UiInput v-model="form.minImageSide" type="number" min="0" class="mf-num" />
                <span class="mf-unit">px</span>
                <UiSelect v-model="form.minImageSideScope" :options="scopeSelectOptions" class="mf-scope" />
              </span>
            </div>
            <p class="mf-hint">{{ $t('holomedia.filterMinSideHint') }}</p>
          </div>

          <div class="mf-field">
            <div class="mf-field-head">
              <label class="mf-label">{{ $t('holomedia.filterMinBytesLabel') }}</label>
              <span class="mf-inline">
                <UiInput v-model="form.minImageBytesKB" type="number" min="0" class="mf-num" />
                <span class="mf-unit">KB</span>
                <UiSelect v-model="form.minImageBytesScope" :options="scopeSelectOptions" class="mf-scope" />
              </span>
            </div>
            <p class="mf-hint">{{ $t('holomedia.filterMinBytesHint') }}</p>
          </div>
        </div>
      </UiCard>

      <!-- ===== 卡片 2：规则过滤（手风琴收纳，默认只展开关键词） ===== -->
      <UiCard :title="$t('holomedia.filterCardRules')" compact>
        <div class="mf-accordion">
          <!-- 关键词黑名单 -->
          <details class="mf-acc" open>
            <summary class="mf-acc-head">
              <span class="mf-acc-title">{{ $t('holomedia.filterKeywordsLabel') }}</span>
              <span class="mf-acc-count">{{ countText(counts.keywords) }}</span>
              <span class="mf-acc-spacer"></span>
              <span class="mf-acc-scope" @click.stop>
                <UiSelect v-model="form.excludeKeywordsScope" :options="scopeSelectOptions" />
              </span>
              <span class="mf-acc-arrow" aria-hidden="true"></span>
            </summary>
            <div class="mf-acc-body">
              <textarea
                v-model="texts.keywords"
                class="mf-textarea"
                :placeholder="$t('holomedia.filterOneItemPerLine')"
              ></textarea>
              <p class="mf-hint">{{ $t('holomedia.filterKeywordsHint') }}</p>
            </div>
          </details>

          <!-- 后缀黑名单 -->
          <details class="mf-acc">
            <summary class="mf-acc-head">
              <span class="mf-acc-title">{{ $t('holomedia.filterExtsLabel') }}</span>
              <span class="mf-acc-count">{{ countText(counts.exts) }}</span>
              <span class="mf-acc-spacer"></span>
              <span class="mf-acc-scope" @click.stop>
                <UiSelect v-model="form.excludeExtsScope" :options="scopeSelectOptions" />
              </span>
              <span class="mf-acc-arrow" aria-hidden="true"></span>
            </summary>
            <div class="mf-acc-body">
              <textarea
                v-model="texts.exts"
                class="mf-textarea"
                :placeholder="$t('holomedia.filterOneItemPerLine')"
              ></textarea>
              <p class="mf-hint">{{ $t('holomedia.filterExtsHint') }}</p>
            </div>
          </details>

          <!-- 文件名正则黑名单 -->
          <details class="mf-acc">
            <summary class="mf-acc-head">
              <span class="mf-acc-title">{{ $t('holomedia.filterPatternsLabel') }}</span>
              <span class="mf-acc-count">{{ countText(counts.patterns) }}</span>
              <span class="mf-acc-spacer"></span>
              <span class="mf-acc-scope" @click.stop>
                <UiSelect v-model="form.excludeNamePatternsScope" :options="scopeSelectOptions" />
              </span>
              <span class="mf-acc-arrow" aria-hidden="true"></span>
            </summary>
            <div class="mf-acc-body">
              <textarea
                v-model="texts.patterns"
                class="mf-textarea"
                :placeholder="$t('holomedia.filterOneItemPerLine')"
              ></textarea>
              <p class="mf-hint">{{ $t('holomedia.filterPatternsHint') }}</p>
            </div>
          </details>

          <!-- 目录黑名单 -->
          <details class="mf-acc">
            <summary class="mf-acc-head">
              <span class="mf-acc-title">{{ $t('holomedia.filterDirsLabel') }}</span>
              <span class="mf-acc-count">{{ countText(counts.dirs) }}</span>
              <span class="mf-acc-spacer"></span>
              <span class="mf-acc-scope" @click.stop>
                <UiSelect v-model="form.excludeDirsScope" :options="scopeSelectOptions" />
              </span>
              <span class="mf-acc-arrow" aria-hidden="true"></span>
            </summary>
            <div class="mf-acc-body">
              <textarea
                v-model="texts.dirs"
                class="mf-textarea"
                :placeholder="$t('holomedia.filterOneItemPerLine')"
              ></textarea>
              <p class="mf-hint">{{ $t('holomedia.filterDirsHint') }}</p>
            </div>
          </details>
        </div>
      </UiCard>

      <!-- ===== 卡片 3：扫描目录与维护 ===== -->
      <UiCard :title="$t('holomedia.filterCardMaintenance')" compact>
        <div class="mf-field">
          <div class="mf-field-head">
            <label class="mf-label">{{ $t('holomedia.filterScanDirsLabel') }}</label>
            <UiButton variant="secondary" size="sm" @click="addScanDir">
              {{ $t('holomedia.filterScanDirsAdd') }}
            </UiButton>
          </div>
          <div v-if="scanDirs.length" class="mf-dirlist">
            <div v-for="(d, i) in scanDirs" :key="d" class="mf-diritem">
              <span class="mf-dirpath" :title="d">{{ d }}</span>
              <UiButton variant="text" size="sm" @click="removeScanDir(i)">×</UiButton>
            </div>
          </div>
          <p v-else class="mf-hint">{{ $t('holomedia.filterScanDirsEmpty') }}</p>
          <p class="mf-hint">{{ $t('holomedia.filterScanDirsHint') }}</p>
        </div>

        <div class="mf-field">
          <div class="mf-field-head">
            <label class="mf-label">{{ $t('holomedia.pruneLabel') }}</label>
            <UiButton variant="secondary" size="sm" :loading="pruning" @click="pruneNow">
              {{ pruning ? $t('holomedia.pruneRunning') : $t('holomedia.pruneNow') }}
            </UiButton>
          </div>
          <p class="mf-hint">{{ $t('holomedia.pruneHint') }}</p>
        </div>
      </UiCard>

      <!-- ===== Sticky 底部操作条 ===== -->
      <div class="mf-actionbar">
        <UiButton variant="secondary" :disabled="saving" @click="load()">
          {{ $t('holomedia.filterReload') }}
        </UiButton>
        <UiButton variant="primary" :loading="saving" @click="saveAndReevaluate">
          {{ $t('holomedia.filterSaveReevaluate') }}
        </UiButton>
      </div>
    </template>

    <!-- 页面内 Toast -->
    <Transition name="mf-toast">
      <div v-if="toastMsg" class="mf-toast" :class="toastType">{{ toastMsg }}</div>
    </Transition>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  GetPluginConfigValues,
  SetPluginConfigValues,
} from '../../wailsjs/go/app/PluginConfigService'
import { TriggerHook } from '../../wailsjs/go/app/PluginService'
import { SelectFolder } from '../../wailsjs/go/app/IndexService'
import { getShortErrorMessage } from '../composables/useErrorHandler'
import { useToast } from '../composables/useToast'
import UiCard from './ui/UiCard.vue'
import UiInput from './ui/UiInput.vue'
import UiSelect from './ui/UiSelect.vue'
import UiButton from './ui/UiButton.vue'

/**
 * 媒体过滤规则（全息媒体库）——主程序设置分区。
 *
 * 规则经 {pluginID}.get_config / set_config 通用配置契约读写，落盘到插件 plugin.json；
 * 保存后由插件侧立即对存量索引重新评估，实现"改规则即时生效"。
 */
const props = withDefaults(defineProps<{ pluginId?: string }>(), { pluginId: 'holomedia' })

const { t } = useI18n()
const { toastMsg, toastType, showToast } = useToast()

const scopeOptions = ['all', 'image', 'video', 'audio'] as const
const scopeSelectOptions = computed(() =>
  scopeOptions.map(s => ({ label: scopeLabel(s), value: s }))
)

const loading = ref(true)
const saving = ref(false)
const pruning = ref(false)

const form = reactive({
  minImageSide: 0,
  minImageSideScope: 'image',
  minImageBytesKB: 0,
  minImageBytesScope: 'image',
  excludeKeywordsScope: 'all',
  excludeExtsScope: 'all',
  excludeNamePatternsScope: 'all',
  excludeDirsScope: 'all',
})

// 列表类规则以「每行一项」的文本编辑（与通用 Schema 表单数组控件保持一致）
const texts = reactive({ keywords: '', exts: '', patterns: '', dirs: '' })

// 自定义扫描目录：不属于系统已知目录/关键词目录的媒体库位置，由用户显式指定后强制纳入
const scanDirs = ref<string[]>([])

function scopeLabel(s: string): string {
  if (s === 'image') return t('holomedia.filterScopeImage')
  if (s === 'video') return t('holomedia.filterScopeVideo')
  if (s === 'audio') return t('holomedia.filterScopeAudio')
  return t('holomedia.filterScopeAll')
}

function toText(v: unknown): string {
  return Array.isArray(v) ? v.join('\n') : ''
}
function toList(s: string): string[] {
  return s.split('\n').map(x => x.trim()).filter(Boolean)
}
function scope(v: unknown, fallback: string): string {
  return typeof v === 'string' && (scopeOptions as readonly string[]).includes(v) ? v : fallback
}

// 折叠标题上的条数提示：一眼看出该项是否已配置
const counts = computed(() => ({
  keywords: toList(texts.keywords).length,
  exts: toList(texts.exts).length,
  patterns: toList(texts.patterns).length,
  dirs: toList(texts.dirs).length,
}))

function countText(n: number): string {
  return n > 0 ? t('holomedia.filterCountItems', { count: n }) : ''
}

async function load() {
  loading.value = true
  try {
    const cfg = (await GetPluginConfigValues(props.pluginId)) || {}
    form.minImageSide = Number(cfg.min_image_side ?? 0) || 0
    form.minImageSideScope = scope(cfg.min_image_side_scope, 'image')
    // 后端以字节存储，界面用 KB 更直观
    form.minImageBytesKB = Math.round((Number(cfg.min_image_bytes ?? 0) || 0) / 1024)
    form.minImageBytesScope = scope(cfg.min_image_bytes_scope, 'image')
    form.excludeKeywordsScope = scope(cfg.exclude_keywords_scope, 'all')
    form.excludeExtsScope = scope(cfg.exclude_exts_scope, 'all')
    form.excludeNamePatternsScope = scope(cfg.exclude_name_patterns_scope, 'all')
    form.excludeDirsScope = scope(cfg.exclude_dirs_scope, 'all')
    texts.keywords = toText(cfg.exclude_keywords)
    texts.exts = toText(cfg.exclude_exts)
    texts.patterns = toText(cfg.exclude_name_patterns)
    texts.dirs = toText(cfg.exclude_dirs)
    scanDirs.value = Array.isArray(cfg.scan_dirs) ? cfg.scan_dirs.map((x: unknown) => String(x)) : []
  } catch (err) {
    showToast(getShortErrorMessage(err, t('holomedia.filterLoadFailed'), { aiContext: false }), 'error')
  } finally {
    loading.value = false
  }
}

/** 保存过滤规则；成功返回重新评估统计，失败返回 null（错误经 Toast 提示） */
async function save(): Promise<{ filtered: number; restored: number } | null> {
  saving.value = true
  try {
    const payload = {
      min_image_side: form.minImageSide,
      min_image_side_scope: form.minImageSideScope,
      min_image_bytes: Math.round(form.minImageBytesKB * 1024),
      min_image_bytes_scope: form.minImageBytesScope,
      exclude_keywords: toList(texts.keywords),
      exclude_keywords_scope: form.excludeKeywordsScope,
      exclude_exts: toList(texts.exts),
      exclude_exts_scope: form.excludeExtsScope,
      exclude_name_patterns: toList(texts.patterns),
      exclude_name_patterns_scope: form.excludeNamePatternsScope,
      exclude_dirs: toList(texts.dirs),
      exclude_dirs_scope: form.excludeDirsScope,
      scan_dirs: scanDirs.value,
    }
    const saved = (await SetPluginConfigValues(props.pluginId, payload)) || {}
    if (saved.error) throw new Error(String(saved.error))
    // 插件未启动时 hook 无法命中，主程序返回空对象；此时不能谎报"已保存"
    if (Object.keys(saved).length === 0) throw new Error(t('holomedia.filterPluginNotReady'))
    // 保存成功后回读最新配置
    await load()
    return {
      filtered: Number(saved.applied_filtered ?? 0),
      restored: Number(saved.applied_restored ?? 0),
    }
  } catch (err) {
    showToast(getShortErrorMessage(err, t('holomedia.filterSaveFailed'), { aiContext: false }), 'error')
    return null
  } finally {
    saving.value = false
  }
}

/** 保存并重新评估：先提示正在重评估（warning），完成后切换为 success Toast */
async function saveAndReevaluate() {
  showToast(t('holomedia.filterReevaluating'), 'warning')
  const res = await save()
  if (!res) return
  showToast(
    t('holomedia.filterSaved', { filtered: res.filtered, restored: res.restored }),
    'success'
  )
}

// pruneNow 立即清理失效记录（源文件已消失的记录 + 过期噪声 + 孤儿缩略图），
// 走 holomedia.prune 钩子，语义与插件定时巡检一致，绕过其启动延迟
async function pruneNow() {
  pruning.value = true
  try {
    const raw = await TriggerHook(props.pluginId, 'holomedia.prune', '{}')
    const res = raw ? JSON.parse(raw) : null
    // 插件未启动时 hook 无法命中，主程序返回空串；此时不能谎报"已清理"
    if (!res) throw new Error(t('holomedia.filterPluginNotReady'))
    if (res.error) throw new Error(String(res.error))
    showToast(
      t('holomedia.pruneDone', {
        removed: Number(res.removed ?? 0),
        orphan: Number(res.orphan ?? 0),
      }),
      'success'
    )
  } catch (err) {
    // 清理是纯插件内 SQL，与大模型无关：禁止错误文案映射到「AI 助手暂不可用」
    showToast(getShortErrorMessage(err, t('holomedia.pruneFailed'), { aiContext: false }), 'error')
  } finally {
    pruning.value = false
  }
}

// addScanDir 选择并加入自定义扫描目录（重复目录忽略）
async function addScanDir() {
  try {
    const dir = await SelectFolder()
    if (!dir) return
    const key = dir.toLowerCase()
    if (scanDirs.value.some(d => d.toLowerCase() === key)) return
    scanDirs.value = [...scanDirs.value, dir]
  } catch (err) {
    showToast(getShortErrorMessage(err, t('holomedia.filterLoadFailed'), { aiContext: false }), 'error')
  }
}

function removeScanDir(index: number) {
  scanDirs.value = scanDirs.value.filter((_, i) => i !== index)
}

onMounted(load)
</script>

<style scoped>
/* ===== 页面骨架：宽度交给父级，本页只负责纵向节奏 ===== */
.mf-page {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  width: 100%;
  max-width: 100%;
  min-width: 0;
}

.mf-page-desc,
.mf-hint {
  margin: 0;
  font-size: var(--font-size-xs);
  line-height: 1.4;
  color: var(--text-muted);
}

.mf-loading {
  padding: var(--space-2) 0;
  color: var(--text-muted);
  font-size: var(--font-size-sm);
}

/* ===== 两列栅格：尺寸与体积并排 ===== */
.mf-grid-2 {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: var(--space-3);
}

@media (max-width: 720px) {
  .mf-grid-2 {
    grid-template-columns: minmax(0, 1fr);
  }
}

/* ===== 字段：Label 与控件同一行，说明文字紧贴底部 ===== */
.mf-field {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  min-width: 0;
}

.mf-field-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2);
  min-width: 0;
}

.mf-label {
  font-size: var(--font-size-sm);
  font-weight: 500;
  color: var(--text-secondary);
  white-space: nowrap;
}

.mf-inline {
  display: flex;
  align-items: center;
  gap: var(--space-1);
  min-width: 0;
}

.mf-num {
  width: 84px;
  flex: 0 0 84px;
}

.mf-unit {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.mf-scope {
  width: 104px;
  flex: 0 0 104px;
}

/* ===== 手风琴：标题行即控件行 ===== */
.mf-accordion {
  display: flex;
  flex-direction: column;
  min-width: 0;
}

.mf-acc {
  border-bottom: 1px solid var(--border-subtle);
}

.mf-acc:last-child {
  border-bottom: none;
}

.mf-acc-head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-2) 0;
  list-style: none;
  cursor: pointer;
  user-select: none;
}

.mf-acc-head::-webkit-details-marker {
  display: none;
}

.mf-acc-title {
  font-size: var(--font-size-sm);
  font-weight: 500;
  color: var(--text-primary);
  white-space: nowrap;
}

.mf-acc-count {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  white-space: nowrap;
}

.mf-acc-spacer {
  flex: 1;
  min-width: 0;
}

/* 作用范围下拉固定在标题行右侧，点击不触发展开/收起 */
.mf-acc-scope {
  display: inline-flex;
  width: 104px;
  flex: 0 0 104px;
}

.mf-acc-arrow {
  flex: 0 0 auto;
  width: 7px;
  height: 7px;
  border-right: 1.5px solid var(--text-secondary);
  border-bottom: 1.5px solid var(--text-secondary);
  transform: rotate(45deg) translateY(-2px);
  transition: transform var(--duration-fast) var(--ease-standard);
}

.mf-acc[open] .mf-acc-arrow {
  transform: rotate(-135deg) translateY(-2px);
}

.mf-acc-body {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  padding: 0 0 var(--space-2);
}

/* ===== 文本域：贴合内容高度，最低 60px / 最高 150px ===== */
.mf-textarea {
  width: 100%;
  min-height: 60px;
  max-height: 150px;
  padding: var(--space-1) var(--space-2);
  box-sizing: border-box;
  background: var(--bg-muted);
  border: 1px solid var(--border-default);
  border-radius: var(--radius-md);
  color: var(--text-primary);
  font-family: var(--font-mono, Consolas, monospace);
  font-size: var(--font-size-sm);
  line-height: 1.5;
  resize: vertical;
  overflow-y: auto;
  field-sizing: content; /* 支持时随内容自适应，不支持时退回 2 行默认高度 */
  scrollbar-width: thin;
  scrollbar-color: var(--border-default) transparent;
  transition: border-color var(--duration-fast) var(--ease-standard);
}

.mf-textarea:focus {
  outline: none;
  border-color: var(--brand-primary);
  box-shadow: var(--focus-ring);
}

.mf-textarea::-webkit-scrollbar {
  width: 8px;
}

.mf-textarea::-webkit-scrollbar-thumb {
  background: var(--border-default);
  border-radius: var(--radius-sm);
}

.mf-textarea::-webkit-scrollbar-thumb:hover {
  background: var(--text-muted);
}

/* ===== 自定义扫描目录列表 ===== */
.mf-dirlist {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
}

.mf-diritem {
  display: flex;
  align-items: center;
  gap: var(--space-1);
  padding: 0 var(--space-1) 0 var(--space-2);
  background: var(--bg-muted);
  border: 1px solid var(--border-default);
  border-radius: var(--radius-md);
  min-height: var(--control-h-sm);
}

.mf-dirpath {
  flex: 1;
  min-width: 0;
  font-size: var(--font-size-xs);
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* ===== Sticky 底部操作条 ===== */
.mf-actionbar {
  position: sticky;
  bottom: 0;
  z-index: 2;
  display: flex;
  justify-content: flex-end;
  gap: var(--space-2);
  padding: var(--space-2) 0;
  background: var(--bg-base);
  border-top: 1px solid var(--border-subtle);
}

/* ===== 页面内 Toast ===== */
.mf-toast {
  position: fixed;
  left: 50%;
  bottom: calc(var(--control-h) + var(--space-4));
  transform: translateX(-50%);
  padding: var(--space-2) var(--space-4);
  background: var(--bg-surface);
  border: 1px solid var(--border-default);
  border-radius: var(--radius-md);
  color: var(--text-primary);
  font-size: var(--font-size-sm);
  box-shadow: var(--shadow-card);
  z-index: 1000;
}

.mf-toast.warning {
  border-color: var(--status-warning);
}

.mf-toast.success {
  border-color: var(--status-success);
}

.mf-toast.error {
  border-color: var(--status-danger);
}

.mf-toast-enter-active,
.mf-toast-leave-active {
  transition:
    opacity var(--duration-base) var(--ease-standard),
    transform var(--duration-base) var(--ease-standard);
}

.mf-toast-enter-from,
.mf-toast-leave-to {
  opacity: 0;
  transform: translateX(-50%) translateY(var(--space-2));
}
</style>
