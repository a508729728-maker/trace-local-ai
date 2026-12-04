/**
 * 设置页左侧导航：状态 key、分组数据与 Linear 风格图标路径。
 *
 * SettingsMenuType 是设置页唯一的状态机（右侧仍是 v-if 切换，未引入路由），
 * 由 App.vue 通过 ref<SettingsMenuType> 持有，侧边栏只负责切换该值。
 */

export type SettingsMenuType =
  | 'general'
  | 'index'
  | 'watcher'
  | 'mediafilter'
  | 'theme'
  | 'language'
  | 'llm'
  | 'about'
  | 'logupload'
  | 'storagedoctor'
  | 'datamgmt'
  | 'privacy'

export type SettingsIconName =
  | 'sliders'
  | 'sun'
  | 'globe'
  | 'info'
  | 'database'
  | 'activity'
  | 'filter'
  | 'sparkles'
  | 'upload'
  | 'shield'
  | 'archive'

export interface SettingsNavItem {
  key: SettingsMenuType
  labelKey: string
  icon: SettingsIconName
}

export interface SettingsNavGroup {
  key: string
  labelKey: string
  items: SettingsNavItem[]
}

/** 分组顺序即侧边栏渲染顺序；items 顺序即组内顺序 */
export const settingsGroups: SettingsNavGroup[] = [
  {
    key: 'general',
    labelKey: 'app.settingsGroupGeneral',
    items: [
      { key: 'general', labelKey: 'app.settingsGeneral', icon: 'sliders' },
      { key: 'theme', labelKey: 'app.settingsTheme', icon: 'sun' },
      { key: 'language', labelKey: 'language.title', icon: 'globe' },
      { key: 'about', labelKey: 'app.settingsAbout', icon: 'info' }
    ]
  },
  {
    key: 'search',
    labelKey: 'app.settingsGroupSearch',
    items: [
      { key: 'index', labelKey: 'app.settingsIndex', icon: 'database' },
      { key: 'watcher', labelKey: 'app.settingsWatcher', icon: 'activity' },
      { key: 'mediafilter', labelKey: 'app.settingsMediaFilter', icon: 'filter' }
    ]
  },
  {
    key: 'ai',
    labelKey: 'app.settingsGroupAi',
    items: [
      { key: 'llm', labelKey: 'app.llmTitle', icon: 'sparkles' }
    ]
  },
  {
    key: 'system',
    labelKey: 'app.settingsGroupSystem',
    items: [
      { key: 'privacy', labelKey: 'app.settingsPrivacy', icon: 'shield' },
      { key: 'datamgmt', labelKey: 'app.settingsDataMgmt', icon: 'archive' },
      { key: 'storagedoctor', labelKey: 'app.settingsStorageDoctor', icon: 'database' },
      { key: 'logupload', labelKey: 'app.settingsLogUpload', icon: 'upload' }
    ]
  }
]

/** 统一 24×24 viewBox、stroke 1.6、currentColor 的线性图标路径 */
export const SETTINGS_ICONS: Record<SettingsIconName, string> = {
  sliders:
    'M4 7h10M18 7h2M18 7a2 2 0 1 1-4 0 2 2 0 0 1 4 0M4 17h4M12 17h8M12 17a2 2 0 1 1-4 0 2 2 0 0 1 4 0',
  sun:
    'M12 8a4 4 0 1 0 0 8 4 4 0 0 0 0-8M12 2v2M12 20v2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M2 12h2M20 12h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4',
  globe:
    'M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0M3 12h18M12 3a15 15 0 0 1 0 18M12 3a15 15 0 0 0 0 18',
  info: 'M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0M12 16v-4M12 8h.01',
  database:
    'M3 5a9 3 0 0 1 18 0 9 3 0 0 1-18 0M3 5v14a9 3 0 0 0 18 0V5M3 12a9 3 0 0 0 18 0',
  activity: 'M22 12h-4l-3 9L9 3l-3 9H2',
  filter: 'M22 3H2l8 9.5V19l4 2v-8.5L22 3z',
  sparkles:
    'M12 3l1.9 4.6L18.5 9.5l-4.6 1.9L12 16l-1.9-4.6L5.5 9.5l4.6-1.9L12 3zM19 15l.8 2.2L22 18l-2.2.8L19 21l-.8-2.2L16 18l2.2-.8L19 15z',
  upload: 'M16 16l-4-4-4 4M12 12v9M20.4 17.4A5 5 0 0 0 18 8h-1.3A8 8 0 1 0 4 16.3',
  shield: 'M12 3l7 3v6c0 4.4-3 8.2-7 9-4-0.8-7-4.6-7-9V6l7-3zM9 12l2 2 4-4',
  archive:
    'M4 7V5a1 1 0 0 1 1-1h14a1 1 0 0 1 1 1v2M4 7h16M4 7v12a1 1 0 0 0 1 1h14a1 1 0 0 0 1-1V7M10 11h4'
}
