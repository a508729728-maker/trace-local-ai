package plugin

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	pkgerrors "github.com/a508729728-maker/trace-local-ai/internal/errors"
)

// resolveAssetURL 将商城返回的相对资源路径（如 /uploads/xxx.png）拼接为完整 URL；
// 已是完整 URL 或空串时原样返回。
func resolveAssetURL(baseURL, asset string) string {
	if asset == "" {
		return ""
	}
	if strings.HasPrefix(asset, "http://") || strings.HasPrefix(asset, "https://") {
		return asset
	}
	base := strings.TrimRight(baseURL, "/")
	if base == "" {
		return asset
	}
	if strings.HasPrefix(asset, "/") {
		return base + asset
	}
	return base + "/" + asset
}

// ==================== 分发包变体（全量版 / 轻量版） ====================
//
// 同一个插件在商城中以两条独立记录出现（同一插件 id、不同 variant），
// 客户端展示为两张卡片；本地同一插件只允许安装其中一个变体（互斥）。
const (
	// VariantFull 全量版：模型与运行依赖随包内置，下载体积大、开箱即用
	VariantFull = "full"
	// VariantLite 轻量版：只含插件本体，模型在首次启用时按需下载
	VariantLite = "lite"
)

// normalizeVariant 归一化变体名：空串与未知值一律视为全量版（兼容历史包与旧商城）
func normalizeVariant(variant string) string {
	if strings.EqualFold(strings.TrimSpace(variant), VariantLite) {
		return VariantLite
	}
	return VariantFull
}

// VariantDisplayName 变体对外展示名
func VariantDisplayName(variant string) string {
	if normalizeVariant(variant) == VariantLite {
		return "轻量版"
	}
	return "全量版"
}

// fullVariantAssets 全量版随包内置、轻量版不包含且不会按需下载的资产（相对插件目录）。
// 仅用于历史包（plugin.json 未声明 variant）的变体探测：
// BGE / CLIP 模型是轻量版首次启用时的按需下载项，不能作为判据。
var fullVariantAssets = []string{
	filepath.Join("bin", "ffmpeg.exe"),
	filepath.Join("models", "ggml-small.bin"),
}

// variantAssetInZipName 判断 zip 条目名是否为全量版内置资产（兼容根目录与一级子目录前缀）。
func variantAssetInZipName(name string) bool {
	name = strings.ToLower(strings.ReplaceAll(name, "\\", "/"))
	for _, rel := range fullVariantAssets {
		rel = strings.ToLower(strings.ReplaceAll(rel, "\\", "/"))
		if name == rel || strings.HasSuffix(name, "/"+rel) {
			return true
		}
	}
	return false
}

// detectVariantFromDir 按插件目录内是否含全量版内置资产探测变体。
// 含资产判为全量版；否则返回空串表示「无法判定」——历史包未声明 variant 时，
// 无资产既可能是轻量版安装，也可能是本就没有变体概念的单变体插件（如剪贴板），
// 不能一律当作轻量版，否则会误拦单变体插件的正常安装。
func detectVariantFromDir(dir string) string {
	if dir == "" {
		return ""
	}
	for _, rel := range fullVariantAssets {
		if st, err := os.Stat(filepath.Join(dir, rel)); err == nil && !st.IsDir() && st.Size() > 0 {
			return VariantFull
		}
	}
	return ""
}

// installedVariantOf 判定本地已安装插件的实际变体；返回空串表示无法判定。
// 优先采用 plugin.json 的 variant 声明；历史包未声明时按插件目录内的全量版资产探测，
// 避免旧轻量版安装被 normalizeVariant 默认归一化为全量版（换变体被放过 / 同变体重装被误拦）。
func (m *Manager) installedVariantOf(entry *PluginEntry) string {
	if entry == nil {
		return ""
	}
	if entry.Info != nil && strings.TrimSpace(entry.Info.Variant) != "" {
		return normalizeVariant(entry.Info.Variant)
	}
	pluginID := ""
	if entry.Plugin != nil {
		pluginID = entry.Plugin.ID()
	}
	if pluginID == "" || m.configManager == nil {
		return ""
	}
	return detectVariantFromDir(filepath.Join(m.configManager.pluginsDir, pluginID))
}

