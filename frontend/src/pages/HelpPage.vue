<script setup lang="ts">
// 帮助页：视频教程 + FAQ 文档（从 App.vue 拆出）
// FAQ md 由 Go 端 embed 内嵌，前端 marked 解析渲染；样式沿用 App.vue 全局样式块（<style> 非 scoped）
import { ref, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { marked } from 'marked'
import { sanitizeHtml } from '../utils/sanitize'
import type { app } from '../../wailsjs/go/models'

type HelpMenuType = string

const { t } = useI18n()

const helpMenu = ref<HelpMenuType>('video')
const faqCategories = ref<Array<app.FAQCategory>>([])
const faqDocContent = ref('')
const faqLoading = ref(false)

/** 用系统浏览器打开外部链接（WebView 内导航外部站点会命中风控，统一走系统浏览器） */
function openExternalLink(url: string): void {
  if (!url) return
  void import('../../wailsjs/go/app/PluginStoreService').then(({ OpenStoreInBrowser }) =>
    OpenStoreInBrowser(url)
  ).catch(() => window.open(url, '_blank'))
}

/** 加载 FAQ 分类列表（仅加载不选中：帮助页默认展示视频教程，点击侧边栏分类时再加载文档） */
async function loadFAQCategories() {
  if (faqLoading.value) return
  try {
    const FAQService = await import('../../wailsjs/go/app/FAQService')
    const cats = (await FAQService.ListFAQCategories()) || []
    faqCategories.value = cats
  } catch (err) {
    console.error('load FAQ categories failed:', err)
  }
}

function selectFAQCategory(cat: app.FAQCategory) {
  helpMenu.value = cat.id
  if (cat.docs && cat.docs.length > 0) {
    loadFAQDoc(cat.docs[0].path)
  }
}

/** FAQ 内容点击委托：外链一律改用系统默认浏览器打开。
 * WebView 内直接导航到外部站点（如 B 站）会命中站点风控（412 拦截页），
 * 系统浏览器打开则与真实浏览器环境一致，不触发风控。 */
function onFAQContentClick(e: MouseEvent): void {
  const anchor = (e.target as HTMLElement).closest('a')
  if (!anchor) return
  const href = anchor.getAttribute('href') || ''
  if (/^https?:\/\//i.test(href)) {
    e.preventDefault()
    openExternalLink(href)
  }
}

/** 加载指定 md 文档并用 marked 解析为 HTML 渲染 */
async function loadFAQDoc(faqPath: string) {
  if (!faqPath || faqLoading.value) return
  faqLoading.value = true
  try {
    const FAQService = await import('../../wailsjs/go/app/FAQService')
    const md = (await FAQService.GetFAQContent(faqPath)) || ''
    // 预处理：去掉 FAQ md 中的相对链接（README 中的分类索引链接在桌面端无法跳转文件）
    const processed = md.replace(/\]\(\.\/[^)]+\)/g, ']()')
    // FAQ 为内置文档（非不可信输入）：允许嵌入 B 站官方外链播放器 iframe
    faqDocContent.value = sanitizeHtml(marked.parse(processed, { gfm: true }) as string, { allowBilibiliPlayer: true })
  } catch (err) {
    console.error('load FAQ doc failed:', err)
    faqDocContent.value = `<p>${t('app.faqLoadFailed')}</p>`
  } finally {
    faqLoading.value = false
  }
}

onMounted(() => {
  loadFAQCategories()
})
</script>

<template>
  <div class="two-column-page">
        <aside class="left-sidebar">
          <nav class="sidebar-nav">
            <!-- 视频教程：置顶入口（B 站官方外链播放器嵌入，进入帮助默认展示） -->
            <button
              class="sidebar-item"
              :class="{ active: helpMenu === 'video' }"
              @click="helpMenu = 'video'"
            >{{ $t('app.helpVideoTutorial') }}</button>
            <button
              v-for="cat in faqCategories"
              :key="cat.id"
              class="sidebar-item"
              :class="{ active: helpMenu === cat.id }"
              @click="selectFAQCategory(cat)"
            >{{ cat.name }}</button>
            <div v-if="faqCategories.length === 0 && !faqLoading" class="sidebar-empty">{{ $t('app.faqLoadFailedSidebar') }}</div>
          </nav>
        </aside>
        <div class="right-content">
          <!-- 视频教程视图：iframe 内嵌 player.bilibili.com（isOutside=true 官方外链嵌入）；
               WebView 内直接导航 B 站会触发 412 风控，故只嵌官方播放器，外部跳转走系统浏览器 -->
          <div v-if="helpMenu === 'video'" class="help-section video-tutorial-section">
            <h2>{{ $t('app.helpVideoTutorialTitle') }}</h2>
            <div class="video-frame">
              <iframe
                src="https://player.bilibili.com/player.html?isOutside=true&aid=117472036391175&bvid=BV1MNnw6gEuE&cid=42894166063&p=1"
                scrolling="no"
                frameborder="no"
                framespacing="0"
                allowfullscreen="true"
              ></iframe>
            </div>
            <p class="video-tutorial-hint">
              {{ $t('app.helpVideoTutorialHint') }}
              <a href="https://www.bilibili.com/video/BV1MNnw6gEuE/" @click.prevent="openExternalLink('https://www.bilibili.com/video/BV1MNnw6gEuE/?share_source=copy_web&vd_source=5ca8de1b05e4896631c48dc7f5f12e45')">{{ $t('app.helpVideoTutorialOpenExternal') }}</a>
            </p>
          </div>
          <div v-else class="help-section faq-render">
            <div v-if="faqLoading" class="faq-loading">{{ $t('app.faqLoadingDoc') }}</div>
            <div v-else-if="faqDocContent" class="help-content faq-markdown markdown-body" v-html="faqDocContent" @click="onFAQContentClick"></div>
            <div v-else class="faq-loading">{{ $t('app.faqSelectCategory') }}</div>
          </div>
        </div>
  </div>
