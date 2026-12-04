package model

// SearchFeedbackRequest 搜索结果行为反馈（阶段四动作1）。
// 只上报「查询类型 + 结果模态 + 动作」，不落查询原文与文件路径。
type SearchFeedbackRequest struct {
	Query    string `json:"query"`
	Modality string `json:"modality"`
	Action   string `json:"action"`
}

// SearchEventRequest 普通/语义搜索的隐式行为事件（一期）。
// 只上报事件所需的最小信息：Query 仅用于会话内负信号定位，不落盘；
// FileKey 使用结果 DTO 下发的稳定摘要，避免明文路径进入本地画像。
type SearchEventRequest struct {
	// Query 当前查询（rewrite 时为新查询）。
	Query string `json:"query"`
	// Action 事件动作：exposure/click/open/dwell/copy/preview/open_dir/rewrite/quick_close。
	Action string `json:"action"`
	// FileKey 结果条目的稳定文件标识（model.FileInfo.FileKey）；rewrite 事件可为空。
	FileKey string `json:"file_key,omitempty"`
	// Rank 该条目在本轮结果中的展示名次（1 起，只统计前 10 位）。
	Rank int `json:"rank,omitempty"`
	// PrevQuery rewrite 事件携带的上一轮查询（用于对上一轮已展示结果施加会话内负分）。
	PrevQuery string `json:"prev_query,omitempty"`
}
