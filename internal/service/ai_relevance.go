package service

import (
	"context"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

// ai_relevance.go 规则版相关性门（P1）+ 检索侧相关性熔断（Relevance Gate）。
//
// 设计目标：把「地板分」升级为「有条件的相关性」——高分直接放行；
// 地板分附近的命中必须能从路径/标题中找到查询关键词，否则视为噪声，
// 不进入模型上下文；Top1 相似度低于熔断阈值时整轮素材作废（改用通用知识回答）。

const (
	// relevanceDirectScore 语义分数达到该值即视为相关，直接保留。
	// 依据：bge-small-zh-v1.5 对短查询 vs 长文档的正常召回约 0.50~0.68，
	// 0.40 以上基本可用；0.30~0.40 属于噪声与弱相关的重叠区。
	relevanceDirectScore = 0.4
	// ragCitationMinScore 单条引用的相似度下限：与相关性熔断阈值同口径（0.6）。
	// 低于该值的向量召回不得进入模型上下文；地板分至 0.6 的弱相关条目还要再过
	// keepRelevantHit（路径/标题需含查询关键词），两道闸叠加避免"弱相关硬答"。
	// 口径：score==0 的关键词（FTS 精确）命中条目不受此限——它们不是弱语义结果。
	ragCitationMinScore = model.DefaultRelevanceGateScore
	// relevanceFloorScore 规则门的绝对下限。
	// 与检索侧 SemanticMinScoreFloor（0.42）解耦：插件 RAG 通道仍以 0.30 为召回地板，
	// 本门需要对其命中做"路径/标题关键词二次确认"；主程序语义通道已在 0.42 处剪枝，
	// 不会把 <0.42 的命中带到这里。
	relevanceFloorScore = 0.30
	// minRelevanceKeywordRunes 参与路径匹配的关键词最小长度（按 rune 计）。
	minRelevanceKeywordRunes = 2
	// relevanceCliffRatio 断崖判定比例：后续命中低于 Top1*ratio 视为「断崖式下跌」，
	// 属于熔断边缘的弱相关噪声，直接丢弃，只把最相关的 1-2 条素材塞给模型。
	relevanceCliffRatio = 0.75
	// relevanceCliffKeep 出现断崖时最多保留的素材条数。
	relevanceCliffKeep = 2
	// relevanceFallbackMaterialLimit 关键词降级通道最多注入的文件素材数（1-2 条足够）。
	relevanceFallbackMaterialLimit = 2
)

// cliffKeepCount 断崖裁剪：scores 按得分降序，返回应保留的素材条数。
//   - 有任一条目缺少相似度分（关键词精确命中）时不裁剪，避免误伤；
//   - Top1 极高且后续命中低于 Top1*relevanceCliffRatio 时，只保留断崖前的高分条目（≤2 条）。
func cliffKeepCount(scores []float64) int {
	n := len(scores)
	if n <= 2 {
		return n
	}
	top := scores[0]
	if top <= 0 {
		return n
	}
	for _, score := range scores {
		if score <= 0 {
			return n
		}
	}
	for i := 1; i < n; i++ {
		if scores[i] >= top*relevanceCliffRatio {
			continue
		}
		if i > relevanceCliffKeep {
			return relevanceCliffKeep
		}
		return i
	}
	return n
}

// filterFallbackMaterialFiles 关键词降级通道的「断崖等价裁剪」。
// 该通道没有逐条相似度分，无法直接算断崖：BM25 榜首始终保留，
// 其余命中必须能在文件名/路径中找到查询词，否则视为关键词噪声丢弃；
// 最终素材数不超过 relevanceFallbackMaterialLimit。
func (s *AIService) filterFallbackMaterialFiles(ctx context.Context, files []model.FileInfo, query string) []model.FileInfo {
	if len(files) <= 1 {
		return files
	}
	keywords := relevanceKeywords(query)
	kept := make([]model.FileInfo, 0, relevanceFallbackMaterialLimit)
	kept = append(kept, files[0]) // BM25 榜首：最相关，始终保留
	for _, f := range files[1:] {
		if len(kept) >= relevanceFallbackMaterialLimit {
			break
		}
		if len(keywords) == 0 || matchAnyKeyword(f.Name+" "+f.Path, keywords) {
			kept = append(kept, f)
			continue
		}
		if s != nil {
			s.logD(ctx, "关键词通道断崖裁剪：%s（文件名不含查询词）", f.Path)
		}
	}
	return kept
}

// matchAnyKeyword 判断 haystack 是否包含任一关键词（统一小写）。
func matchAnyKeyword(haystack string, keywords []string) bool {
	lower := strings.ToLower(haystack)
	for _, kw := range keywords {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

// relevanceGateThreshold 返回本轮生效的相关性熔断阈值（配置缺失时用默认 0.45）。
func (s *AIService) relevanceGateThreshold() float64 {
	if s != nil && s.configService != nil {
		if v := s.configService.GetHybridConfig().RelevanceGateScore; v > 0 {
			return v
		}
	}
	return model.DefaultRelevanceGateScore
}

// belowRelevanceGate 判断 Top1 相似度是否低于相关性熔断阈值。
// topScore<=0 表示本轮没有可比的语义分数（纯关键词 / 语义通道不可用），
// 此时不做余弦熔断，避免把正常的文件名精确命中误杀。
func belowRelevanceGate(topScore, threshold float64) bool {
	if topScore <= 0 {
		return false
	}
	if threshold <= 0 {
		threshold = model.DefaultRelevanceGateScore
	}
	return topScore < threshold
}

// shortQueryGateRuneLimit 视为"极短查询"的字符数上限（rune）。
// shortQueryGateRatio 极短查询的阈值缩放比例：2~4 字查询（如"质保"）语义向量
// 区分度低，Top1 分数天然偏低，按 0.6 固定阈值会系统性误杀
// （日志实证 2 次 relevance gate tripped）。0.78 × 0.6 ≈ 0.47。
const (
	shortQueryGateRuneLimit = 4
	shortQueryGateRatio     = 0.78
)

// effectiveRelevanceGate 返回本次查询实际生效的熔断阈值（插件侧 rag.relevanceGateScore 同口径）。
func effectiveRelevanceGate(threshold float64, query string) float64 {
	if threshold <= 0 {
		threshold = model.DefaultRelevanceGateScore
	}
	if utf8.RuneCountInString(strings.TrimSpace(query)) <= shortQueryGateRuneLimit {
		return threshold * shortQueryGateRatio
	}
	return threshold
}

// belowCitationFloor P3 引用下限判定：仅拦截 0 < score < ragCitationMinScore 的向量召回；
// score==0（关键词命中无向量分）与 score>=下限 的条目放行。
func belowCitationFloor(score float64) bool {
	return score > 0 && score < ragCitationMinScore
}

// keepRelevantHit 判断单条检索命中是否应进入上下文。
//   - score >= relevanceDirectScore：保留；
//   - score < 地板阈值：丢弃；
//   - 两者之间：路径或展示标题需包含查询关键词，否则丢弃；
//   - 路径与标题都为空时无法判定，保留（避免误杀旧索引分块）。
func keepRelevantHit(score float64, filePath, docTitle, query string) bool {
	if score >= relevanceDirectScore {
		return true
	}
	if score < relevanceFloorScore {
		return false
	}
	if strings.TrimSpace(filePath) == "" && strings.TrimSpace(docTitle) == "" {
		return true
	}
	keywords := relevanceKeywords(query)
	if len(keywords) == 0 {
		return false
	}
	haystack := strings.ToLower(strings.TrimSpace(filePath) + " " +
		strings.TrimSpace(docTitle) + " " + filepath.Base(strings.TrimSpace(filePath)))
	for _, kw := range keywords {
		if strings.Contains(haystack, kw) {
			return true
		}
	}
	return false
}

// relevanceKeywords 提取用于路径匹配的关键词（统一小写）。
// 英文/数字按分隔符切分；中文补 2-gram，避免整句无法命中文件名。
func relevanceKeywords(query string) []string {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return nil
	}

	seen := make(map[string]bool)
	var out []string
	add := func(word string) {
		word = strings.TrimSpace(word)
		if utf8.RuneCountInString(word) < minRelevanceKeywordRunes || seen[word] {
			return
		}
		seen[word] = true
		out = append(out, word)
	}

	for _, field := range strings.FieldsFunc(query, isQuerySeparator) {
		add(field)
	}

	runes := []rune(query)
	for i := 0; i+1 < len(runes); i++ {
		if !isCJK(runes[i]) || !isCJK(runes[i+1]) {
			continue
		}
		add(string(runes[i : i+2]))
	}
	return out
}

// isQuerySeparator 查询分词分隔符（中英文标点与空白）。
func isQuerySeparator(r rune) bool {
	switch r {
	case ' ', '\t', '\n', '\r', '，', '。', '、', '；', '：', '？', '！',
		',', '.', ';', ':', '?', '!', '(', ')', '（', '）', '[', ']', '【', '】':
		return true
	}
	return false
}

// isCJK 判断是否为 CJK 统一表意文字。
func isCJK(r rune) bool {
	return r >= 0x4E00 && r <= 0x9FFF
}
