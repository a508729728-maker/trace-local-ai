/**
 * i18n 基础设施（vue-i18n）
 *
 * 语言策略：默认跟随系统语言，用户可在「设置 → 语言设置」手动覆盖并持久化。
 * 持久化：localStorage（WebView2 用户数据目录内，随应用重启保留）。
 * 覆盖值含义：'' = 跟随系统；'zh-CN' / 'en-US' = 用户手动指定。
 *
 * 文案组织：src/i18n/locales/<locale>/<namespace>.json，文件名即命名空间，
 * 使用 $t('<namespace>.<key>') 访问。新增模块只需新增 JSON，无需改动本文件。
 */
import { createI18n } from 'vue-i18n'

const SUPPORTED_LOCALES = ['zh-CN', 'en-US'] as const
export type AppLocale = (typeof SUPPORTED_LOCALES)[number]

/** 用户覆盖存储键（'' 表示跟随系统，此时不写入或写入空串） */
const LOCALE_STORAGE_KEY = 'hechugui.locale'

/** 默认语言（文案真源语言） */
const DEFAULT_LOCALE: AppLocale = 'zh-CN'

function buildMessages(modules: Record<string, unknown>): Record<string, unknown> {
  const out: Record<string, unknown> = {}
  for (const [path, mod] of Object.entries(modules)) {
    const ns = path.split('/').pop()!.replace(/\.json$/, '')
    out[ns] = (mod as { default?: unknown }).default ?? mod
  }
  return out
}

const zhModules = import.meta.glob('./locales/zh-CN/*.json', { eager: true })
const enModules = import.meta.glob('./locales/en-US/*.json', { eager: true })

/** 探测系统语言，仅区分中文 / 其他（其他统一落到英文） */
function detectSystemLocale(): AppLocale {
  const langs: string[] = []
  if (typeof navigator !== 'undefined') {
    if (navigator.language) langs.push(navigator.language)
    if (Array.isArray(navigator.languages)) langs.push(...navigator.languages)
  }
  for (const l of langs) {
    if (l && l.toLowerCase().startsWith('zh')) return 'zh-CN'
  }
  return langs.length > 0 ? 'en-US' : DEFAULT_LOCALE
}

/** 读取用户手动覆盖（返回 null 表示跟随系统） */
export function getStoredOverride(): AppLocale | null {
  try {
    const v = localStorage.getItem(LOCALE_STORAGE_KEY)
    if (v && (SUPPORTED_LOCALES as readonly string[]).includes(v)) return v as AppLocale
  } catch {
    /* localStorage 不可用时按跟随系统处理 */
  }
  return null
}

/** 解析当前应生效的语言 */
function resolveLocale(): AppLocale {
  return getStoredOverride() ?? detectSystemLocale()
}

export const i18n = createI18n({
  legacy: false,
  globalInjection: true,
  locale: resolveLocale(),
  fallbackLocale: DEFAULT_LOCALE,
  // 缺失文案回退到中文真源，未翻译条目不会出现 key 裸露
  missingWarn: false,
  fallbackWarn: false,
  messages: {
    'zh-CN': buildMessages(zhModules),
    'en-US': buildMessages(enModules)
  }
})

function applyHtmlLang(locale: AppLocale) {
  if (typeof document !== 'undefined') document.documentElement.lang = locale
}

/**
 * 设置语言。
 * @param locale 目标语言；传 'system' 表示清除手动覆盖，回到跟随系统
 */
export function setLocale(locale: AppLocale | 'system'): AppLocale {
  let next: AppLocale
  try {
    if (locale === 'system') {
      localStorage.removeItem(LOCALE_STORAGE_KEY)
      next = detectSystemLocale()
    } else {
      localStorage.setItem(LOCALE_STORAGE_KEY, locale)
      next = locale
    }
  } catch {
    next = locale === 'system' ? detectSystemLocale() : locale
  }
  i18n.global.locale.value = next
  applyHtmlLang(next)
  return next
}

/** 当前语言（响应式 ref，供设置页高亮使用） */
export function currentLocaleRef() {
  return i18n.global.locale
}

/**
 * 非组件上下文（composables / services）使用的翻译函数。
 * 注意：不具备模板级响应式，仅用于运行时消息（错误提示、状态文案等）。
 */
export function t(key: string, ...args: unknown[]): string {
  const fn = i18n.global.t as unknown as (k: string, ...a: unknown[]) => string
  return fn(key, ...args)
}

// 跟随系统模式下，系统语言变化时实时切换
if (typeof window !== 'undefined') {
  window.addEventListener('languagechange', () => {
    if (!getStoredOverride()) {
      const next = detectSystemLocale()
      i18n.global.locale.value = next
      applyHtmlLang(next)
    }
  })
}

applyHtmlLang(i18n.global.locale.value as AppLocale)

export default i18n