// resolveRowInstalledVariant 决定商城行展示用的「本地已装变体」。
// detected 为 installedVariantOf 的探测结果，空串表示无法判定（历史包未声明 variant）。
// 无法判定时：
//   - 该插件在商城有多个变体 → 只能是轻量版（全量版必含 bin/ffmpeg 等资产，会被探测到）；
//   - 单变体插件（如剪贴板）→ 视为该行变体，避免「已安装却显示安装按钮」。
func resolveRowInstalledVariant(detected, rowVariant string, multiVariant bool) string {
	if detected != "" {
		return detected
	}
	if multiVariant {
		return VariantLite
	}
	return rowVariant
}

// StoreItem 插件商城条目
type StoreItem struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Version       string   `json:"version"`
	LatestVersion string   `json:"latest_version,omitempty"` // 云端最新版本（已安装时与 Version 对比判定"可更新"）
	Description   string   `json:"description"`
	Author        string   `json:"author"`
	Category      string   `json:"category"`
	Icon          string   `json:"icon"`               // emoji 兜底图标
	IconURL       string   `json:"icon_url,omitempty"` // 云端图标地址（优先展示）
	SizeMB        int      `json:"size_mb"`
	IsBuiltin     bool     `json:"is_builtin"`
	Installed     bool     `json:"installed"`
	UIConfig      string   `json:"ui_component,omitempty"`
	AliasOf       string   `json:"alias_of,omitempty"`
	Dependencies  []string `json:"dependencies,omitempty"`
	PriceType     string   `json:"price_type,omitempty"` // free | paid — 云端商城
	Price         float64  `json:"price,omitempty"`      // 付费现价（元）
	OriginalPrice float64  `json:"original_price,omitempty"`
	InstallCount  int      `json:"install_count,omitempty"`
	IsTop         bool     `json:"is_top,omitempty"`       // 置顶
	IsOfficial    bool     `json:"is_official,omitempty"`  // 官方
	IsRecommend   bool     `json:"is_recommend,omitempty"` // 推荐
	IsHot         bool     `json:"is_hot,omitempty"`       // 热门
	IsCloud       bool     `json:"is_cloud,omitempty"`     // 是否来自云端商城

	// ===== 分发包变体（同一插件在商城各占一张卡片） =====
	Variant     string `json:"variant,omitempty"`      // full=全量版；lite=轻量版
	VariantName string `json:"variant_name,omitempty"` // 变体展示名（全量版/轻量版）
	FileSize    int64  `json:"file_size,omitempty"`    // 该变体安装包字节数
	// InstalledVariant 本地已安装的变体（未安装为空）。与 Variant 不一致时，
	// 前端应提示"已安装{已装变体}，{目标变体}不可共存"，禁止直接安装另一变体。
	InstalledVariant string `json:"installed_variant,omitempty"`

	// ===== 应用型插件（拾趣套件，独立窗口）字段 =====
	UIMode          string           `json:"ui_mode,omitempty"`          // "window"=独立窗口应用型；""=服务型
	AutoStart       bool             `json:"auto_start,omitempty"`       // 应用型：是否随主程序启动
	DefaultResident bool             `json:"default_resident,omitempty"` // 应用型：默认常驻后台
	Window          *AppWindowConfig `json:"window,omitempty"`           // 应用型：窗口规格
	IconEmoji       string           `json:"icon_emoji,omitempty"`       // 抽屉兜底 emoji 图标
}