</template>
<style>
.help-content {
  display: flex;
  flex-direction: column;
  gap: 16px;
}

/* 帮助页视频教程（B 站外链播放器嵌入） */
.video-tutorial-section h2 {
  margin-bottom: 16px;
}

.video-frame {
  position: relative;
  width: 100%;
  max-width: 960px;
  aspect-ratio: 16 / 9;
  background: #000;
  border-radius: 12px;
  overflow: hidden;
  box-shadow: var(--shadow-card);
}

.video-frame iframe {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  border: 0;
}

.video-tutorial-hint {
  margin-top: 12px;
  font-size: 13px;
  color: var(--text-secondary, #8a94a6);
}

.video-tutorial-hint a {
  color: var(--text-accent);
  cursor: pointer;
}

.about-page {
  flex: 1;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 60px 20px;
}

.about-card {
  text-align: center;
  background: var(--bg-card);
  border-radius: 16px;
  padding: 48px;
  box-shadow: var(--shadow-card);
  max-width: 400px;
}

.about-logo {
  margin-bottom: 24px;
}

.about-logo-text {
  font-size: 24px;
  font-weight: 700;
  color: var(--text-accent);
  letter-spacing: 2px;
}

.about-card h1 {
  font-size: 28px;
  color: var(--text-accent);
  margin-bottom: 8px;
}

.about-card .version {
  font-size: 14px;
  color: var(--primary-color);
  margin-bottom: 8px;
}

/* ===== FAQ 帮助文档渲染（md 由 Go 端 embed 内嵌，前端 marked 解析） ===== */
.faq-render {
  min-height: 300px;
}

.faq-loading {
  padding: 40px 0;
  text-align: center;
  color: var(--text-muted);
  font-size: 14px;
}

.faq-markdown {
  font-size: 14px;
  line-height: 1.7;
  color: var(--text-primary);
}

.faq-markdown h1 {
  font-size: 22px;
  margin: 0 0 16px;
  padding-bottom: 8px;
  border-bottom: 1px solid var(--border-accent);
  color: var(--text-primary);
}

.faq-markdown h2 {
  font-size: 18px;
  margin: 20px 0 10px;
  padding-left: 10px;
  border-left: 3px solid var(--primary-color);
  color: var(--text-primary);
}

.faq-markdown h3 {
  font-size: 15px;
  margin: 16px 0 8px;
  color: var(--text-accent);
}

.faq-markdown h4 {
  font-size: 14px;
  margin: 12px 0 6px;
  color: var(--text-primary);
}

.faq-markdown p {
  margin: 8px 0;
}

.faq-markdown ul,
.faq-markdown ol {
  margin: 8px 0 8px 20px;
}

.faq-markdown li {
  margin: 4px 0;
}

.faq-markdown blockquote {
  margin: 10px 0;
  padding: 8px 14px;
  background: var(--bg-secondary);
  border-left: 3px solid var(--primary-color);
  color: var(--text-secondary);
}

.faq-markdown blockquote p {
  margin: 0;
}

.faq-markdown code {
  background: var(--bg-secondary);
  padding: 2px 5px;
  border-radius: 4px;
  font-family: Consolas, Monaco, 'Courier New', monospace;
  font-size: 13px;
}

.faq-markdown pre {
  background: var(--bg-secondary);
  padding: 12px 14px;
  border-radius: 6px;
  overflow-x: auto;
  margin: 10px 0;
}

.faq-markdown pre code {
  background: transparent;
  padding: 0;
}

.faq-markdown table {
  border-collapse: collapse;
  width: 100%;
  margin: 10px 0;
  font-size: 13px;
}

.faq-markdown th,
.faq-markdown td {
  border: 1px solid var(--border-accent);
  padding: 6px 10px;
  text-align: left;
}

.faq-markdown th {
  background: var(--bg-secondary);
  font-weight: 600;
}

.faq-markdown hr {
  border: none;
  border-top: 1px solid var(--border-accent);
  margin: 16px 0;
}

.faq-markdown strong {
  font-weight: 600;
}

.faq-markdown a {
  color: var(--primary-color);
  text-decoration: none;
}

.faq-markdown a:hover {
  text-decoration: underline;
}
</style>
