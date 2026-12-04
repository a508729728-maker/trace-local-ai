<script setup>
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import Modal from './Modal.vue'
import HotSettingsPanel from './HotSettingsPanel.vue'
import LLMSettingsPanel from './LLMSettingsPanel.vue'
import { navApi } from '../api'

// 统一设置弹窗：榜单 / 大模型 / 网址校验 / 搜索引擎
// 榜单（HotConfig）与大模型（LLM 设置）各自独立存储，由对应面板自行保存；
// 校验与搜索引擎同属导航设置（nav.json），共用下方「保存设置」按钮。
const props = defineProps({
  show: Boolean,
  initialTab: { type: String, default: 'hot' }
})
const emit = defineEmits(['close', 'saved', 'hot-saved', 'sites-changed'])

const tab = ref('hot')
const tabs = [
  { key: 'hot', label: '榜单' },
  { key: 'llm', label: '大模型' },
  { key: 'check', label: '网址校验' },
  { key: 'engine', label: '搜索引擎' }
]

// ===== 导航设置（校验 + 搜索引擎） =====
const engines = ref([])
const checkEnabled = ref(true)
const checkIntervalDays = ref(7)
const autoRemoveInvalid = ref(false)
const syncEnabled = ref(true)
const saving = ref(false)

// ===== 校验运行时状态 =====
const checkState = reactive({
  running: false,
  done: 0,
  total: 0,
  invalidCount: 0,
  lastCheckAt: ''
})
const invalidSites = ref([])
const showInvalid = ref(false)
const loadingInvalid = ref(false)

const percent = computed(() =>
  checkState.total > 0 ? Math.min(100, Math.round((checkState.done / checkState.total) * 100)) : 0
)

function relTime(iso) {
  if (!iso) return '从未校验'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return '从未校验'
  const diff = (Date.now() - d.getTime()) / 1000
  if (diff < 60) return '刚刚'
  if (diff < 3600) return Math.floor(diff / 60) + '分钟前'
  if (diff < 86400) return Math.floor(diff / 3600) + '小时前'
  return d.toLocaleString()
}

function formatErr(s) {
  return s.last_error || '无法访问'
}

async function loadSettings() {
  try {
    const st = await navApi.settingsGet()
    engines.value = (st.engines || []).map((e) => ({ name: e.name, url: e.url }))
    checkEnabled.value = st.check_enabled !== false
    checkIntervalDays.value = st.check_interval_days || 7
    autoRemoveInvalid.value = !!st.auto_remove_invalid
    syncEnabled.value = st.sync_enabled !== false
    checkState.lastCheckAt = st.last_check_at || ''
  } catch (e) {
    alert(e.message || String(e))
  }
}

async function loadCheckStatus() {
  try {
    const s = await navApi.checkStatus()
    checkState.running = !!s.running
    checkState.done = s.done || 0
    checkState.total = s.total || 0
    checkState.invalidCount = s.invalid_count || 0
    if (s.last_check_at) checkState.lastCheckAt = s.last_check_at
  } catch { /* 状态读取失败不阻塞设置 */ }
}

async function loadInvalidSites() {
  loadingInvalid.value = true
  try {
    invalidSites.value = (await navApi.invalidSites()) || []
  } catch (e) {
    alert(e.message || String(e))
  } finally {
    loadingInvalid.value = false
  }
}

// ===== 校验事件 =====
function onProgress(p) {
  if (!p) return
  checkState.running = true
  checkState.done = p.done || 0
  checkState.total = p.total || 0
}
async function onDone(p) {
  checkState.running = false
  await loadCheckStatus()
  if (showInvalid.value) await loadInvalidSites()
  const r = p || {}
  if (r.error) alert('校验失败：' + r.error)
  else if (typeof r.checked === 'number')
    alert(`校验完成：共检查 ${r.checked} 个网址，标记无效 ${r.invalid || 0} 个${r.removed ? `，已清理 ${r.removed} 个` : ''}`)
  if (r.removed) emit('sites-changed')
}

onMounted(() => {
  window.runtime?.EventsOn?.('nav:check-progress', onProgress)
  window.runtime?.EventsOn?.('nav:check-done', onDone)
})
onBeforeUnmount(() => {
  window.runtime?.EventsOff?.('nav:check-progress')
  window.runtime?.EventsOff?.('nav:check-done')
})

watch(() => props.show, (v) => {
  if (v) {
    tab.value = props.initialTab || 'hot'
    showInvalid.value = false
    invalidSites.value = []
    loadSettings()
    loadCheckStatus()
  }
})