// 本地内置插件（出厂预装，走本地安装流程）
var builtinCatalog = []StoreItem{
	{
		ID:          PluginIDVector,
		Name:        "智能工坊",
		Version:     VersionVectorPlugin,
		Description: "搜文件、问AI、自动化执行，一个插件全搞定。\n\n🚀 功能亮点\n\n🔍 语义搜索\n基于 BGE 模型，将文件内容转为向量，输入「去年的财务报告」即可找到相关文档，无需记住文件名。\n\n💬 AI 对话助手\n集成大模型（支持本地 Ollama 或在线 API），可在搜索结果旁直接提问：「这些文件里哪个最重要？」、「总结一下这个文件夹的内容」。\n\n🛡️ 隐私与安全\n所有处理完全本地，文件内容不上云（在线模式需用户自选 API Key）。\n插件独立子进程运行，崩溃不影响主程序。\n\n💻 使用条件\n需要已安装 合橱瑰·寻迹 v0.2.7 及以上版本。\n语义搜索需要下载轻量级 BGE 模型（约 100MB，支持手动选择本地模型）。\nAI 对话可选本地（Ollama）或在线（需自行配置 API Key）。",
		Author:      "合橱瑰",
		Category:    "AI / 检索",
		Icon:        "🏭",
		SizeMB:      90,
		IsBuiltin:   true,
		UIConfig:    "plugins/vector",
	},
	{
		ID:           "knowledge",
		Name:         "知识库",
		Version:      VersionVectorPlugin,
		Description:  "本地文档知识库，支持文档导入、向量索引与 AI 问答。\n\n📚 知识库管理\n创建多个知识库，按项目/主题分类管理文档，支持 TXT、Markdown、PDF 等格式。\n\n📄 文档处理\n自动分块、向量化索引，支持添加/删除文档、重建索引。\n\n🤖 AI 问答\n基于知识库内容进行智能问答，支持 AI 扩写、润色等辅助写作功能。\n\n🔍 跨库搜索\n一键搜索所有知识库，快速定位所需信息。\n\n🛡️ 隐私与安全\n所有文档处理和向量化均在本地完成，不上传任何数据。\n\n💡 说明\n知识库功能依赖「智能工坊」插件，安装后将自动启用智能工坊。",
		Author:       "合橱瑰",
		Category:     "AI / 知识管理",
		Icon:         "📚",
		SizeMB:       90,
		IsBuiltin:    true,
		UIConfig:     "plugins/vector",
		AliasOf:      PluginIDVector,
		Dependencies: []string{PluginIDVector},
	},
	{
		ID:          "holomedia",
		Name:        "全息媒体库",
		Version:     VersionHolomediaPlugin,
		Description: "聚合本地图片、音频、视频，提供类似手机相册的智能分类与语义检索体验。\n\n🖼️ 统一媒体库\n复用主程序扫描出的媒体文件，统一时间轴浏览，支持图片/视频/音频分类切换。\n\n⚡ 后台异步处理\n独立子进程运行，采用「有界任务队列 + 固定并发 Worker + 内存监控」防 OOM 三件套，处理再重的活也不拖慢主程序。\n\n🔍 语义检索\n接入「智能工坊」的图像向量能力，支持「海边日落」这类自然语言搜图。\n\n🧩 元数据与缩略图\n自动提取图片尺寸/EXIF、音频 ID3 标签，异步生成缩略图（仅在磁盘缓存，列表只传路径，不撑爆内存）。\n\n🛡️ 稳定与自愈\n子进程退出可被主程序秒级探活重启，处理断点续传；人工重试入口始终保留，系统不会锁死功能。\n\n💡 说明\n建议同时安装「智能工坊」以启用语义搜索；未安装时基础浏览与关键词搜索仍可正常使用。",
		Author:      "合橱瑰",
		Category:    "媒体 / 管理",
		Icon:        "🌌",
		SizeMB:      0,
		IsBuiltin:   true,
		UIConfig:    "plugins/holomedia",
	},
}

// storeNameAliases 商城展示名 → 本地插件包展示名差异映射。
// 已安装判定按名称兜底时需先归一化：商城命名与本地 plugin.json 的 name 可能不一致
// （如商城叫「桌面笔记」、本地拾趣包叫「笔记」），否则本地导入的插件会被误判为未安装。
var storeNameAliases = map[string]string{
	"桌面笔记": "笔记",
}

// storeVariantNameRe 匹配商城插件名末尾的分发包变体后缀。
// 商城对同一插件的多规格会返回带后缀的名称（「智能工坊(轻量版）」「智能工坊（全量版）」，
// 括号半/全角还会混用），而本地 plugin.json 的 name 只有主名。
var storeVariantNameRe = regexp.MustCompile(`[（(]\s*(轻量版|全量版|Lite|Full)\s*[）)]$`)

// normalizeStoreName 将商城插件名归一化为本地插件名（无差异时原样返回）
func normalizeStoreName(storeName string) string {
	name := strings.TrimSpace(storeVariantNameRe.ReplaceAllString(strings.TrimSpace(storeName), ""))
	if n, ok := storeNameAliases[name]; ok {
		return n
	}
	return name
}

