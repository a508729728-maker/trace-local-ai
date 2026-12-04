package model

// WikiSinkRequest 「沉淀为 Wiki」请求：把一段 AI 回复写入知识库文档。
type WikiSinkRequest struct {
	// Title 文档标题；为空时从正文首个标题 / 首行自动推导
	Title string `json:"title"`
	// Content AI 回复原文（Markdown）
	Content string `json:"content"`
	// KBID 目标知识库 ID；为空时取第一个知识库
	KBID string `json:"kbId"`
	// Mode 处理方式：空=先判重；new=强制新建；overwrite=覆盖；append=追加
	Mode string `json:"mode"`
	// DocID 覆盖 / 追加的目标文档 ID（由冲突结果回传）
	DocID string `json:"docId"`
}

// WikiSinkResult 「沉淀为 Wiki」结果。
type WikiSinkResult struct {
	// Status conflict（需用户三选一）| created | updated | need_kb（没有可用知识库）
	Status string `json:"status"`
	KBID   string `json:"kbId"`
	KBName string `json:"kbName"`
	DocID  string `json:"docId"`
	Title  string `json:"title"`
	// Score 冲突场景下的 Top1 相似度
	Score float64 `json:"score"`
	// Existing 冲突场景下的已有文档信息
	Existing *WikiSinkDuplicate `json:"existing,omitempty"`
}

// WikiSinkDuplicate 判重命中的已有知识库文档。
type WikiSinkDuplicate struct {
	KBID  string  `json:"kbId"`
	DocID string  `json:"docId"`
	Title string  `json:"title"`
	Score float64 `json:"score"`
}

// 「沉淀为 Wiki」的状态与处理方式常量
const (
	WikiSinkStatusConflict = "conflict"
	WikiSinkStatusCreated  = "created"
	WikiSinkStatusUpdated  = "updated"
	// WikiSinkStatusNeedKB 没有任何可用知识库：前端提示用户先选择/创建知识库
	WikiSinkStatusNeedKB = "need_kb"

	WikiSinkModeNew       = "new"
	WikiSinkModeOverwrite = "overwrite"
	WikiSinkModeAppend    = "append"
)
