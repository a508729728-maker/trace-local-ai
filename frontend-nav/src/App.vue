<script setup>
import { computed, onMounted, ref, watch } from 'vue'
import { navApi } from './api'
import SiteDialog from './components/SiteDialog.vue'
import CategoryDialog from './components/CategoryDialog.vue'
import ImportDialog from './components/ImportDialog.vue'
import PushDialog from './components/PushDialog.vue'
import HotPanel from './components/HotPanel.vue'
import NavSettingsDialog from './components/NavSettingsDialog.vue'
import Modal from './components/Modal.vue'

// ===== 收藏数据状态 =====
const categories = ref([])
const sites = ref([])
const activeCat = ref(0) // 0=全部
const catKeyword = ref('') // 分类搜索（分类多时快速定位）
const keyword = ref('')
const searchResults = ref(null)
const searching = ref(false)

// ===== 热点状态 =====
const hotBoards = ref([])
const hotRefreshing = ref(false)
const panelVisible = ref(true)
const showSettings = ref(false)
const settingsTab = ref('hot')

// ===== 对话框状态 =====
const showSiteDialog = ref(false)
const showCatDialog = ref(false)
const showImportDialog = ref(false)
const showPushDialog = ref(false)
const siteEditing = ref(null)
const catEditing = ref(null)
const confirm = ref({ show: false, title: '', text: '', onOk: null })
const toast = ref('')

const engines = ref([])
const activeEngine = ref(0)
const engineKeyword = ref('')

// ===== 数据加载 =====
async function load() {
  try {
    const [cats, list] = await Promise.all([navApi.listCategories(), navApi.listSites(0)])
    categories.value = cats || []
    sites.value = list || []
  } catch (e) {
    showToast(e.message || String(e))
  }
}

// 搜索引擎来自插件设置（nav.json），用户可在设置中增改
async function loadEngines() {
  try {
    const st = await navApi.settingsGet()
    engines.value = st.engines || []
    if (activeEngine.value >= engines.value.length) activeEngine.value = 0
  } catch (e) {
    showToast(e.message || String(e))
  }
}

function openSettings(tabName = 'hot') {
  settingsTab.value = tabName
  showSettings.value = true
}

function showToast(msg) {
  toast.value = msg
  setTimeout(() => { toast.value = '' }, 3000)
}

function askConfirm(title, text, onOk) {
  confirm.value = { show: true, title, text, onOk }
}

// ===== 布局计算 =====
const catCount = (id) => sites.value.filter((s) => s.category_id === id).length

// 分类搜索：按名称过滤左侧分类列表（不区分大小写，空关键词显示全部）
const filteredCategories = computed(() => {
  const q = catKeyword.value.trim().toLowerCase()
  if (!q) return categories.value
  return categories.value.filter((c) => (c.name || '').toLowerCase().includes(q))
})

// 回车直接跳到第一个匹配分类
function selectFirstCategory() {
  if (filteredCategories.value.length > 0) selectCat(filteredCategories.value[0].id)
}

const sections = computed(() => {
  if (searchResults.value !== null) {
    return [{ cat: null, sites: searchResults.value }]
  }
  if (activeCat.value !== 0) {
    return [{ cat: categories.value.find((c) => c.id === activeCat.value) || null, sites: sites.value.filter((s) => s.category_id === activeCat.value) }]
  }
  return categories.value
    .map((c) => ({ cat: c, sites: sites.value.filter((s) => s.category_id === c.id) }))
    .filter((sec) => sec.sites.length > 0)
})

const totalCount = computed(() => sites.value.length)

// ===== 站内搜索 =====
let searchTimer = null
watch(keyword, (v) => {
  clearTimeout(searchTimer)
  if (!v.trim()) {
    searchResults.value = null
    searching.value = false
    return
  }
  searching.value = true
  searchTimer = setTimeout(async () => {
    try {
      searchResults.value = (await navApi.searchSites(v)) || []
    } catch (e) {
      showToast(e.message || String(e))
      searchResults.value = null
    } finally {
      searching.value = false
    }
  }, 300)
})

function clearSearch() {
  keyword.value = ''
  searchResults.value = null
}

function selectCat(id) {
  clearSearch()
  activeCat.value = id
}

function engineSearch() {
  const q = engineKeyword.value.trim()
  const en = engines.value[activeEngine.value]
  if (!q || !en) return
  navApi.open(en.url + encodeURIComponent(q))
}