// ===== 保存（校验 + 搜索引擎） =====
async function saveSettings() {
  const cleaned = engines.value
    .map((e) => ({ name: (e.name || '').trim(), url: (e.url || '').trim() }))
    .filter((e) => e.name && e.url)
  if (cleaned.length === 0) {
    alert('请至少保留一个搜索引擎')
    return
  }
  let days = Number(checkIntervalDays.value) || 7
  days = Math.min(365, Math.max(1, days))
  checkIntervalDays.value = days
  saving.value = true
  try {
    await navApi.settingsSave({
      engines: cleaned,
      check_enabled: checkEnabled.value,
      check_interval_days: days,
      auto_remove_invalid: autoRemoveInvalid.value,
      sync_enabled: syncEnabled.value,
      last_check_at: checkState.lastCheckAt
    })
    engines.value = cleaned.map((e) => ({ ...e }))
    emit('saved')
    alert('设置已保存')
  } catch (e) {
    alert(e.message || String(e))
  } finally {
    saving.value = false
  }
}

// ===== 校验操作 =====
async function startCheck() {
  try {
    await navApi.checkStart()
    checkState.running = true
    checkState.done = 0
    checkState.total = 0
  } catch (e) {
    alert(e.message || String(e))
  }
}
async function cancelCheck() {
  try {
    await navApi.checkCancel()
  } catch (e) {
    alert(e.message || String(e))
  }
}
async function toggleInvalid() {
  showInvalid.value = !showInvalid.value
  if (showInvalid.value) await loadInvalidSites()
}
async function removeInvalid() {
  if (!confirm(`确定清理全部 ${checkState.invalidCount} 个无效网址吗？该操作不可恢复。`)) return
  try {
    const n = await navApi.deleteInvalidSites()
    invalidSites.value = []
    showInvalid.value = false
    await loadCheckStatus()
    emit('sites-changed')
    alert(`已清理 ${n} 个无效网址`)
  } catch (e) {
    alert(e.message || String(e))
  }
}

// ===== 搜索引擎编辑 =====
const defaultEngines = [
  { name: '百度', url: 'https://www.baidu.com/s?wd=' },
  { name: '必应', url: 'https://www.bing.com/search?q=' },
  { name: '谷歌', url: 'https://www.google.com/search?q=' },
  { name: 'DuckDuckGo', url: 'https://duckduckgo.com/?q=' }
]
function addEngine() {
  engines.value.push({ name: '', url: '' })
}
function removeEngine(i) {
  engines.value.splice(i, 1)
}
function moveEngine(i, delta) {
  const to = i + delta
  if (to < 0 || to >= engines.value.length) return
  const arr = engines.value
  ;[arr[i], arr[to]] = [arr[to], arr[i]]
}
function resetEngines() {
  engines.value = defaultEngines.map((e) => ({ ...e }))
}
</script>

<template>
  <Modal title="网址导航设置" :width="600" :show="show" @close="emit('close')">
    <div class="dialog">
      <div class="tabs">
        <button
          v-for="t in tabs" :key="t.key"
          class="tab" :class="{ active: tab === t.key }"
          @click="tab = t.key"
        >{{ t.label }}</button>
      </div>

      <div class="pane">
        <!-- 榜单 -->
        <HotSettingsPanel v-if="tab === 'hot'" @saved="emit('hot-saved')" />

        <!-- 大模型 -->
        <LLMSettingsPanel v-else-if="tab === 'llm'" @saved="emit('saved')" />

        <!-- 网址校验 -->
        <div v-else-if="tab === 'check'" class="form">
          <label class="switch">
            <input v-model="syncEnabled" type="checkbox">
            <span>同步书签到主程序全局搜索（关闭后立即清除主程序侧数据）</span>
          </label>
          <label class="switch">
            <input v-model="checkEnabled" type="checkbox">
            <span>启用定期自动校验（后台按周期检查网址有效性）</span>
          </label>
          <div class="row">
            <label class="lbl">校验周期</label>
            <input v-model.number="checkIntervalDays" type="number" min="1" max="365" class="num">
            <span class="unit">天</span>
            <span class="muted">默认 7 天（1~365 天）</span>
          </div>
          <label class="switch">
            <input v-model="autoRemoveInvalid" type="checkbox">
            <span>校验后自动清理无效网址（默认关闭，仅标记）</span>
          </label>

          <div class="box">
            <div class="box-head">
              <span>上次校验：{{ relTime(checkState.lastCheckAt) }}</span>
              <span>已标记无效：<b class="warn">{{ checkState.invalidCount }}</b> 个</span>
            </div>
            <div v-if="checkState.running" class="progress">
              <div class="bar"><div class="fill" :style="{ width: percent + '%' }"></div></div>
              <span class="muted">校验中 {{ checkState.done }}/{{ checkState.total }}（{{ percent }}%）</span>
            </div>
            <div class="box-foot">
              <button class="btn" :disabled="checkState.running" @click="startCheck">立即校验</button>
              <button v-if="checkState.running" class="btn danger" @click="cancelCheck">取消</button>
              <button class="btn" :disabled="checkState.invalidCount === 0" @click="toggleInvalid">
                {{ showInvalid ? '收起无效列表' : '查看无效网址' }}
              </button>
              <button class="btn danger" :disabled="checkState.invalidCount === 0" @click="removeInvalid">一键清理</button>
            </div>
            <p class="tip">
              判定为「无法判定」的响应（401/403/429 等反爬拦截）不会标记为无效，避免误删可正常访问的站点。
            </p>
            <div v-if="showInvalid" class="invalid-list">
              <p v-if="loadingInvalid" class="muted">加载中…</p>
              <p v-else-if="invalidSites.length === 0" class="muted">没有无效网址</p>
              <div v-for="s in invalidSites" :key="s.id" class="inv-row">
                <span class="inv-title" :title="s.url">{{ s.title || s.url }}</span>
                <span class="inv-reason">{{ formatErr(s) }}</span>
              </div>
            </div>
          </div>

          <div class="foot">
            <span class="spacer"></span>
            <button class="btn primary" :disabled="saving" @click="saveSettings">{{ saving ? '保存中…' : '保存设置' }}</button>
          </div>
        </div>

        <!-- 搜索引擎 -->
        <div v-else class="form">
          <p class="tip">顶栏搜索引擎标签按此顺序显示；URL 为关键词前缀（如 https://www.baidu.com/s?wd=）。</p>
          <div class="eng-list">
            <div v-for="(e, i) in engines" :key="i" class="eng-row">
              <input v-model="e.name" class="input eng-name" placeholder="名称">
              <input v-model="e.url" class="input eng-url" placeholder="https://example.com/search?q=" spellcheck="false">
              <span class="eng-ops">
                <button class="mini" :disabled="i === 0" title="上移" @click="moveEngine(i, -1)">↑</button>
                <button class="mini" :disabled="i === engines.length - 1" title="下移" @click="moveEngine(i, 1)">↓</button>
                <button class="mini danger" title="删除" @click="removeEngine(i)">✕</button>
              </span>
            </div>
          </div>
          <div class="foot">
            <button class="btn" @click="addEngine">＋ 添加引擎</button>
            <button class="btn" @click="resetEngines">恢复默认</button>
            <span class="spacer"></span>
            <button class="btn primary" :disabled="saving" @click="saveSettings">{{ saving ? '保存中…' : '保存设置' }}</button>
          </div>
        </div>
      </div>
    </div>
  </Modal>
