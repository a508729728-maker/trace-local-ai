import { createApp } from 'vue'
import App from './App.vue'
import { reportError } from './composables/useGlobalErrorHandler'
import i18n from './i18n'

/**
 * 外部链接导航兜底拦截。
 *
 * Wails WebView 内一旦发生页内导航，前端 SPA 会被错误页整页顶掉且无法返回
 * （曾出现：畸形链接被点击后界面变成 http://wails.localhost/… 的 404 页面，
 * 此时前端已失效，连标题栏 X 都关不掉）。这里统一拦截所有 <a href> 点击：
 * 外链交给系统默认浏览器打开，其余一律吞掉默认导航，页面永远不会被顶走。
 */
const EXTERNAL_LINK_RE = /^(?:https?:\/\/|mailto:)/i

function openInSystemBrowser(url) {
  // 交给 Go 侧绑定走系统默认浏览器，避免 WebView 内新开窗口
  void import('../wailsjs/go/app/PluginStoreService')
    .then(({ OpenStoreInBrowser }) => OpenStoreInBrowser(url))
    .catch((err) => console.error('[external-link] 打开外链失败:', url, err))
}

function interceptLinkNavigation(event) {
  const target = event.target
  if (!(target instanceof Element)) return
  const anchor = target.closest('a[href]')
  if (!anchor) return
  const href = (anchor.getAttribute('href') || '').trim()
  if (href.startsWith('#')) return // 页内锚点/占位链接：交给组件自身处理
  event.preventDefault()
  event.stopPropagation()
  if (EXTERNAL_LINK_RE.test(href)) openInSystemBrowser(href)
}

document.addEventListener('click', interceptLinkNavigation, true)
document.addEventListener('auxclick', interceptLinkNavigation, true)

// 兜底 window.open：桌面端没有浏览器标签页，新开窗口只会变成失控的 WebView 窗口
window.open = (url) => {
  if (typeof url === 'string' && EXTERNAL_LINK_RE.test(url)) openInSystemBrowser(url)
  return null
}

const app = createApp(App)

// Vue 渲染/生命周期错误兜底：未绑定 errorHandler 时渲染异常会被 Vue 静默吞掉，
// 组件树更新中断（表现为"界面消失"且不触发 window.onerror 全局弹窗）。
// 此处统一转报全局错误弹窗，让渲染故障可见、可反馈。
app.config.errorHandler = (err, _instance, info) => {
  console.error('[Vue errorHandler]', info, err)
  reportError(err, 'vue:' + info)
}

app.use(i18n)
app.mount('#app')