// ===== 站点操作 =====
function openSite(s) {
  navApi.open(s.url).catch((e) => showToast(e.message || String(e)))
}

function addSite() {
  siteEditing.value = null
  showSiteDialog.value = true
}

function editSite(s) {
  siteEditing.value = s
  showSiteDialog.value = true
}

function deleteSite(s) {
  askConfirm('删除网址', `确定删除「${s.title}」吗？该操作不可恢复。`, async () => {
    try {
      await navApi.deleteSite(s.id)
      await load()
      showToast('已删除')
    } catch (e) {
      showToast(e.message || String(e))
    }
  })
}

async function moveSiteInSection(sec, s, delta) {
  const idx = sec.sites.indexOf(s)
  const to = Math.min(Math.max(idx + delta, 0), sec.sites.length - 1)
  if (to === idx) return
  try {
    await navApi.moveSite(s.id, to)
    await load()
  } catch (e) {
    showToast(e.message || String(e))
  }
}

// ===== 分类操作（新增分类统一走新增网址弹窗；重命名/图标保留编辑入口） =====
function editCategory(c) {
  catEditing.value = c
  showCatDialog.value = true
}
function deleteCategory(c) {
  const n = catCount(c.id)
  askConfirm(
    '删除分类',
    n > 0
      ? `分类「${c.name}」下有 ${n} 个网址，删除分类将一并删除这些网址，且不可恢复。确定继续吗？`
      : `确定删除分类「${c.name}」吗？`,
    async () => {
      try {
        await navApi.deleteCategory(c.id)
        if (activeCat.value === c.id) activeCat.value = 0
        await load()
        showToast('已删除')
      } catch (e) {
        showToast(e.message || String(e))
      }
    }
  )
}

async function moveCategory(c, delta) {
  const idx = categories.value.indexOf(c)
  const to = Math.min(Math.max(idx + delta, 0), categories.value.length - 1)
  if (to === idx) return
  try {
    await navApi.moveCategory(c.id, to)
    await load()
  } catch (e) {
    showToast(e.message || String(e))
  }
}

// ===== 热点 =====
async function initHot() {
  try {
    const cfg = await navApi.hotGetConfig()
    panelVisible.value = cfg.panel_visible !== false
    hotBoards.value = (await navApi.hotList()) || [] // 先渲染缓存
    hotBoards.value = (await navApi.hotRefresh()) || [] // 后台拉新
  } catch (e) {
    showToast(e.message || String(e))
  }
}

async function refreshHot() {
  hotRefreshing.value = true
  try {
    hotBoards.value = (await navApi.hotRefresh()) || []
  } catch (e) {
    showToast(e.message || String(e))
  } finally {
    hotRefreshing.value = false
  }
}

// 面板折叠/展开：状态持久到热点配置
async function setPanelVisible(v) {
  panelVisible.value = v
  try {
    const cfg = await navApi.hotGetConfig()
    cfg.panel_visible = v
    await navApi.hotSaveConfig(cfg)
  } catch (e) {
    showToast(e.message || String(e))
  }
}

async function afterHotSettingsSaved() {
  const cfg = await navApi.hotGetConfig()
  panelVisible.value = cfg.panel_visible !== false
  await refreshHot()
}

// 统一设置保存（搜索引擎/校验）：仅需刷新顶栏引擎标签
async function afterSettingsSaved() {
  await loadEngines()
}

// ===== favicon 兜底 =====
const avatarPalette = ['#5b8cff', '#46c07a', '#e5a54b', '#c95bd4', '#4bc9c9', '#e5484d', '#8f7ef5']
function avatarColor(url) {
  let h = 0
  for (let i = 0; i < url.length; i++) h = (h * 31 + url.charCodeAt(i)) >>> 0
  return avatarPalette[h % avatarPalette.length]
}
function onFaviconError(e) {
  e.target.style.display = 'none'
}

async function afterSiteSaved() {
  await load()
  showToast('已保存')
}

onMounted(() => {
  load()
  loadEngines()
  initHot()
})
</script>

