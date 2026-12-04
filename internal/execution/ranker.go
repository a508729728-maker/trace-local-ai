// Package execution 执行系统
// 负责文件搜索、排序、重排、索引调度等核心执行逻辑。
// 从 SearchService 中提取，使搜索编排（Service）与搜索算法（Execution）分离。
package execution

import (
	"encoding/json"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// ====== 文件扩展名优先级权重 ======

// PriorityExtensions 文件扩展名优先级权重映射
// 高权重（1.0+）的文档/媒体类文件优先展示，低权重（<1.0）的临时/系统文件降级
var PriorityExtensions = map[string]float64{
	".doc":   1.5,
	".docx":  1.5,
	".pdf":   1.5,
	".xls":   1.4,
	".xlsx":  1.4,
	".ppt":   1.3,
	".pptx":  1.3,
	".txt":   1.2,
	".md":    1.2,
	".csv":   1.2,
	".json":  1.0,
	".xml":   1.0,
	".html":  1.0,
	".htm":   1.0,
	".jpg":   0.9,
	".jpeg":  0.9,
	".png":   0.9,
	".gif":   0.8,
	".bmp":   0.8,
	".svg":   0.9,
	".mp4":   0.8,
	".avi":   0.8,
	".mkv":   0.8,
	".mp3":   0.8,
	".wav":   0.8,
	".flac":  0.8,
	".zip":   0.7,
	".rar":   0.7,
	".7z":    0.7,
	".tar":   0.7,
	".gz":    0.7,
	".exe":   0.5,
	".dll":   0.5,
	".sys":   0.3,
	".msi":   0.5,
	".iso":   0.6,
	".tmp":   0.1,
	".temp":  0.1,
	".log":   0.15,
	".bak":   0.1,
	".cache": 0.1,
	".part":  0.1,
}

// CachePathKeywords 缓存/系统路径关键词（匹配到则降权 85%）
var CachePathKeywords = []string{
	`\cache`, `\temp`, `\tmp`, `\appdata`, `\programdata`,
	`\windows`, `\prefetch`, `\cookies`, `\history`, `\recent`,
	`thumbcache`, `iconcache`,
	`\.gradle`, `\.npm`, `\.nuget`, `\.cargo`,
	`\node_modules`, `\.git`, `__pycache__`, `\.venv`, `venv`,
	`\.m2`, `\obj\`, `\bin\debug`, `\bin\release`,
}

// UserPathKeywords 用户常用目录关键词（匹配到则加权 50%）
var UserPathKeywords = []string{
	`\desktop`, `\documents`, `\downloads`,
	`\pictures`, `\videos`, `\music`,
	`\onedrive`, `\dropbox`,
}

// ====== 文件名档位（P1 排序：档位前置） ======

// filenameTierSeparators 文件名归一化时剔除的分隔符。
// 只剔除"无词义"的连接符；`+` `#` 等必须保留——否则 C++ / C# 会被归一化成 "c"，
// 与任何含 c 的文件名互相误命中。
var filenameTierSeparators = map[rune]bool{
	'-': true, '_': true, '.': true, '·': true, '—': true, '–': true, '\u3000': true,
}

// normalizeFilenameForMatch 归一化用于文件名匹配的字符串：小写 + 去分隔符与空白。
func normalizeFilenameForMatch(s string) string {
	var sb strings.Builder
	sb.Grow(len(s))
	for _, r := range strings.ToLower(s) {
		if unicode.IsSpace(r) || filenameTierSeparators[r] {
			continue
		}
		sb.WriteRune(r)
	}
	return sb.String()
}

// filenameQueryTokens 查询分词：按空白与分隔符切分后逐个归一化。
func filenameQueryTokens(query string) []string {
	fields := strings.FieldsFunc(query, func(r rune) bool {
		return unicode.IsSpace(r) || filenameTierSeparators[r]
	})
	tokens := make([]string, 0, len(fields))
	for _, f := range fields {
		if t := normalizeFilenameForMatch(f); t != "" {
			tokens = append(tokens, t)
		}
	}
	return tokens
}

// FilenameTier 文件名命中档位（唯一来源，关键词排序 / 混合融合共用）：
//
//	2 = 归一化 query 是归一化 basename 的子串，或全部 query token 命中 basename
//	1 = 任一 token 命中 basename
//	0 = 未命中
//
// 例：01-架构设计方案.md 的 basename 归一化为 "01架构设计方案"；
// query="架构设计" → 2（子串命中）；query="架构 支付" → 1（仅一个 token 命中）。
func FilenameTier(query, path string) int {
	q := strings.TrimSpace(query)
	if q == "" || path == "" {
		return 0
	}
	baseName := filepath.Base(path)
	// 用户可能输入带扩展名的完整文件名（如 "01-架构设计方案.md"）：扩展名与目标文件
	// 一致时先剥离，否则归一化后多出的 "md" 会破坏子串匹配。
	if ext := filepath.Ext(baseName); ext != "" && len(q) > len(ext) && strings.EqualFold(q[len(q)-len(ext):], ext) {
		q = q[:len(q)-len(ext)]
	}
	// basename 去扩展名后再归一化：扩展名的 "." 属于分隔符，直接归一化会残留 "md"
	base := normalizeFilenameForMatch(strings.TrimSuffix(baseName, filepath.Ext(baseName)))
	if base == "" {
		return 0
	}
	if nq := normalizeFilenameForMatch(q); nq != "" && strings.Contains(base, nq) {
		return 2
	}
	tokens := filenameQueryTokens(q)
	if len(tokens) == 0 {
		return 0
	}
	hits := 0
	for _, tok := range tokens {
		if strings.Contains(base, tok) {
			hits++
		}
	}
	switch {
	case hits == 0:
		return 0
	case hits == len(tokens):
		return 2
	default:
		return 1
	}
}

// SortByFilenameTier 档位前置稳定排序：只把文件名档位高的文件前移，档位内保持输入顺序。
// 用于融合（RRF / 加权）之后的收尾——融合分序即"原分数"，档位只做前置，不改写分数。
func SortByFilenameTier(files []model.FileInfo, query string) {
	if len(files) < 2 || query == "" {
		return
	}
	tiers := make([]int, len(files))
	for i := range files {
		tiers[i] = FilenameTier(query, files[i].Path)
	}
	order := make([]int, len(files))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return tiers[order[a]] > tiers[order[b]] })
	sorted := make([]model.FileInfo, len(files))
	for i, idx := range order {
		sorted[i] = files[idx]
	}
	copy(files, sorted)
}

