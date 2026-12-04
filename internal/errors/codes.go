package errors

//go:generate go run github.com/a508729728-maker/trace-local-ai/cmd/tools/errorsgen -in codes.go -out ../../frontend/src/generated/errorCodes.ts

// ErrCodeVersion 错误码契约版本（与产品版本解耦）。
// 递增规则见 docs/04-技术规范/错误码规范_v1.1.md §5.4：
// 新增码 / 废弃码 / 语义变更 → 次版本 +1；仅文档措辞调整 → 修订号 +1。
// 本文件是错误码的唯一真源：其他端（前端、文档）一律由 cmd/tools/errorsgen 生成，禁止手抄码值。
const ErrCodeVersion = "1.4"

// ==================== 层级前缀 ====================
const (
	LayerManagement = 10000 // 管理层 1xxxx
	LayerBusiness   = 20000 // 业务层 2xxxx
	LayerSystem     = 30000 // 系统层 3xxxx
	LayerProtocol   = 40000 // 协议层 4xxxx
)

// ==================== 模块偏移 ====================
const (
	ModGeneral = 0   // 通用 xx000
	ModVector  = 100 // 向量 xx100
	ModRAG     = 200 // RAG   xx200
	ModSkill   = 500 // 技能 xx500
	ModRerank  = 600 // 重排 xx600
	ModLLM     = 700 // LLM  xx700
	// ModData 插件数据面（data.push/data.ack）：协议层 429xx，
	// 错误码语义见《插件数据统一存储规范_v1.1.md》第 7 章。
	ModData = 2900
)

// ==================== 通用成功码 ====================
const (
	CodeSuccess = 0 // 成功（所有层级通用）
)

// ==================== 管理层错误码 (1xxxx) ====================
const (
	ErrMgmtParamInvalid = LayerManagement + ModGeneral + 1 // 10001 参数错误
	ErrMgmtTimeout      = LayerManagement + ModGeneral + 2 // 10002 管理操作超时

	ErrPluginNotRunning    = LayerManagement + ModVector + 1  // 10101 向量插件未处于 running 状态
	ErrConfigReadFail      = LayerManagement + ModVector + 2  // 10102 无法读取 vector_config.json
	ErrConfigWriteFail     = LayerManagement + ModVector + 3  // 10103 无法写入配置文件
	ErrHealthCheckFail     = LayerManagement + ModVector + 4  // 10104 健康检查返回 false
	ErrPluginNotInstalled  = LayerManagement + ModVector + 5  // 10105 向量插件未安装
	ErrModeSwitchFail      = LayerManagement + ModVector + 6  // 10106 模式切换失败
	ErrPluginInstallFail   = LayerManagement + ModVector + 7  // 10107 插件安装失败
	ErrPluginUpgradeFail   = LayerManagement + ModVector + 8  // 10108 插件升级失败
	ErrPluginUninstallFail = LayerManagement + ModVector + 9  // 10109 插件卸载失败
	ErrPluginBinaryBroken  = LayerManagement + ModVector + 10 // 10110 插件程序无法启动
	ErrPluginLoadFail      = LayerManagement + ModVector + 11 // 10111 插件加载失败
	ErrPluginStartFail     = LayerManagement + ModVector + 12 // 10112 插件启动失败
	ErrPluginStopFail      = LayerManagement + ModVector + 13 // 10113 插件停止失败
	// ErrModeSwitchBusy 向量化/索引构建进行中拒绝切换模型（handleSetMode 入口守卫）：
	// 切换会关闭旧 ONNX session 重建 embedder，与向量化 pipeline 并发推理冲突（Cgo 崩溃风险），
	// 且切换后向量空间改变、进行中批次仍用旧模型产出（文本索引无自动重建）→ 检索错乱
	ErrModeSwitchBusy = LayerManagement + ModVector + 14 // 10114 向量化进行中，禁止切换模型
	// ErrVectorConfigLocked 插件运行中配置锁定（智能工坊生命周期约束）：
	// 运行中的向量引擎以启动时快照运行，运行中热改配置会产生"配置已改、引擎未变"的分裂态；
	// 统一策略为运行中锁死全部配置项，修改需先停止插件，再次启动时新配置生效。
	// 8 个写配置 hook（set_mode/set_multimodal_mode/llm_config save/consent_set/
	// index_params_set/index_scope_set/hot_cold_set/set_power_mode）入口守卫共用本码。
	ErrVectorConfigLocked = LayerManagement + ModVector + 15 // 10115 插件运行中，配置已锁定
	// ErrVectorNeedsConfig 插件待配置（缺模型 / API Key / 自定义 API URL）：
	// 属配置前置条件而非运行时故障，不重试、不计熔断；仅用户显式启动失败时落 blocked，
	// 配置页（下载 / 导入 / 填 Key）保持可用。详见插件生命周期技术规范 §8。
	ErrVectorNeedsConfig = LayerManagement + ModVector + 16 // 10116 插件待配置

	ErrKBNotFound      = LayerManagement + ModRAG + 1 // 10201 知识库 ID 不存在
	ErrKBDuplicateName = LayerManagement + ModRAG + 2 // 10202 知识库名称冲突

	ErrSkillListFail = LayerManagement + ModSkill + 1 // 10501 技能列表获取失败
)

