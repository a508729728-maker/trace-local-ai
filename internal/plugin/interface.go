package plugin

import "context"

// 钩子事件名称常量（主程序和插件统一引用，避免硬编码字符串散布）
const (
	// ==================== Vector 插件钩子 ====================
	HookVectorChat                   = "vector.chat"                     // LLM 对话
	HookVectorSearch                 = "vector.search"                   // 向量搜索
	HookVectorGenerateEmbedding      = "vector.generate_embedding"       // 生成单个嵌入向量
	HookVectorGenerateEmbeddings     = "vector.generate_embeddings"      // 批量生成嵌入向量
	HookVectorGetStatus              = "vector.get_status"               // 获取插件状态
	HookVectorSetMode                = "vector.set_mode"                 // 设置嵌入模式
	HookVectorSetPowerMode           = "vector.set_power_mode"           // 设置资源模式（节能/均衡/性能）
	HookVectorSetMultimodalMode      = "vector.set_multimodal_mode"      // 设置多模态模式（EG2 全模态，P0 仅落配置）
	HookVectorGetConfig              = "vector.get_config"               // 获取插件配置
	HookVectorDownloadModel          = "vector.download_model"           // 下载嵌入模型
	HookVectorImportModel            = "vector.import_model"             // 导入嵌入模型
	HookVectorGetModelInfo           = "vector.get_model_info"           // 获取模型信息
	HookVectorIndex                  = "vector.index"                    // 索引文档
	HookVectorIndexStatus            = "vector.index_status"             // 获取索引状态
	HookVectorRebuildIndex           = "vector.rebuild_index"            // 重建索引
	HookVectorClearHistory           = "vector.clear_history"            // 清除对话历史
	HookVectorLLMConfig              = "vector.llm_config"               // 获取 LLM 配置
	HookVectorLLMTest                = "vector.llm_test"                 // LLM 连通性测试
	HookVectorLLMHealth              = "vector.llm_health"               // 获取 LLM 后台自检状态（异步自检结果）
	HookVectorLLMProviders           = "vector.llm_providers"            // 获取 LLM 提供商列表
	HookVectorIndexParamsGet         = "vector.index_params_get"         // 获取索引构建节奏参数
	HookVectorIndexParamsSet         = "vector.index_params_set"         // 设置索引构建节奏参数
	HookVectorIndexScopeGet          = "vector.index_scope_get"          // 获取索引范围（目录白名单，空=不限制）
	HookVectorIndexScopeSet          = "vector.index_scope_set"          // 设置索引范围（目录白名单）
	HookVectorHotColdGet             = "vector.hot_cold_get"             // 获取冷热分离（LanceDB 双表）配置
	HookVectorHotColdSet             = "vector.hot_cold_set"             // 设置冷热分离（LanceDB 双表）配置
	HookVectorValidate               = "vector.validate"                 // 校验配置
	HookVectorConsentGet             = "vector.consent_get"              // 获取用户授权状态
	HookVectorConsentSet             = "vector.consent_set"              // 设置用户授权状态
	HookVectorGenerateImageEmbedding = "vector.generate_image_embedding" // 生成图片嵌入向量
	HookVectorIndexImage             = "vector.index_image"              // 索引图片
	HookVectorIndexMedia             = "vector.index_media"              // 音视频文件级入库（切片 + 转写/抽帧 + 嵌入）
	HookVectorIndexAudio             = "vector.index_audio"              // 音视频单个音频切片入库
	HookVectorIndexVideoFrame        = "vector.index_video_frame"        // 音视频单个视频帧入库
	HookVectorSearchByImage          = "vector.search_by_image"          // 以图搜图
	HookVectorSearchImageByText      = "vector.search_image_by_text"     // 以文搜图（文本向量检索图片索引）
	HookVectorImageIndexStatus       = "vector.image_index_status"       // 获取图片索引状态
	HookVectorRebuildImageIndex      = "vector.rebuild_image_index"      // 重建图片索引
	HookVectorDownloadClipModel      = "vector.download_clip_model"      // 下载 CLIP 模型
	HookVectorDownloadEG2Model       = "vector.download_eg2_model"       // 下载 EG2 多模态模型（文本塔 + vision 塔）
	HookVectorImportEG2Model         = "vector.import_eg2_model"         // 导入本地 EG2 多模态模型（文件夹扫描）
	HookVectorImportClipModel        = "vector.import_clip_model"        // 导入 CLIP 模型
	HookVectorClipModelInfo          = "vector.clip_model_info"          // 获取 CLIP 模型信息
	HookVectorDownloadOnnxRuntime    = "vector.download_onnxruntime"     // 下载 ONNX Runtime
	HookVectorFixCGOEnv              = "vector.fix_cgo_env"              // 修复 CGO 环境
	HookVectorDownloadLanceDB        = "vector.download_lancedb"         // 下载 LanceDB 依赖库
	HookVectorLanceDBInfo            = "vector.lancedb_info"             // 获取 LanceDB 依赖库信息
	HookVectorStorageMaintenance     = "vector.storage_maintenance"      // 清理历史版本/合并碎片（释放磁盘空间）
	HookVectorBackupCreate           = "vector.backup_create"            // 知识库逻辑快照备份（维护窗口内 VACUUM INTO + LanceDB prune 后打包 zip）
	HookVectorBackupRestore          = "vector.backup_restore"           // 知识库备份恢复（校验 manifest → 解压暂存 → 写 pending 标记，重启生效）
	HookVectorBackupStatus           = "vector.backup_status"            // 查询备份/恢复后台任务状态
	HookVectorChunkParamsInfo        = "vector.chunk_params_info"        // 查询当前生效切片参数（模型能力自适应结果，供 UI 展示）
	HookVectorCoverageReport         = "vector.coverage_report"          // 索引覆盖体检：候选/已索引/缺失/死信/提取状态汇总
	HookVectorHealth                 = "vector.health"                   // 向量插件健康检查
	HookVectorScanModels             = "vector.scan_models"              // 自动扫描本地模型文件
	HookVectorAnalyzeImport          = "vector.analyze_import"           // 分析导入候选（预览文件清单、模型类型）
	HookVectorSync                   = "vector.sync"                     // 增量同步文件向量（文件变更时增量更新向量索引）
	HookVectorSyncDelete             = "vector.sync_delete"              // 增量删除文件向量（文件删除时同步删除向量索引记录，P1-5）
	HookVectorExtractStatus          = "vector.extract_status"           // 查询文件正文提取状态（ok/filename_only/encrypted/parse_failed）
	HookVectorTagsGet                = "vector.tags_get"                 // 查询文件标签（批量）
	HookVectorTagsSet                = "vector.tags_set"                 // 覆盖保存文件标签（manual 优先）
	HookVectorTagsDelete             = "vector.tags_delete"              // 删除单个文件标签（记为抑制，AI 不再回填）
	HookVectorResolveStoreFallback   = "vector.resolve_store_fallback"   // 存储故障用户决策（重试 Qdrant / 降级默认库 lance）
	HookVectorChunkBackfill          = "vector.chunks_backfill"          // 切片正文回灌（主程序检测到 file_chunks 缺失时触发，重提取正文上报，不动向量）

	// ==================== RAG 知识库钩子 ====================
	HookRAGSearchAll          = "rag.search_all"           // 搜索所有知识库
	HookRAGListKB             = "rag.list_kb"              // 列出知识库
	HookRAGCreateKB           = "rag.create_kb"            // 创建知识库
	HookRAGUpdateKB           = "rag.update_kb"            // 更新知识库（名称/描述/标签/分块参数）
	HookRAGDeleteKB           = "rag.delete_kb"            // 删除知识库
	HookRAGGetKBStats         = "rag.get_kb_stats"         // 获取知识库统计信息
	HookRAGAddDocuments       = "rag.add_documents"        // 批量添加文档
	HookRAGRemoveDocuments    = "rag.remove_documents"     // 移除文档
	HookRAGGetDocuments       = "rag.get_documents"        // 获取文档列表
	HookRAGChat               = "rag.chat"                 // 知识库对话
	HookRAGRebuildIndex       = "rag.rebuild_index"        // 重建知识库索引
	HookRAGCreateDocument     = "rag.create_document"      // 创建文档（手动撰写）
	HookRAGGetDocumentContent = "rag.get_document_content" // 获取文档内容
	HookRAGAIExpand           = "rag.ai_expand"            // AI 扩写
	HookRAGAIPolish           = "rag.ai_polish"            // AI 润色

	// ==================== Reranker 钩子 ====================
	HookRerankRerank    = "rerank.rerank"    // 重排序
	HookRerankConfigure = "rerank.configure" // 配置重排序器
	HookRerankStatus    = "rerank.status"    // 获取重排序器状态

	// ==================== 全息媒体库插件钩子（holomedia） ====================
	// 主程序（file_source）扫描到媒体文件后经 HookHolomediaIngest 批量推送给插件，
	// 插件负责语义生成/缩略图/向量，主程序不参与媒体解码，严守进程隔离。
	HookHolomediaIngest          = "holomedia.ingest"           // 媒体文件批量入队（主程序→插件）
	HookHolomediaRemove          = "holomedia.remove"           // 媒体文件批量移除（主程序→插件，文件删除时同步剔除派生记录）
	HookHolomediaScan            = "holomedia.scan"             // 手动触发处理当前队列/重扫
	HookHolomediaGetStatus       = "holomedia.get_status"       // 插件状态（队列深度/内存/进度）
	HookHolomediaList            = "holomedia.list"             // 分页列表
	HookHolomediaTimeline        = "holomedia.timeline"         // 按时间分组
	HookHolomediaSearch          = "holomedia.search"           // 混合搜索（关键词+语义）
	HookHolomediaGetThumbnail    = "holomedia.get_thumbnail"    // 获取缩略图（文件路径，不返回 base64）
	HookHolomediaGetMediaMeta    = "holomedia.get_media_meta"   // 批量查询媒体元数据（主程序 SearchMedia 增强，只读）
	HookHolomediaGetDetail       = "holomedia.get_detail"       // 单个媒体详情
	HookHolomediaStats           = "holomedia.stats"            // 统计信息
	HookHolomediaRetryFailed     = "holomedia.retry_failed"     // 人工重试失败任务（人工优先级高于自动调度）
	HookHolomediaPrune           = "holomedia.prune"            // 立即清理失效记录（人工触发，绕过 retention 启动延迟）
	HookHolomediaGetConfig       = "holomedia.get_config"       // 获取插件配置
	HookHolomediaFaces           = "holomedia.faces"            // 人像聚类（预留）
	HookHolomediaLocations       = "holomedia.locations"        // 地点聚合（预留）
	HookHolomediaCategories      = "holomedia.categories"       // 智能分类（预留）
	HookHolomediaExportSemantics = "holomedia.export_semantics" // P2P：导出语义记录（预留）
	HookHolomediaImportSemantics = "holomedia.import_semantics" // P2P：导入语义记录（预留）
	HookHolomediaP2PAnnounce     = "holomedia.p2p_announce"     // P2P：广播新媒体语义（预留）

	// ==================== 技能管理插件钩子（skills） ====================
	// 技能仓库（导入/注册/启停/卸载）全部在插件进程内完成；主程序只经 TriggerHook 消费，
	// 保证技能文件读写不进入主进程，兼容 SKILL.md（Agent Skills / ClawHub / SkillHub）格式。
	HookSkillList       = "skills.skill_list"        // 列出已注册技能（含 enabled 状态）
	HookSkillImportFile = "skills.skill_import_file" // 从本地 SKILL.md 文件或技能文件夹导入
	HookSkillImportZip  = "skills.skill_import_zip"  // 从本地 zip 技能包导入
	HookSkillImportURL  = "skills.skill_import_url"  // 从 URL 下载 SKILL.md 导入
	HookSkillEnable     = "skills.skill_enable"      // 启用技能
	HookSkillDisable    = "skills.skill_disable"     // 禁用技能
	HookSkillDelete     = "skills.skill_delete"      // 卸载（删除）技能
	HookSkillContent    = "skills.skill_content"     // 读取技能正文（主程序 use_skill 调度用）
	HookSkillGetStatus  = "skills.get_status"        // 技能数量统计

	// ==================== 通用配置 Schema 钩子（第三方插件自定义配置界面） ====================
	// 第三方插件注册 {pluginID}.config_schema / {pluginID}.get_config / {pluginID}.set_config
	// 三个 hook 即可获得主程序通用配置表单（PluginSchemaForm 渲染），无需自带前端代码。
	// 契约详见《插件系统架构与第三方开发指南》：纯数据 JSON Schema，无代码执行。
	HookPluginConfigSchema = "config_schema" // {pluginID}.config_schema：返回配置 JSON Schema
	HookPluginGetConfig    = "get_config"    // {pluginID}.get_config：返回当前配置值
	HookPluginSetConfig    = "set_config"    // {pluginID}.set_config：保存配置，返回保存后配置
)