// ====== Ranker 排序器 ======

// Ranker 搜索结果排序器
// 提供多因子加权排序：名称匹配度、扩展名优先级、路径相关性、时效性
type Ranker struct {
	logger *utils.Logger
}

// NewRanker 创建排序器实例
func NewRanker(logger *utils.Logger) *Ranker {
	return &Ranker{logger: logger}
}

// CalcFileWeight 计算单个文件的搜索相关度权重
// 权重因子（从高到低）：
//   1. 文件名完全匹配 query → ×3.0
//   2. 文件名前缀匹配 query → ×1.5
//   3. 文件名 == query → ×2.0
//   4. 扩展名优先级 → ×0.1~×1.5
//   5. 用户常用路径 → ×1.5 / 缓存路径 → ×0.15
//   6. 路径深度（浅层 ×1.3, 深层 ×0.7）
//   7. 文件时效性（7 天内 ×1.3, 1 年以上 ×0.8）
func (r *Ranker) CalcFileWeight(query string, file model.FileInfo) float64 {
	weight := 1.0

	lowerName := strings.ToLower(file.Name)
	lowerQuery := strings.ToLower(query)
	lowerPath := strings.ToLower(file.Path)

	if query != "" {
		nameMatchPos := strings.Index(lowerName, lowerQuery)
		if nameMatchPos == 0 {
			weight *= 3.0
		} else if nameMatchPos > 0 {
			weight *= 1.5
		}

		if lowerName == lowerQuery {
			weight *= 2.0
		}

		pathMatchPos := strings.Index(lowerPath, lowerQuery)
		if pathMatchPos >= 0 && nameMatchPos < 0 {
			weight *= 0.7
		}

		queryLen := len(lowerQuery)
		nameLen := len(lowerName)
		if queryLen > 0 && nameLen > 0 {
			ratio := float64(queryLen) / float64(nameLen)
			if ratio > 0.8 {
				weight *= 1.3
			}
		}
	}

	if ext, ok := PriorityExtensions[strings.ToLower(file.Extension)]; ok {
		weight *= ext
	}

	for _, kw := range CachePathKeywords {
		if strings.Contains(lowerPath, kw) {
			weight *= 0.15
			break
		}
	}

	for _, kw := range UserPathKeywords {
		if strings.Contains(lowerPath, kw) {
			weight *= 1.5
			break
		}
	}

	pathDepth := strings.Count(file.Path, "\\") + strings.Count(file.Path, "/")
	if pathDepth <= 3 {
		weight *= 1.3
	} else if pathDepth > 8 {
		weight *= 0.7
	}

	now := time.Now().UnixMilli()
	ageDays := float64(now-file.ModifiedTime) / float64(86400000)
	if ageDays < 0 {
		ageDays = 0
	}
	if ageDays < 7 {
		weight *= 1.3
	} else if ageDays < 30 {
		weight *= 1.1
	} else if ageDays > 365 {
		weight *= 0.8
	}

	return weight
}