// ==================== 业务层错误码 (2xxxx) ====================
const (
	ErrBizParamInvalid = LayerBusiness + ModGeneral + 1 // 20001 参数错误
	ErrBizTimeout      = LayerBusiness + ModGeneral + 2 // 20002 业务操作超时

	ErrSearchFail        = LayerBusiness + ModVector + 1 // 20101 语义搜索内部错误
	ErrSearchNoResult    = LayerBusiness + ModVector + 2 // 20102 搜索无匹配结果
	ErrSearchRateLimited = LayerBusiness + ModVector + 3 // 20103 搜索触发 QPS 限制
	ErrSearchPluginDown  = LayerBusiness + ModVector + 4 // 20104 向量插件不可用（熔断）

	ErrChatFail          = LayerBusiness + ModVector + 5 // 20105 聊天内部错误
	ErrChatCircuitOpen   = LayerBusiness + ModVector + 6 // 20106 聊天触发熔断
	ErrChatStreamTimeout = LayerBusiness + ModVector + 7 // 20107 流式对话超时

	ErrAPIKeyInvalid       = LayerBusiness + ModLLM + 1 // 20701 大模型 API Key 无效
	ErrBalanceInsufficient = LayerBusiness + ModLLM + 2 // 20702 API 余额不足
	ErrRateLimited         = LayerBusiness + ModLLM + 3 // 20703 API 调用被限流
	ErrAuthFailed          = LayerBusiness + ModLLM + 4 // 20704 API 认证失败 (401)
	ErrLLMStreamFail       = LayerBusiness + ModLLM + 5 // 20705 LLM SSE 流式请求失败
	ErrLLMReasoningTimeout = LayerBusiness + ModLLM + 6 // 20706 推理模型思考阶段超时
	// ErrModelNotActivated 服务商账号未开通该模型服务（如火山方舟部分模型需在控制台
	// 单独激活后才能按模型名调用，报错含 "has not activated the model"）。
	// 区别于 ErrModelNotFound：模型名真实存在、Key 也有效，纯账号侧服务未开通
	ErrModelNotActivated = LayerBusiness + ModLLM + 7 // 20707 模型服务未开通
	// ErrModelNotFound 模型名不存在或当前账号无访问权限（服务端 404，
	// 典型消息 "model does not exist or you do not have access"）
	ErrModelNotFound = LayerBusiness + ModLLM + 8 // 20708 模型不存在或无访问权限

	ErrEmbeddingFail = LayerBusiness + ModVector + 10 // 20110 文本向量化失败
	ErrTextTooLong   = LayerBusiness + ModVector + 11 // 20111 文本超过模型最大输入长度

	ErrRAGChatFail   = LayerBusiness + ModRAG + 1 // 20201 RAG 对话失败
	ErrDocImportFail = LayerBusiness + ModRAG + 2 // 20202 文档导入知识库失败

	ErrSkillNotFound    = LayerBusiness + ModSkill + 1 // 20501 技能 ID 不存在
	ErrSkillImportFail  = LayerBusiness + ModSkill + 2 // 20502 技能文件格式不正确
	ErrSkillExecTimeout = LayerBusiness + ModSkill + 3 // 20503 技能执行超时

	ErrRerankFail = LayerBusiness + ModRerank + 1 // 20601 重排序失败
)