// variantFromStoreName 从商城展示名的变体后缀推断变体，无法推断时返回空串。
// 云端 variant 字段存在与名称/包体不一致的历史数据（如「(轻量版）」行 variant=full、
// 包体却是 13MB 轻量包），此时名称后缀更可信，用于纠正该行变体。
func variantFromStoreName(name string) string {
	m := storeVariantNameRe.FindStringSubmatch(strings.TrimSpace(name))
	if m == nil {
		return ""
	}
	if m[1] == "轻量版" || m[1] == "Lite" {
		return VariantLite
	}
	return VariantFull
}

// findInstalledEntry 查找本地已安装的插件条目（三层兜底，与商城目录判定同口径）：
// 商城行 id → 内置工厂 id（按内置目录名称映射）→ 注册表全表展示名（先做商城↔本地命名归一化）。
// 找不到返回 nil。
func (m *Manager) findInstalledEntry(storeID, storeName string) *PluginEntry {
	if storeID != "" {
		if entry, ok := m.registry.Get(storeID); ok {
			return entry
		}
	}
	if storeName == "" {
		return nil
	}
	// 商城名可能带分发包变体后缀（如「智能工坊（轻量版）」），先归一化为本地主名
	name := normalizeStoreName(storeName)
	// 第二层：内置插件由工厂 id 注册（如 vector），商城行 id 与之不一致
	for i := range builtinCatalog {
		if builtinCatalog[i].Name != name {
			continue
		}
		if entry, ok := m.registry.Get(builtinCatalog[i].ID); ok {
			return entry
		}
		break
	}
	// 第三层：本地 zip 导入的插件注册键为工厂 id（如 clipboard/nav/notes/screenshot），
	// 既不是商城行 id 也不在内置目录中，按前两层查不到会误判「未安装」
	for _, entry := range m.registry.ListAll() {
		if entry.Info != nil && entry.Info.Name == name {
			return entry
		}
	}
	return nil
}

// GetStoreCatalog 获取插件商城目录
// 商城目录完全由云端商城（web 端）提供，本地不内置商城插件。
// 已安装的插件（本地 registry 命中）标记 installed 并展示本地版本，未安装展示云端最新版本。
func (m *Manager) GetStoreCatalog() []*StoreItem {
	if m.marketplaceClientOrNil() == nil {
		m.logger.Debugf("[Store] Marketplace client not configured, fallback to local catalog")
		return storeItemsToPtrs(m.localStoreCatalog())
	}

	cloudItems := m.fetchCloudCatalog()
	return storeItemsToPtrs(cloudItems)
}

// storeItemsToPtrs 将条目切片转为指针切片（GetStoreCatalog 的返回契约）。
func storeItemsToPtrs(items []StoreItem) []*StoreItem {
	result := make([]*StoreItem, 0, len(items))
	for i := range items {
		result = append(result, &items[i])
	}
	return result
}

// builtinStoreMeta 内置插件的商城展示元数据（无云端目录时兜底）。
var builtinStoreMeta = map[string]struct{ icon, category string }{
	"nav":         {"🌐", "工具效率"},
	"clipboard":   {"📋", "工具效率"},
	"screenshot":  {"📷", "工具效率"},
	"notes":       {"📝", "工具效率"},
	"ocr":         {"🔤", "工具效率"},
	"colorpicker": {"🎨", "工具效率"},
	"bookmarks":   {"🔖", "工具效率"},
	"vector":      {"🏭", "AI / 检索"},
	"knowledge":   {"📚", "AI / 知识管理"},
	"holomedia":   {"🌌", "媒体 / 管理"},
}

// localStoreCatalog 商城不可用（未配置 / 网络失败 / 空目录）时的本地兜底目录：
// 只展示本机已安装插件并标记 installed=true，不提供云端安装入口，
// 保证开源或离线环境下打开商城有内容可看，而不是错误页。
func (m *Manager) localStoreCatalog() []StoreItem {
	entries := m.registry.ListAll()
	items := make([]StoreItem, 0, len(entries))
	for _, entry := range entries {
		if entry == nil || entry.Info == nil {
			continue
		}
		info := entry.Info
		icon, category := "📦", "本地插件"
		if meta, ok := builtinStoreMeta[info.ID]; ok {
			icon, category = meta.icon, meta.category
		}
		items = append(items, StoreItem{
			ID:          info.ID,
			Name:        info.Name,
			Version:     info.Version,
			Description: info.Description,
			Author:      info.Author,
			Category:    category,
			Icon:        icon,
			IsBuiltin:   true,
			Installed:   true,
			IsCloud:     false,
		})
	}
	return items
}