// Plugin 插件接口
type Plugin interface {
	ID() string
	Name() string
	Version() string
	Description() string
	Author() string
	Category() string

	Dependencies() []string

	Init(ctx *PluginContext, config map[string]interface{}) error
	Start() error
	Stop() error

	RegisterHooks(hookManager *HookManager)
}

// HookFunc 钩子函数签名
type HookFunc func(ctx context.Context, params []byte) ([]byte, error)

// Hook 钩子定义
type Hook struct {
	Event    string
	Handler  HookFunc
	Priority int
	PluginID string
}

// AppWindowConfig 应用型插件（拾趣套件）窗口规格
type AppWindowConfig struct {
	Width       int  `json:"width"`
	Height      int  `json:"height"`
	MinWidth    int  `json:"min_width"`
	MinHeight   int  `json:"min_height"`
	Resizable   bool `json:"resizable"`
	AlwaysOnTop bool `json:"always_on_top"`
}

// PluginInfo 插件元信息
type PluginInfo struct {
	ID string `json:"id"`
	// InternalID 插件内置（工厂）id：商城包内 plugin.json 的原始 id（如 preview）。
	// 当与商城行 id（如 2）不一致时，桌面端以行 id 作为注册键，此字段保留工厂 id，
	// 供前端选择对应的配置组件、子进程 host 查找插件工厂。
	InternalID   string   `json:"internal_id,omitempty"`
	Name         string   `json:"name"`
	Version      string   `json:"version"`
	Description  string   `json:"description"`
	Author       string   `json:"author"`
	Category     string   `json:"category"`
	Dependencies []string `json:"dependencies"`
	UIConfig     string   `json:"ui_component"`
	Binary       string   `json:"binary"` // 商城包契约：插件包内可执行文件相对路径
	Enabled      bool     `json:"enabled"`
	AliasOf      string   `json:"alias_of,omitempty"`
	// Variant 分发包变体：full=全量版；lite=轻量版（模型按需下载）。缺省视为 full。
	Variant string `json:"variant,omitempty"`

	// ===== 应用型插件（拾趣套件，独立窗口）字段 =====
	UIMode          string           `json:"ui_mode"`          // "window"=独立窗口应用型；""(缺省)=服务型(嵌入主程序)
	AutoStart       bool             `json:"auto_start"`       // 应用型：是否随主程序启动
	DefaultResident bool             `json:"default_resident"` // 应用型：默认是否常驻后台（关窗驻留托盘）
	Window          *AppWindowConfig `json:"window,omitempty"` // 应用型：窗口规格
	Icon            string           `json:"icon,omitempty"`   // 抽屉展示图标（emoji 兜底）
}
