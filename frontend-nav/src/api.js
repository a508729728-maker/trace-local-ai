// Wails 绑定桥封装（window.go.pickup.HostService 由 Wails 运行时注入）
const API = () => window.go?.pickup?.HostService

function ensure(fn) {
  const api = API()
  if (!api || typeof api[fn] !== 'function') {
    throw new Error('后端绑定未就绪（请在应用窗口内运行）')
  }
  return api
}

async function call(fn, ...args) {
  return ensure(fn)[fn](...args)
}

export const navApi = {
  // 分类
  listCategories: () => call('NavListCategories'),
  addCategory: (name, icon) => call('NavAddCategory', name, icon),
  renameCategory: (id, name) => call('NavRenameCategory', id, name),
  deleteCategory: (id) => call('NavDeleteCategory', id),
  moveCategory: (id, toIndex) => call('NavMoveCategory', id, toIndex),
  // 站点
  listSites: (categoryID) => call('NavListSites', categoryID),
  searchSites: (keyword) => call('NavSearchSites', keyword),
  addSite: (categoryID, url, title, desc) => call('NavAddSite', categoryID, url, title, desc),
  updateSite: (id, categoryID, title, desc) => call('NavUpdateSite', id, categoryID, title, desc),
  deleteSite: (id) => call('NavDeleteSite', id),
  moveSite: (id, toIndex) => call('NavMoveSite', id, toIndex),
  open: (url) => call('NavOpen', url),
  // 导入（validate=true 时导入前做网络校验，剔除无效网址）
  importBookmarks: (path, mode, validate) => call('NavImportBookmarks', path, mode, !!validate),
  // AI 大模型（智能分类；凭证统一在主程序设置页维护，此处仅选择引用 llm_id）
  llmOptions: () => call('NavLLMOptions'),
  llmStatus: () => call('NavLLMStatus'),
  llmSave: (llmID) => call('NavLLMSave', llmID),
  llmTest: () => call('NavLLMTest'),
  // 热点榜单
  hotSources: () => call('NavHotSources'),
  hotList: () => call('NavHotList'),
  hotRefresh: () => call('NavHotRefresh'),
  hotGetConfig: () => call('NavHotGetConfig'),
  hotSaveConfig: (cfg) => call('NavHotSaveConfig', cfg),
  // 设置（搜索引擎列表 + 网址校验周期）
  settingsGet: () => call('NavSettingsGet'),
  settingsSave: (st) => call('NavSettingsSave', st),
  // 网址有效性校验
  checkStart: () => call('NavCheckStart'),
  checkCancel: () => call('NavCheckCancel'),
  checkStatus: () => call('NavCheckStatus'),
  invalidSites: () => call('NavInvalidSites'),
  deleteInvalidSites: () => call('NavDeleteInvalidSites'),
  // 手动推送到主程序（索引 / 知识库）
  pushIndex: (scope, categoryID) => call('NavPushIndex', scope, categoryID),
  pushKB: (kbID, scope, categoryID) => call('NavPushKB', kbID, scope, categoryID),
  kbPushCheck: () => call('KBPushCheck'),
  kbOpenCreatePage: () => call('KBOpenCreatePage')
}