// fetchCloudCatalog 从云端商城拉取插件列表
func (m *Manager) fetchCloudCatalog() []StoreItem {
	m.logger.Infof("[Store] Fetching cloud catalog from marketplace")

	client := m.marketplaceClientOrNil()
	if client == nil {
		return nil
	}
	cloudPlugins, err := client.FetchPluginList()
	if err != nil {
		m.logger.Warnf("[Store] Failed to fetch cloud catalog: %v (fallback to local catalog)", err)
		return m.localStoreCatalog()
	}
	if len(cloudPlugins) == 0 {
		m.logger.Warnf("[Store] Cloud catalog is empty (fallback to local catalog)")
		return m.localStoreCatalog()
	}

	// 预统计同一插件的商城变体数：>1 表示该插件同时提供全量版与轻量版，
	// 用于历史包（plugin.json 未声明 variant）的变体兜底判定。
	// 注意必须按「归一化后的插件主名」聚合：同一插件的不同变体是两行、行 id 不同，
	// 按 id 计数恒为 1，variantCounts 永远失效。
	variantCounts := make(map[string]int, len(cloudPlugins))
	for i := range cloudPlugins {
		variantCounts[normalizeStoreName(cloudPlugins[i].Name)]++
	}

	var items []StoreItem
	for _, p := range cloudPlugins {
		// 图标兜底：云端有图标地址则透传，否则按分类映射 emoji
		icon := p.Icon
		if icon == "" {
			switch p.CategoryName {
			case "工具效率":
				icon = "🔧"
			case "AI/检索":
				icon = "🧠"
			case "媒体管理":
				icon = "🖼️"
			case "文件处理":
				icon = "📁"
			case "界面美化":
				icon = "🎨"
			default:
				icon = "📦"
			}
		}

		installed := false
		installedVersion := ""
		installedVariant := ""
		pluginID := fmt.Sprintf("%d", p.ID)
		rowVariant := normalizeVariant(p.Variant)
		// 云端 variant 字段存在与名称/包体不一致的历史数据（轻量版行被标成 full），
		// 名称后缀是更可信的来源：不纠正会把「已装轻量版」判成「未装」，商城于是
		// 继续给出「安装」按钮，用户点下去就用商城上的低版本覆盖本地高版本。
		if inferred := variantFromStoreName(p.Name); inferred != "" && inferred != rowVariant {
			m.logger.Warnf("[Store] Variant corrected by name: plugin=%s id=%d api=%s name=%s", p.Name, p.ID, rowVariant, inferred)
			rowVariant = inferred
		}
		if entry := m.findInstalledEntry(pluginID, p.Name); entry != nil {
			if entry.Info != nil {
				installedVersion = entry.Info.Version
			}
			// 变体判定必须与安装拦截（checkVariantConflictAgainst）同源：
			// 直接用 normalizeVariant(entry.Info.Variant) 会把历史包（未声明 variant）
			// 一律当成全量版，导致「装了轻量版却显示全量版已安装」的错位。
			installedVariant = resolveRowInstalledVariant(
				m.installedVariantOf(entry), rowVariant, variantCounts[normalizeStoreName(p.Name)] > 1)
			// 同一插件的不同变体是两张卡片：仅当本地装的正是同一变体时才算「已安装」
			installed = installedVariant == rowVariant
		}
		// 已安装时上报本地实际版本（供商城端做升级比较），未安装时展示云端最新版本
		version := p.LatestVersion
		if installed && installedVersion != "" {
			version = installedVersion
		}

		variantName := p.VariantName
		if variantName == "" {
			variantName = VariantDisplayName(rowVariant)
		}

		items = append(items, StoreItem{
			ID:               pluginID,
			Name:             p.Name,
			Version:          version,
			LatestVersion:    p.LatestVersion,
			Description:      p.Description,
			Author:           p.Author,
			Category:         p.CategoryName,
			Icon:             icon,
			IconURL:          resolveAssetURL(m.GetMarketplaceURL(), p.Icon),
			InstallCount:     p.InstallCount,
			IsBuiltin:        p.IsBuiltin != 0,
			IsTop:            p.IsTop != 0,
			IsOfficial:       p.IsOfficial != 0,
			IsRecommend:      p.IsRecommend != 0,
			IsHot:            p.IsHot != 0,
			Installed:        installed,
			PriceType:        p.PriceType,
			Price:            float64(p.CurrentPrice),
			OriginalPrice:    float64(p.OriginalPrice),
			IsCloud:          true,
			Variant:          rowVariant,
			VariantName:      variantName,
			FileSize:         p.FileSize,
			InstalledVariant: installedVariant,
		})
	}

	m.logger.Infof("[Store] Fetched %d cloud plugins", len(items))
	return items
}