// SortByWeight 按「文件名档位 → 权重」降序排序文件列表（稳定排序，完全并列时按路径字典序）。
// 档位前置（P1）：文件名全命中/部分命中的文件永远先于未命中者，权重只在档位内决胜负——
// 避免高相似度正文碎片靠扩展名/时效因子反超文件名命中的文件。
func (r *Ranker) SortByWeight(files []model.FileInfo, query string) {
	type weighted struct {
		file   model.FileInfo
		weight float64
		tier   int
	}
	weightedFiles := make([]weighted, len(files))
	for i, f := range files {
		weightedFiles[i] = weighted{file: f, weight: r.CalcFileWeight(query, f), tier: FilenameTier(query, f.Path)}
	}
	sort.SliceStable(weightedFiles, func(i, j int) bool {
		if weightedFiles[i].tier != weightedFiles[j].tier {
			return weightedFiles[i].tier > weightedFiles[j].tier
		}
		if weightedFiles[i].weight != weightedFiles[j].weight {
			return weightedFiles[i].weight > weightedFiles[j].weight
		}
		return weightedFiles[i].file.Path < weightedFiles[j].file.Path
	})
	for i, wf := range weightedFiles {
		files[i] = wf.file
	}
}

// RerankResults 使用 Reranker 插件对搜索结果重排序
// Reranker 不可用时原样返回，不影响搜索流程
// 仅对 Top 20 结果重排序，避免开销过大
func (r *Ranker) RerankResults(query string, files []model.FileInfo, pm *plugin.Manager) []model.FileInfo {
	if pm == nil || len(files) <= 1 {
		return files
	}

	// P3-1：走 Manager 薄转发（HasHooks，nil 安全），不直连 hookManager
	if !pm.HasHooks(plugin.HookRerankRerank) {
		return files
	}

	// 最多对 Top 20 结果重排序
	maxRerank := 20
	if len(files) < maxRerank {
		maxRerank = len(files)
	}

	documents := make([]string, maxRerank)
	for i := 0; i < maxRerank; i++ {
		documents[i] = files[i].Name
	}

	params, _ := json.Marshal(map[string]interface{}{
		"query":     query,
		"documents": documents,
		"top_n":     maxRerank,
	})

	result := pm.TriggerHook(plugin.HookRerankRerank, params)
	if result == nil {
		return files
	}

	var resp struct {
		Results []struct {
			Index          int     `json:"index"`
			RelevanceScore float64 `json:"relevance_score"`
		} `json:"results"`
	}
	if err := json.Unmarshal(result, &resp); err != nil || len(resp.Results) == 0 {
		return files
	}

	// 按 Reranker 返回的顺序重排 Top 部分
	reranked := make([]model.FileInfo, 0, len(files))
	rerankedSet := make(map[int]bool)
	for _, rr := range resp.Results {
		if rr.Index >= 0 && rr.Index < maxRerank {
			reranked = append(reranked, files[rr.Index])
			rerankedSet[rr.Index] = true
		}
	}
	// 保留未被 Reranker 处理的剩余结果
	for i := maxRerank; i < len(files); i++ {
		reranked = append(reranked, files[i])
	}

	if r.logger != nil {
		r.logger.Infof("[Execution] Reranker reordered %d/%d results for query=%q", maxRerank, len(files), query)
	}
	return reranked
}