<template>
  <div class="nav-app">
    <!-- 顶栏 -->
    <header class="topbar">
      <div class="brand">
        <span class="brand-icon">🧭</span>
        <span class="brand-name">网址导航</span>
      </div>
      <div class="engine-box">
        <div class="engine-tabs">
          <button
            v-for="(en, i) in engines" :key="en.name"
            class="engine-tab" :class="{ active: i === activeEngine }"
            @click="activeEngine = i"
          >{{ en.name }}</button>
        </div>
        <div class="engine-input-row">
          <input
            v-model="engineKeyword" class="input engine-input"
            placeholder="搜索网页，回车跳转" @keyup.enter="engineSearch"
          >
          <button class="btn primary" @click="engineSearch">搜索</button>
        </div>
      </div>
      <div class="actions">
        <button class="btn" @click="openSettings('hot')">⚙ 设置</button>
        <button class="btn" @click="showPushDialog = true">推送到主程序</button>
        <button class="btn" @click="showImportDialog = true">导入书签</button>
        <button class="btn primary" @click="addSite">＋ 新增网址</button>
      </div>
    </header>

    <div class="layout">
      <!-- 左侧：纯分类列表 -->
      <aside class="sidebar">
        <div class="cat-search">
          <input
            v-model="catKeyword" class="input cat-search-input"
            placeholder="搜索分类" title="输入分类名称快速筛选，回车选中第一个"
            @keyup.enter="selectFirstCategory" @keyup.esc="catKeyword = ''"
          >
          <button v-if="catKeyword" class="cat-search-clear" title="清除" @click="catKeyword = ''">✕</button>
        </div>
        <div
          class="cat-item" :class="{ active: activeCat === 0 && searchResults === null }"
          @click="selectCat(0)"
        >
          <span class="cat-icon">🏠</span><span class="cat-name">全部</span>
          <span class="cat-count">{{ totalCount }}</span>
        </div>
        <div
          v-for="c in filteredCategories" :key="c.id"
          class="cat-item" :class="{ active: activeCat === c.id && searchResults === null }"
          @click="selectCat(c.id)"
        >
          <span class="cat-icon">{{ c.icon || '📁' }}</span>
          <span class="cat-name">{{ c.name }}</span>
          <span class="cat-count">{{ catCount(c.id) }}</span>
          <span class="cat-ops" @click.stop>
            <button title="新增网址到此分类" @click="activeCat = c.id; addSite()">＋</button>
            <button title="上移" @click="moveCategory(c, -1)">↑</button>
            <button title="下移" @click="moveCategory(c, 1)">↓</button>
            <button title="编辑" @click="editCategory(c)">✎</button>
            <button title="删除" class="danger" @click="deleteCategory(c)">✕</button>
          </span>
        </div>
        <p v-if="catKeyword && filteredCategories.length === 0" class="sidebar-hint">没有匹配的分类</p>
        <p v-else class="sidebar-hint">提示：新增分类请在「新增网址」时选择</p>
      </aside>

      <!-- 中间：站点区 -->
      <main class="content">
        <div class="search-row">
          <input v-model="keyword" class="input" placeholder="站内搜索：名称 / 网址 / 描述">
          <button v-if="keyword" class="btn" @click="clearSearch">清除</button>
        </div>

        <div v-if="!searching && sections.length === 0" class="empty-state">
          <span class="big">🧭</span>
          <p v-if="totalCount === 0">还没有收藏任何网址</p>
          <p v-else>当前分类 / 搜索条件下没有网址</p>
          <div style="display:flex; gap:8px">
            <button class="btn" @click="showImportDialog = true">导入浏览器书签</button>
            <button class="btn primary" @click="addSite">＋ 新增网址</button>
          </div>
        </div>

        <section v-for="sec in sections" :key="sec.cat ? sec.cat.id : 'search'" class="group">
          <h3 v-if="sec.cat" class="group-title">
            <span>{{ sec.cat.icon || '📁' }}</span> {{ sec.cat.name }}
            <span class="group-count">{{ sec.sites.length }}</span>
          </h3>
          <h3 v-else class="group-title">搜索结果 <span class="group-count">{{ sec.sites.length }}</span></h3>

          <div class="grid">
            <div v-for="s in sec.sites" :key="s.id" class="card" :class="{ invalid: s.status === 1 }" :title="s.desc || s.url" @click="openSite(s)">
              <div class="card-head">
                <img
                  v-if="s.favicon" class="favicon" :src="s.favicon" alt=""
                  @error="onFaviconError"
                >
                <span v-else class="favicon avatar" :style="{ background: avatarColor(s.url) }">
                  {{ (s.title || s.url).charAt(0).toUpperCase() }}
                </span>
                <span class="card-title">{{ s.title }}</span>
                <span
                  v-if="s.status === 1" class="badge-invalid"
                  :title="s.last_error || '校验判定为无效'"
                >无效</span>
              </div>
              <p v-if="s.desc" class="card-desc">{{ s.desc }}</p>
              <p v-else class="card-desc dim">{{ s.url }}</p>
              <span class="card-ops" @click.stop>
                <button title="上移" @click="moveSiteInSection(sec, s, -1)">↑</button>
                <button title="下移" @click="moveSiteInSection(sec, s, 1)">↓</button>
                <button title="编辑" @click="editSite(s)">✎</button>
                <button title="删除" class="danger" @click="deleteSite(s)">✕</button>
              </span>
            </div>
          </div>
        </section>
      </main>

      <!-- 右侧：热点（展开态） -->
      <HotPanel
        v-if="panelVisible"
        :boards="hotBoards" :refreshing="hotRefreshing"
        @open="(u) => navApi.open(u)"
        @refresh="refreshHot"
        @settings="openSettings('hot')"
        @collapse="setPanelVisible(false)"
      />
      <!-- 折叠态：细条 -->
      <div v-else class="hot-collapsed" @click="setPanelVisible(true)" title="展开热点">
        <span>🔥</span>
      </div>
    </div>

    <!-- 对话框 -->
    <SiteDialog
      :show="showSiteDialog" :categories="categories"
      :default-category="activeCat !== 0 ? activeCat : (categories[0] ? categories[0].id : 0)"
      :editing="siteEditing"
      @close="showSiteDialog = false" @saved="afterSiteSaved"
    />
    <CategoryDialog
      :show="showCatDialog" :editing="catEditing"
      @close="showCatDialog = false" @saved="load"
    />
    <ImportDialog
      :show="showImportDialog"
      @close="showImportDialog = false" @imported="load"
    />
    <PushDialog
      :show="showPushDialog"
      :category-id="activeCat"
      :category-name="(categories.find(c => c.id === activeCat) || {}).name || ''"
      @close="showPushDialog = false"
    />
    <NavSettingsDialog
      :show="showSettings" :initial-tab="settingsTab"
      @close="showSettings = false"
      @saved="afterSettingsSaved" @hot-saved="afterHotSettingsSaved"
      @sites-changed="load"
    />
    <Modal :show="confirm.show" :title="confirm.title" :width="380" @close="confirm.show = false">
      <p class="confirm-text">{{ confirm.text }}</p>
      <div class="confirm-foot">
        <button class="btn" @click="confirm.show = false">取消</button>
        <button class="btn danger" @click="confirm.show = false; confirm.onOk && confirm.onOk()">删除</button>
      </div>
    </Modal>

    <transition name="toast">
      <div v-if="toast" class="toast">{{ toast }}</div>
    </transition>
  </div>