// InstallFromStore 从商城安装插件
// variant: 分发包变体（full=全量版 / lite=轻量版）；空串等价 full，兼容旧前端调用
//
// 职责拆分（SOLID-012）：登录态、变体互斥、付费许可证、安装调度各自独立，
// 本方法只做前置校验的串行编排，任一环节失败立即返回且不进入下载。
func (m *Manager) InstallFromStore(pluginID string, variant string) error {
	variant = normalizeVariant(variant)
	m.logger.Infof("[Plugin] InstallFromStore called for: %s (variant=%s)", pluginID, variant)

	// 云端商城插件（走下载→验签→解压流程）。
	// 注意：商城条目 ID 一律为云端行 id（数字），不存在「内置插件本地安装」分流
	//（该机制已随同进程内置插件一并清理）；builtinCatalog 仅保留名称兜底与升级归一化用途。
	client := m.marketplaceClientOrNil()
	if client == nil {
		return pkgerrors.NewUserFacing(fmt.Errorf("云端商城未配置，无法安装云端插件"))
	}

	// 1-10: 读取持久化的商城登录 token（未登录时免费插件仍可安装；过期自动续期）
	token := m.getStoreTokenAutoRefresh()

	// 1-9: 变体互斥——先取详情（含展示名）以便按名称兜底识别注册键与商城行 id
	// 不一致的已安装插件（如以工厂 id 注册的 vector）。
	info := m.fetchStoreItemInfoForInstall(client, pluginID, variant)
	if err := m.checkVariantConflict(pluginID, storeDisplayName(info), variant); err != nil {
		return err
	}

	// 1-10: 付费插件安装前必须已登录且许可证校验通过。
	// 校验过程中若触发 401 续期，后续安装需使用续期后的新 token。
	token, err := m.ensurePaidPluginLicense(client, token, info, pluginID)
	if err != nil {
		return err
	}

	return m.InstallFromMarketplace(token, pluginID, variant)
}

// fetchStoreItemInfoForInstall 预取商城插件详情（含展示名/付费类型）。
// 详情获取失败不阻断安装：安装链路会再次获取并给出可读错误。
func (m *Manager) fetchStoreItemInfoForInstall(client *MarketplaceClient, pluginID, variant string) *MarketplacePluginInfo {
	info, err := client.getPluginInfo(pluginID, variant)
	if err != nil {
		m.logger.Warnf("[Plugin] Pre-install info fetch failed for %s (variant=%s): %v", pluginID, variant, err)
		return nil
	}
	return info
}

// storeDisplayName 取商城详情中的展示名（详情不可用时为空串，变体互斥将退化为按 id 判定）
func storeDisplayName(info *MarketplacePluginInfo) string {
	if info == nil {
		return ""
	}
	return info.Name
}

