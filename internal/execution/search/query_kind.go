package search

import "strings"

// QueryKind 查询类型（阶段四行为画像的稳定分组键：编号、短词、长句）。
type QueryKind string

const (
	QueryKindExactCode QueryKind = "exact_code"
	QueryKindShort     QueryKind = "short"
	QueryKindLong      QueryKind = "long"
)

// feedbackShortQueryRunes 反馈分组用短查询阈值：<4 字符视为短词（FTS 精确略占优）。
const feedbackShortQueryRunes = 4

// ClassifyQueryKind 对查询做稳定分类（与精确编号路由、短查询路由同一套判定，避免口径分裂）：
// 纯编号/型号 → exact_code；短词 → short；长句 → long。用于按类型累计反馈并动态调权。
func ClassifyQueryKind(query string) QueryKind {
	q := strings.TrimSpace(query)
	if q == "" {
		return QueryKindShort
	}
	if isExactCodeQuery(q) {
		return QueryKindExactCode
	}
	if len([]rune(q)) < feedbackShortQueryRunes {
		return QueryKindShort
	}
	return QueryKindLong
}