</template>

<style scoped>
.dialog { display: flex; flex-direction: column; gap: 12px; }
.tabs { display: flex; gap: 4px; border-bottom: 1px solid var(--border); }
.tab {
  background: none; border: none; color: var(--text-dim);
  padding: 6px 14px; cursor: pointer; font-size: 13px;
  border-bottom: 2px solid transparent; margin-bottom: -1px;
}
.tab:hover { color: var(--text); }
.tab.active { color: var(--accent); border-bottom-color: var(--accent); }

.pane { min-height: 220px; max-height: 60vh; overflow-y: auto; padding-right: 2px; }
.form { display: flex; flex-direction: column; gap: 12px; }
.row { display: flex; align-items: center; gap: 8px; font-size: 13px; }
.lbl { color: var(--text-dim); }
.num {
  width: 72px; padding: 5px 8px; background: var(--bg);
  border: 1px solid var(--border); border-radius: 6px; color: var(--text);
}
.unit { color: var(--text-dim); }
.muted { color: var(--text-dim); font-size: 12px; }
.switch { display: flex; align-items: center; gap: 8px; font-size: 13px; cursor: pointer; }
.tip { color: var(--text-dim); font-size: 12px; line-height: 1.6; }

.box { border: 1px solid var(--border); border-radius: 8px; padding: 10px; display: flex; flex-direction: column; gap: 8px; }
.box-head { display: flex; justify-content: space-between; font-size: 12px; color: var(--text-dim); }
.box-head .warn { color: #e0a34a; }
.progress { display: flex; flex-direction: column; gap: 4px; }
.bar { height: 6px; background: var(--bg); border-radius: 3px; overflow: hidden; }
.fill { height: 100%; background: var(--accent); transition: width .2s; }
.box-foot { display: flex; flex-wrap: wrap; gap: 8px; }

.invalid-list { max-height: 160px; overflow-y: auto; border-top: 1px solid var(--border); padding-top: 6px; }
.inv-row { display: flex; align-items: center; gap: 8px; padding: 3px 0; font-size: 12px; }
.inv-title { flex: 1; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.inv-reason { flex: none; color: #e05a5a; font-size: 11px; }

.eng-list { display: flex; flex-direction: column; gap: 6px; }
.eng-row { display: flex; align-items: center; gap: 6px; }
.eng-name { width: 110px; flex: none; }
.eng-url { flex: 1; }
.eng-ops { display: flex; gap: 2px; flex: none; }
.mini {
  background: none; border: 1px solid var(--border); color: var(--text-dim);
  cursor: pointer; padding: 3px 7px; font-size: 11px; border-radius: 4px;
}
.mini:hover { color: var(--accent); border-color: var(--accent); }
.mini.danger:hover { color: var(--danger); border-color: var(--danger); }
.mini:disabled { opacity: .3; cursor: default; }
.foot { display: flex; align-items: center; gap: 8px; }
.spacer { flex: 1; }
</style>