// ==================== 系统层错误码 (3xxxx) ====================
const (
	ErrRebuildIndexFail  = LayerSystem + ModVector + 1 // 30101 向量索引重建失败
	ErrRebuildInProgress = LayerSystem + ModVector + 2 // 30102 索引重建已在进行中
	ErrIndexCorrupted    = LayerSystem + ModVector + 3 // 30103 索引文件损坏

	ErrModelDownloadFail   = LayerSystem + ModVector + 4 // 30104 模型下载失败
	ErrModelFileCorrupt    = LayerSystem + ModVector + 5 // 30105 模型文件校验失败
	ErrModelImportFail     = LayerSystem + ModVector + 6 // 30106 模型导入失败
	ErrOnnxRuntimeNotFound = LayerSystem + ModVector + 7 // 30107 ONNX Runtime DLL 缺失
	ErrBackupFail          = LayerSystem + ModVector + 8 // 30108 向量库备份/恢复失败
	// ErrVectorStoreUnavailable 向量存储服务（Qdrant）不可用：Qdrant 服务中途停止/报错/连接拒绝。
	// 语义为"业务已挂起，等待用户决策或后台探测恢复"，非静默降级——区别于 ErrSearchPluginDown（熔断降级）
	ErrVectorStoreUnavailable = LayerSystem + ModVector + 9 // 30109 向量存储服务不可用，向量化已暂停

	// ===== 系统层通用段（应用自更新 / 资源获取 / 日志打包）=====
	// 下载/校验/应用三段语义与更新流程阶段一一对应；主题等资源获取与日志打包
	// 同属"主程序自身系统资源操作"，挂在通用段而非向量段。
	ErrUpdateDownloadFail   = LayerSystem + ModGeneral + 1 // 30001 应用更新包下载失败
	ErrUpdateVerifyFail     = LayerSystem + ModGeneral + 2 // 30002 更新包校验失败
	ErrUpdateApplyFail      = LayerSystem + ModGeneral + 3 // 30003 更新应用失败
	ErrResourceDownloadFail = LayerSystem + ModGeneral + 4 // 30004 主题/资源获取失败
	ErrLogExportFail        = LayerSystem + ModGeneral + 5 // 30005 日志导出/打包失败
)

// ==================== 协议层错误码 (4xxxx) ====================
const (
	ErrRPCTimeout      = LayerProtocol + ModGeneral + 1 // 40001 RPC 调用超时
	ErrRPCConnBroken   = LayerProtocol + ModGeneral + 2 // 40002 插件进程退出或管道断裂
	ErrPluginNotLoaded = LayerProtocol + ModGeneral + 3 // 40003 调用的插件未加载
	ErrMgmtChannelDown = LayerProtocol + ModGeneral + 4 // 40004 HTTP 管理端口无法连接
	ErrParentRPCFail   = LayerProtocol + ModGeneral + 5 // 40005 子进程拉取主进程数据失败
	// ErrHookPanic 插件钩子 handler 执行 panic（Hook 层 recover 捕获）。
	// 语义是"插件已加载但执行崩溃"，区别于 ErrPluginNotLoaded（插件未加载）——处置为重启插件，非重新加载
	ErrHookPanic = LayerProtocol + ModGeneral + 6 // 40006 插件钩子执行异常（panic）

	// ===== 插件数据面（data.push / data.ack）=====
	ErrDataCapacityExceeded = LayerProtocol + ModData + 1 // 42901 单插件单实体数据量超上限
	ErrDataBatchTooLarge    = LayerProtocol + ModData + 2 // 42902 单批条数超上限
	ErrDataRevConflict      = LayerProtocol + ModData + 3 // 42903 版本冲突且不可自动合并
	ErrDataSourceMismatch   = LayerProtocol + ModData + 4 // 42904 Token 绑定插件与请求 plugin_id 不一致
	ErrDataSchemaInvalid    = LayerProtocol + ModData + 5 // 42905 实体/字段/scope 校验失败
	ErrDataMaintenance      = LayerProtocol + ModData + 6 // 42906 迁移或索引重建维护窗口
)