// ensurePaidPluginLicense 付费插件安装前的登录态与许可证校验；免费插件直接放行。
// 返回最终可用的 token：401 自动续期成功时为新 token，供后续安装链路使用。
// 401 重试只做一次：本地 JWT 可能仍显示有效（被吊销/时钟偏差），
// 先强制续期再校验，避免"登录没过期却要求重新登录"。
func (m *Manager) ensurePaidPluginLicense(client *MarketplaceClient, token string, info *MarketplacePluginInfo, pluginID string) (string, error) {
	if info == nil || info.PriceType != "paid" {
		return token, nil
	}
	if token == "" {
		return token, pkgerrors.NewUserFacing(fmt.Errorf("付费插件需要先登录商城账号，请到商城页面右上角登录"))
	}
	resp, err := client.VerifyLicense(token, []struct{ PluginID string }{{PluginID: pluginID}})
	if err != nil && errors.Is(err, ErrStoreUnauthorized) {
		if refreshed := m.forceRefreshStoreToken(); refreshed != "" && refreshed != token {
			m.logger.Infof("[Plugin] License verify got 401, retrying with refreshed store token")
			token = refreshed
			resp, err = client.VerifyLicense(token, []struct{ PluginID string }{{PluginID: pluginID}})
		}
	}
	if err != nil {
		if errors.Is(err, ErrStoreUnauthorized) {
			m.logger.Errorf("[Plugin] License verify unauthorized for paid plugin %s: %v", pluginID, err)
			return token, pkgerrors.NewUserFacing(fmt.Errorf("商城登录已过期，请重新登录后再安装付费插件"))
		}
		// 许可证服务异常属技术错误：详细原因只写日志，用户侧给出可读提示
		m.logger.Errorf("[Plugin] License verify failed for paid plugin %s (technical detail): %+v", pluginID, err)
		return token, pkgerrors.NewUserFacing(fmt.Errorf("付费插件许可证校验失败，请确认已登录商城账号且网络正常后重试"))
	}
	if len(resp.Results) > 0 && resp.Results[0].Status != "valid" {
		return token, pkgerrors.NewUserFacing(fmt.Errorf("无法安装付费插件：%s", resp.Results[0].Message))
	}
	m.logger.Infof("[Plugin] Paid plugin %s license verified", pluginID)
	return token, nil
}

// checkVariantConflict 变体互斥检查：本地已安装同一插件的其他变体时拒绝安装，
// 要求用户先卸载当前版本（两个变体共用同一插件目录与注册键，同时存在会互相覆盖）。
func (m *Manager) checkVariantConflict(pluginID, storeName, variant string) error {
	return m.checkVariantConflictAgainst(m.findInstalledEntry(pluginID, storeName), variant)
}

// checkVariantConflictAgainst 按已安装条目校验目标变体是否互斥（全量版 / 轻量版二选一）。
// entry 为 nil 表示未安装，直接放行；同变体放行，交给安装链路按「已安装」或「原地升级」处理。
func (m *Manager) checkVariantConflictAgainst(entry *PluginEntry, variant string) error {
	if entry == nil {
		return nil
	}
	installed := m.installedVariantOf(entry)
	if installed == "" {
		// 历史包未声明变体且目录内无全量版资产：无法区分轻量版与单变体插件，不阻断安装。
		// 同 id 安装会原地覆盖，不会产生并存实例；新包声明 variant 后即可精确校验。
		return nil
	}
	target := normalizeVariant(variant)
	if installed == target {
		return nil
	}
	return pkgerrors.NewUserFacing(fmt.Errorf(
		"本地已安装该插件的%s，全量版与轻量版共用一套安装目录、只能二选一，当前版本可正常使用；如确需安装%s，请先在「插件管理」中卸载%s",
		VariantDisplayName(installed), VariantDisplayName(target), VariantDisplayName(installed)))
}

// UninstallPlugin 卸载插件（删除配置、注册记录和目录）。
// keepData=true 时先把白名单数据目录（vector_storage/runtime_cache_rag/model）移入
// plugins/_retired/ 暂存，其余照常删除；重装后可经 RestoreRetiredData 恢复
// （详见 plugin_retirement.go）。留存失败会中止卸载，绝不静默删除数据。
// BIZ-005：与商城安装/本地导入共用 installMu，避免删除与目录原子替换并发。
func (m *Manager) UninstallPlugin(pluginID string, keepData bool) error {
	if !m.installMu.TryLock() {
		return pkgerrors.NewUserFacing(fmt.Errorf("已有插件正在安装或升级，请稍候再试"))
	}
	defer m.installMu.Unlock()
	return m.uninstallPluginLocked(pluginID, keepData)
}