</template>

<style scoped>
.nav-app { display: flex; flex-direction: column; height: 100vh; }

/* 顶栏 */
.topbar {
  flex: none;
  display: flex;
  align-items: center;
  gap: 18px;
  padding: 10px 14px;
  background: var(--bg-soft);
  border-bottom: 1px solid var(--border);
}
.brand { display: flex; align-items: center; gap: 8px; font-weight: 600; font-size: 15px; flex: none; }
.brand-icon { font-size: 20px; }
.engine-box { flex: 1; max-width: 520px; }
.engine-tabs { display: flex; gap: 2px; margin-bottom: 6px; }
.engine-tab {
  background: none; border: none; color: var(--text-dim);
  padding: 2px 10px; cursor: pointer; font-size: 12px;
  border-radius: 6px 6px 0 0;
}
.engine-tab.active { color: var(--accent); background: var(--bg); }
.engine-input-row { display: flex; gap: 8px; }
.engine-input { flex: 1; }
.actions { display: flex; gap: 8px; margin-left: auto; flex: none; }

/* 布局 */
.layout { flex: 1; display: flex; min-height: 0; }

/* 侧栏 */
.sidebar {
  flex: none;
  width: 190px;
  overflow-y: auto;
  padding: 10px 8px;
  border-right: 1px solid var(--border);
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.cat-search { position: relative; margin-bottom: 6px; }
.cat-search-input { width: 100%; padding-right: 26px; }
.cat-search-clear {
  position: absolute; right: 4px; top: 50%; transform: translateY(-50%);
  background: none; border: none; color: var(--text-dim);
  cursor: pointer; padding: 2px 4px; font-size: 11px;
}
.cat-search-clear:hover { color: var(--accent); }
.cat-item {
  display: flex; align-items: center; gap: 8px;
  padding: 7px 10px; border-radius: var(--radius);
  cursor: pointer; position: relative;
}
.cat-item:hover { background: var(--bg-hover); }
.cat-item.active { background: rgba(91, 140, 255, .14); color: var(--accent); }
.cat-icon { flex: none; }
.cat-name { flex: 1; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.cat-count { font-size: 11px; color: var(--text-dim); flex: none; }
.cat-ops {
  display: none; position: absolute; right: 6px;
  background: var(--bg-soft); border: 1px solid var(--border);
  border-radius: 6px; padding: 1px;
}
.cat-item:hover .cat-ops { display: flex; }
.cat-ops button {
  background: none; border: none; color: var(--text-dim);
  cursor: pointer; padding: 2px 5px; font-size: 11px;
}
.cat-ops button:hover { color: var(--accent); }
.cat-ops button.danger:hover { color: var(--danger); }
.sidebar-hint { font-size: 11px; color: var(--text-dim); padding: 10px 8px; line-height: 1.6; }

/* 中间 */
.content { flex: 1; overflow-y: auto; padding: 12px 16px; min-width: 0; }
.search-row { display: flex; gap: 8px; margin-bottom: 12px; max-width: 480px; }

.group { margin-bottom: 20px; }
.group-title {
  font-size: 13px; font-weight: 600; color: var(--text);
  margin-bottom: 10px; display: flex; align-items: center; gap: 6px;
}
.group-count { font-size: 11px; color: var(--text-dim); font-weight: 400; }

.grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(200px, 1fr));
  gap: 10px;
}
.card {
  position: relative;
  background: var(--bg-soft);
  border: 1px solid var(--border);
  border-radius: 10px;
  padding: 12px;
  cursor: pointer;
  transition: border-color .15s, transform .15s;
}
.card:hover { border-color: var(--accent); transform: translateY(-1px); }
.card-head { display: flex; align-items: center; gap: 8px; }
.favicon { width: 20px; height: 20px; border-radius: 4px; flex: none; object-fit: contain; }
.favicon.avatar {
  display: flex; align-items: center; justify-content: center;
  color: #fff; font-size: 12px; font-weight: 600;
}
.card-title {
  font-weight: 600; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.card-desc {
  margin-top: 6px; font-size: 12px; color: var(--text-dim);
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.card-desc.dim { opacity: .7; }
.card-ops {
  display: none; position: absolute; top: 8px; right: 8px;
  background: var(--bg); border: 1px solid var(--border);
  border-radius: 6px; padding: 1px;
}
.card:hover .card-ops { display: flex; }
.card-ops button {
  background: none; border: none; color: var(--text-dim);
  cursor: pointer; padding: 2px 5px; font-size: 11px;
}
.card-ops button:hover { color: var(--accent); }
.card-ops button.danger:hover { color: var(--danger); }

/* 校验判定无效的站点：弱化 + 角标提示（仅标记，不自动删除） */
.card.invalid { opacity: .75; border-color: rgba(224, 90, 90, .5); }
.badge-invalid {
  flex: none; margin-left: auto; font-size: 10px; line-height: 1;
  padding: 2px 5px; border-radius: 4px;
  color: #e05a5a; border: 1px solid rgba(224, 90, 90, .5);
}
.hot-collapsed {
  flex: none;
  width: 34px;
  background: var(--bg-soft);
  border-left: 1px solid var(--border);
  display: flex;
  justify-content: center;
  padding-top: 12px;
  cursor: pointer;
}
.hot-collapsed:hover { color: var(--accent); }

/* 确认框 / toast */
.confirm-text { line-height: 1.7; padding: 4px 0 14px; }
.confirm-foot { display: flex; justify-content: flex-end; gap: 8px; }
.toast {
  position: fixed; bottom: 24px; left: 50%; transform: translateX(-50%);
  background: var(--bg-hover); border: 1px solid var(--border);
  padding: 8px 18px; border-radius: 8px; z-index: 200;
  box-shadow: 0 4px 16px rgba(0, 0, 0, .4);
}
.toast-enter-active, .toast-leave-active { transition: opacity .2s; }
.toast-enter-from, .toast-leave-to { opacity: 0; }
</style>
