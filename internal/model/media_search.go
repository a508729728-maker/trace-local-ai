package model

// media_search.go 主程序统一媒体检索契约（P1：媒体聚合入口）。
// 主程序是唯一搜索网关：图片以文搜图走向量通道（智能工坊图像索引），
// 图片/视频/音频统一走关键词通道；媒体库插件只负责向量入库与展示，不再内嵌检索。

// 媒体检索命中来源（MediaCard.Match）
const (
	MediaMatchSemantic = "semantic" // 仅向量通道命中
	MediaMatchKeyword  = "keyword"  // 仅关键词通道命中
	MediaMatchHybrid   = "hybrid"   // 两路均命中（RRF 融合）
	MediaMatchRecent   = "recent"   // 空查询：按修改时间倒序的最近媒体
)

// MediaSearchRequest 媒体检索请求
type MediaSearchRequest struct {
	Query string `json:"query"`
	// MediaType image（默认）/ video / audio / all（按最近媒体流展示）
	MediaType string `json:"media_type"`
	TopK      int    `json:"top_k"` // 向量召回量：默认 24，上限 50
	Limit     int    `json:"limit"` // 返回条数：默认 40，上限 100
	Offset    int    `json:"offset"`
}

// MediaCard 媒体卡片（前端可直接渲染的扁平结构）
type MediaCard struct {
	ID           string  `json:"id"`   // = path，稳定去重键
	Path         string  `json:"path"` // 绝对路径，前端拼 /localmedia/<base64url(path)> 预览
	Name         string  `json:"name"`
	Ext          string  `json:"ext"`        // 小写带点，如 ".jpg"
	MediaType    string  `json:"media_type"` // image / video / audio（按扩展名判定）
	Size         int64   `json:"size"`
	ModifiedTime int64   `json:"modified_time"` // Unix 毫秒（与 FileInfo 一致）
	Width        int     `json:"width,omitempty"`
	Height       int     `json:"height,omitempty"`
	TakenAt      int64   `json:"taken_at,omitempty"`   // Unix 秒
	ThumbPath    string  `json:"thumb_path,omitempty"` // 缩略图磁盘路径（有则优先于原图预览）
	Score        float64 `json:"score"`                // RRF 融合分（仅排序/调试）
	Rank         int     `json:"rank"`                 // 1-based
	Match        string  `json:"match"`                // semantic / keyword / hybrid / recent
	Vectorized   bool    `json:"vectorized"`           // 是否由向量通道命中（已在图像索引中）
}

// MediaSearchResult 媒体检索结果（永不返回 error，失败以 Degraded + Info 表达）
type MediaSearchResult struct {
	Items    []MediaCard `json:"items"`
	Total    int         `json:"total"`
	// TotalIsEstimate 标记 Total 是否为估算值（关键词 + 向量 RRF 融合只持有候选池，
	// 无法全库精确计数）；空查询的「最近媒体流」走真实分页计数，保持 false。
	TotalIsEstimate bool   `json:"total_is_estimate,omitempty"`
	Degraded        bool   `json:"degraded"`
	Info            string `json:"info,omitempty"`
	Took            int64  `json:"took"`
}