// uninstallPluginLocked 卸载实现；调用方必须已持有 installMu
// （内部清理链路 cleanupDuplicateRegistrations 已在安装临界区内）。
func (m *Manager) uninstallPluginLocked(pluginID string, keepData bool) error {
	pluginID = m.resolvePluginID(pluginID)

	if err := m.DisablePlugin(pluginID); err != nil {
		m.logger.Warnf("[Plugin] Failed to disable plugin %s during uninstall: %v", pluginID, err)
	}

	// 立即释放插件上下文的日志文件句柄（entry.Ctx logger 持有 runtime_cache/logs 写句柄）。
	// DisablePlugin 按设计保留 ctx（重启场景），但卸载后不会有重启——不释放则后续
	// RemoveAll 必然 Access denied，且 RemoveAll 会先删掉未上锁文件（含 lancedb_go.dll）
	// 形成半删除目录（2026-11-13 智能工坊卸载重装事故）。升级链路同款处理见
	// marketplace_install.go / local_import.go。
	m.releasePluginContext(pluginID)

	// 卸载留存：用户勾选保留时，先于注销/目录删除把白名单数据目录移入 _retired 暂存。
	// 留存失败必须中止卸载——历史实现在失败后仅记 Warn 便继续 RemoveAll，使「保留数据」
	// 勾选形同虚设（向量索引与知识库被整目录删除的事故根因）。
	var retiredDir string
	var retiredItems []string
	if keepData {
		dir, items, err := m.retirePluginData(pluginID)
		if err != nil {
			m.logger.Errorf("[Plugin] Abort uninstall %s: failed to retire data: %v", pluginID, err)
			return pkgerrors.NewUserFacing(fmt.Errorf(
				"未能保留插件数据（文件可能正被其他程序占用），已中止卸载，本地数据未被删除；请关闭占用程序后重试"))
		}
		retiredDir, retiredItems = dir, items
	}

	if err := m.registry.Unregister(pluginID); err != nil {
		// 注销失败：把已搬入暂存的留存数据还原，避免「插件仍注册但数据缺失」的半坏状态
		m.rollbackRetiredData(pluginID, retiredDir, retiredItems)
		// 注销失败属技术错误：详细原因只写日志，用户侧给出可读提示
		m.logger.Errorf("[Plugin] Unregister plugin %s failed (technical detail): %+v", pluginID, err)
		return pkgerrors.WrapWithCode(
			fmt.Errorf("%s", pkgerrors.ErrorMessage(pkgerrors.ErrPluginUninstallFail)),
			pkgerrors.ErrPluginUninstallFail,
		)
	}

	// D9：卸载清除运行意图 / 待配置 / 轻量确认标记，重装按首次安装处理（intent=none），
	// 避免「卸载 → 重装」因残留 running_intent 自动启动（与「安装不自动启动」冲突）。
	m.clearPluginLifecycle(pluginID)

	// 3-13: 卸载时完整删除插件目录。
	// Windows 下进程退出后文件句柄释放存在延迟（即使 Stop 已等待退出，杀软扫描等也可能短暂占用），
	// 立即 RemoveAll 可能失败（Access denied）；重试数次，残留目录会在下次安装的备份步骤被再次清理。
	var deleteErr error
	for attempt := 1; attempt <= 5; attempt++ {
		if err := m.configManager.Delete(pluginID); err == nil {
			deleteErr = nil
			break
		} else {
			deleteErr = err
			m.logger.Warnf("[Plugin] Delete plugin dir for %s attempt %d/5 failed: %v", pluginID, attempt, err)
			time.Sleep(300 * time.Millisecond)
		}
	}
	if deleteErr != nil {
		// 诚实日志：删除失败时目录残留是事实，不能继续报 "directory cleaned" 掩盖
		// 半删除状态（此前因日志句柄泄漏，卸载必失败但日志仍称"已清理"）。
		m.logger.Warnf("[Plugin] Failed to delete plugin directory %s after retries: %v (residual files will be cleaned on next install)", pluginID, deleteErr)
		m.logger.Infof("[Plugin] Plugin uninstalled (directory partially cleaned): %s", pluginID)
	} else {
		m.logger.Infof("[Plugin] Plugin uninstalled (directory cleaned): %s", pluginID)
	}

	// 2-11: 卸载时完整清理 app_config 中的插件注册与 API Key（立即持久化）
	if appCfg := m.configManager.GetAppConfigManager(); appCfg != nil {
		if err := appCfg.UnregisterPlugin(pluginID); err != nil {
			m.logger.Warnf("[Plugin] Failed to clean app_config for plugin %s: %v", pluginID, err)
		}
	}

	m.logger.Infof("[Plugin] Plugin uninstalled (directory cleaned): %s", pluginID)
	return nil
}