// ==================== HTTP 层兼容（model.go 已有常量） ====================
// 以下常量与 internal/model/model.go 中的 CodeXxx 保持一致
const (
	CodeIndexInProgress  = 1  // 索引进行中
	CodeInvalidParam     = 2  // 参数无效
	CodeIndexNotReady    = 3  // 索引未就绪
	CodeDatabaseError    = 4  // 数据库错误
	CodeFileNotFound     = 5  // 文件未找到
	CodePermissionDenied = 6  // 权限不足
	CodeUnknownError     = 99 // 未知错误
)

// ErrorMessage 错误码 → 用户可读消息
func ErrorMessage(code int) string {
	messages := map[int]string{
		// 管理层
		ErrMgmtParamInvalid:    "请求参数格式不正确",
		ErrMgmtTimeout:         "管理操作超时，请稍后重试",
		ErrPluginNotRunning:    "智能工坊未启动，点「启动插件」即可使用",
		ErrConfigReadFail:      "配置文件读取失败，请检查文件权限",
		ErrConfigWriteFail:     "配置文件写入失败，请检查磁盘空间或权限",
		ErrHealthCheckFail:     "智能工坊需要重新启动",
		ErrPluginNotInstalled:  "智能工坊还未安装，请先安装",
		ErrModeSwitchFail:      "模式切换没有成功，已恢复原设置",
		ErrPluginInstallFail:   "插件安装失败，请稍后重试；若持续失败，请到插件管理页查看详情或联系插件提供方",
		ErrPluginUpgradeFail:   "插件升级失败，请稍后重试；若持续失败，请重新安装该插件",
		ErrPluginUninstallFail: "插件卸载失败，请先停止该插件后再试",
		ErrPluginBinaryBroken:  "智能工坊启动没有成功，请更新到最新版本后重试",
		ErrPluginLoadFail:      "智能工坊加载没有成功，请禁用后重新启用",
		ErrPluginStartFail:     "启动没有成功，请稍后重试",
		ErrPluginStopFail:      "停止没有成功，请稍后重试",
		ErrModeSwitchBusy:      "正在建立索引，完成后即可切换模型",
		ErrVectorConfigLocked:  "智能工坊运行中，配置暂不可修改；停止后可调整，重新启动即生效",
		ErrVectorNeedsConfig:   "智能工坊待配置：请先补齐模型或 API Key，再点启动",
		ErrKBNotFound:          "知识库不存在，请刷新列表",
		ErrKBDuplicateName:     "知识库名称已存在，请使用其他名称",
		ErrSkillListFail:       "技能列表暂时获取不到，请稍后重试",

		// 业务层
		ErrBizParamInvalid:     "请求参数不合法，请检查输入",
		ErrBizTimeout:          "操作超时，请稍后重试",
		ErrSearchFail:          "搜索服务异常，已自动切换到本地搜索",
		ErrSearchNoResult:      "未找到匹配结果，请尝试其他关键词",
		ErrSearchRateLimited:   "操作过于频繁，请稍后重试",
		ErrSearchPluginDown:    "智能工坊暂时不可用，已切换到本地搜索",
		ErrChatFail:            "AI 对话暂时不可用，请稍后重试",
		ErrChatCircuitOpen:     "AI 服务暂时不可用，请稍后重试",
		ErrChatStreamTimeout:   "AI 响应超时，请重试或切换模型",
		ErrAPIKeyInvalid:       "API Key 未配置或已失效，请在插件设置中配置",
		ErrBalanceInsufficient: "API 余额不足，请充值后重试",
		ErrRateLimited:         "API 请求频率超限，请稍后重试",
		ErrAuthFailed:          "API 认证失败，请检查 API Key 是否正确",
		ErrLLMStreamFail:       "AI 服务暂时不可用，请稍后重试",
		ErrLLMReasoningTimeout: "模型推理时间过长，已自动重试",
		ErrModelNotActivated:   "该模型未在你的服务商账号下开通，请到服务商控制台开通该模型服务后重试",
		ErrModelNotFound:       "模型 ID 不存在或无访问权限，请检查模型名是否正确，并确认已在控制台开通该模型",
		ErrEmbeddingFail:       "文本向量化失败，请检查模型文件",
		ErrTextTooLong:         "文本超过模型最大输入长度，已自动截断",
		ErrRAGChatFail:         "知识库对话暂时不可用，已改为普通对话",
		ErrDocImportFail:       "文档导入失败，请检查文件格式",
		ErrSkillNotFound:       "技能不存在，请刷新列表",
		ErrSkillImportFail:     "技能导入失败，请检查文件格式",
		ErrSkillExecTimeout:    "技能执行超时，已自动终止",
		ErrRerankFail:          "重排序失败，已跳过重排",

		// 系统层
		ErrRebuildIndexFail:       "索引重建失败，请检查磁盘空间后重试",
		ErrRebuildInProgress:      "索引重建已在进行中，请等待完成",
		ErrIndexCorrupted:         "索引文件损坏，建议清空重建",
		ErrModelDownloadFail:      "模型下载失败，请尝试切换镜像源",
		ErrModelFileCorrupt:       "模型文件校验失败，请重新下载",
		ErrModelImportFail:        "模型导入失败，请检查文件是否完整",
		ErrOnnxRuntimeNotFound:    "运行组件缺失，请更新或重新安装后重试",
		ErrBackupFail:             "备份或恢复没有成功，请检查磁盘空间后重试",
		ErrVectorStoreUnavailable: "向量存储服务暂时不可用，向量化已暂停；请在智能工坊中选择重试或其他存储方式",

		// 系统层通用段
		ErrUpdateDownloadFail:   "应用更新包下载失败，请检查网络后重试",
		ErrUpdateVerifyFail:     "更新包校验失败，请重新下载更新包",
		ErrUpdateApplyFail:      "更新应用失败，请重新下载更新包后重试",
		ErrResourceDownloadFail: "主题/资源获取失败，请检查网络后重试",
		ErrLogExportFail:        "日志打包失败，请稍后重试",

		// 协议层
		ErrRPCTimeout:      "智能工坊响应超时，请稍后重试",
		ErrRPCConnBroken:   "智能工坊连接中断，正在恢复",
		ErrPluginNotLoaded: "智能工坊未启用，请先启用",
		ErrMgmtChannelDown: "操作没有完成，请稍后重试",
		ErrParentRPCFail:   "数据同步没有完成，正在重试",
		ErrHookPanic:       "智能工坊执行中断，请重新启动后重试",

		// 插件数据面
		ErrDataCapacityExceeded: "数据量已达上限，请先清理历史数据后重试",
		ErrDataBatchTooLarge:    "单批数据量过大，请分批处理",
		ErrDataRevConflict:      "数据版本冲突，已保留原有数据并记录冲突",
		ErrDataSourceMismatch:   "数据来源校验未通过，已阻止本次访问",
		ErrDataSchemaInvalid:    "数据格式校验未通过，请检查内容格式",
		ErrDataMaintenance:      "数据正在整理，请稍后重试",

		// HTTP 层兼容
		CodeIndexInProgress:  "索引正在后台进行中",
		CodeInvalidParam:     "请求参数不合法",
		CodeIndexNotReady:    "索引数据未就绪",
		CodeDatabaseError:    "数据库操作异常",
		CodeFileNotFound:     "文件未找到",
		CodePermissionDenied: "文件访问权限不足",
		CodeUnknownError:     "未知错误",
	}

	if msg, ok := messages[code]; ok {
		return msg
	}
	return "未知错误"
}

// IsRetryable 判断错误码是否支持自动重试
func IsRetryable(code int) bool {
	switch code {
	case ErrMgmtTimeout, ErrBizTimeout, ErrRPCTimeout,
		ErrSearchRateLimited, ErrRateLimited,
		ErrRPCConnBroken, ErrMgmtChannelDown,
		ErrParentRPCFail, ErrChatCircuitOpen, ErrHookPanic,
		ErrPluginInstallFail, ErrPluginUpgradeFail, ErrPluginStartFail,
		ErrVectorStoreUnavailable, ErrDataMaintenance,
		ErrUpdateDownloadFail, ErrResourceDownloadFail:
		return true
	default:
		return false
	}
}

// IsCircuitBreakError 判断是否应触发熔断计数
func IsCircuitBreakError(code int) bool {
	switch code {
	case ErrSearchFail, ErrChatFail, ErrLLMStreamFail,
		ErrRPCTimeout, ErrRPCConnBroken:
		return true
	default:
		return false
	}
}
