package archassist

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// P0 检索策略（方案 §3.5 / §13 Checklist 第 1 项核实结论）：
// 主程序 FTS5 索引（internal/search/fts.go）的 files_fts 表仅覆盖文件名/路径/扩展名，
// 不索引文档内容，且是否覆盖工作区 docs/ 取决于用户索引配置——因此 P0 内容检索
// 直接以「白名单目录遍历 + 关键词匹配」为主策略（数百文件遍历，性能无虞）。
// P1 接入 vector 插件 RAG 语义召回后与关键词结果去重合并。

// kwEntry 关键词 → 优先目录映射（命中目录下的文件获得加分，而非独占过滤，
// 保证映射未命中时仍允许空结果进入 pending_confirm，禁止放宽白名单）
type kwEntry struct {
	keyword string
	dirs    []string // 相对 docsRoot 的目录前缀（"docs/" 已含在 sourceID 中）
}

// keywordTable 关键词→目录映射表（方案 §3.5，按真实目录分工核实）
var keywordTable = []kwEntry{
	{"插件", []string{"docs/知识库/插件系统/", "docs/知识库/插件服务/", "docs/01-架构设计/"}},
	{"隔离", []string{"docs/知识库/插件系统/"}},
	{"舱壁", []string{"docs/知识库/插件系统/"}},
	{"熔断", []string{"docs/知识库/插件系统/", "docs/知识库/智能工坊/"}},
	{"性能", []string{"docs/知识库/搜索服务/", "docs/知识库/索引服务/"}},
	{"索引", []string{"docs/知识库/索引服务/", "docs/知识库/搜索服务/"}},
	{"搜索", []string{"docs/知识库/搜索服务/"}},
	{"向量", []string{"docs/知识库/向量插件/", "docs/知识库/向量服务/"}},
	{"RAG", []string{"docs/知识库/RAG知识库/"}},
	{"架构", []string{"docs/01-架构设计/"}},
	{"重构", []string{"docs/01-架构设计/", "docs/技术规范/"}},
	{"审计", []string{"docs/技术规范/", "docs/知识库/代码审计/"}},
	{"痛点", []string{"docs/技术规范/"}},
	{"修复", []string{"docs/技术规范/", "docs/知识库/"}},
	{"规范", []string{"docs/04-技术规范/"}},
	{"错误码", []string{"docs/04-技术规范/"}},
	{"编码", []string{"docs/04-技术规范/"}},
	{"接口", []string{"docs/04-技术规范/"}},
	{"版本", []string{"repo:"}}, // repo 前缀表示仓库根固定文件（CHANGELOG/VERSION）
	{"发布", []string{"repo:"}},
	{"AI助手", []string{"docs/知识库/AI助手/"}},
	{"对话", []string{"docs/知识库/AI助手/"}},
	{"知识库", []string{"docs/知识库/RAG知识库/", "docs/知识库/插件服务/"}},
	{"数据库", []string{"docs/04-技术规范/", "docs/知识库/数据库/"}},
	{"打包", []string{"docs/技术规范/"}},
	{"前端", []string{"docs/知识库/前端/", "docs/04-技术规范/"}},
}

// archIntentKeywords 架构类问题判定关键词（需与项目信号同时命中才进入架构辅助场景）
var archIntentKeywords = []string{
	"架构", "重构", "演进", "选型", "方案", "设计", "约束", "技术栈",
	"评分卡", "取舍", "迁移", "升级", "插件", "性能", "索引", "数据库",
}

// projectSignals 显式指向本项目/本机的信号词。
// 用于把「怎么设计架构」这类通用问题挡在架构辅助模式之外。
var projectSignals = []string{
	"本项目", "这个项目", "该项目", "我们项目", "我们的项目", "当前项目",
	"本软件", "该软件", "本系统", "我们系统", "本仓库", "这个仓库",
	"我们的", "hechugui", "合橱瑰",
}

// HasProjectSignal 判断查询是否显式指向本项目。
func HasProjectSignal(query string) bool {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return false
	}
	for _, signal := range projectSignals {
		if strings.Contains(q, signal) {
			return true
		}
	}
	return false
}

// IsArchKeyword 判断查询是否包含架构类关键词（不判断项目信号）。
func IsArchKeyword(query string) bool {
	if strings.TrimSpace(query) == "" {
		return false
	}
	for _, kw := range archIntentKeywords {
		if strings.Contains(query, kw) {
			return true
		}
	}
	return false
}

// IsArchQuery 判断用户消息是否为架构辅助场景。
// P2 收紧：必须同时命中架构关键词与项目信号；仅命中宽泛关键词
// （如「怎么设计架构」）不再进入本模式，避免通用问题被硬套项目资料。
func IsArchQuery(userMsg string) bool {
	return IsArchKeyword(userMsg) && HasProjectSignal(userMsg)
}

// SearchDocs 白名单遍历检索：对 query 抽取关键词，遍历白名单目录打分排序，
// 返回 TopK≤MaxTopK 篇摘录（预算硬上限见 Max* 常量）。
// roots 为空或目录不存在时返回空结果（调用方进入 pending_confirm，不报错）。
func SearchDocs(query, docsRoot, repoRoot string) []DocExcerpt {
	if docsRoot == "" && repoRoot == "" {
		return nil
	}
	kws := matchKeywords(query)
	if len(kws) == 0 {
		return nil
	}

	type candidate struct {
		path     string // 绝对路径
		sourceID string
		score    float64
		modTime  int64
	}
	var cands []candidate
	seen := make(map[string]bool)

	addCandidate := func(path, sourceID string) {
		if seen[sourceID] {
			return
		}
		seen[sourceID] = true
		info, err := os.Stat(path)
		if err != nil || info.IsDir() {
			return
		}
		score := 0.0
		name := filepath.Base(path)
		relID := sourceID // 用于目录映射加分
		for _, kw := range kws {
			if strings.Contains(strings.ToLower(name), strings.ToLower(kw.keyword)) {
				score += 3
			}
			for _, dir := range kw.dirs {
				if dir == "repo:" && strings.HasPrefix(relID, "repo:") {
					score += 1
					break
				}
				if strings.HasPrefix(relID, "doc:") && strings.Contains(relID, dir) {
					score += 1.5
					break
				}
			}
		}
		if score <= 0 {
			return // 与 query 无关键词关联的文件不入候选
		}
		modTime := info.ModTime().Unix()
		// 「命中度+文件新旧」：90 天内的文件加轻微时效分
		if time.Now().Unix()-modTime < 90*86400 {
			score += 0.5
		}
		cands = append(cands, candidate{path: path, sourceID: sourceID, score: score, modTime: modTime})
	}

	// ① 仓库根固定文件（version_diff/constraint 数据源，文件不存在时静默跳过）
	if repoRoot != "" {
		for _, f := range repoFixedFiles {
			addCandidate(filepath.Join(repoRoot, f), "repo:"+f)
		}
	}

	// ② 白名单目录递归遍历（方案 §3.3：只读白名单，不接受对话动态指定目录。
	// §3.2 数据源多位于二级子目录，如 01-架构设计/系统架构/、知识库/插件系统/，
	// 故必须递归；sourceID 统一带 docs/ 前缀，如 doc:docs/知识库/插件系统/x.md）
	if docsRoot != "" {
		for _, dir := range whitelistDirs {
			absDir := filepath.Join(docsRoot, dir)
			_ = filepath.WalkDir(absDir, func(p string, d fs.DirEntry, err error) error {
				if err != nil {
					return nil // 单个文件/目录失败不阻断整体遍历
				}
				if d.IsDir() {
					if p != absDir && (strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules") {
						return fs.SkipDir
					}
					return nil
				}
				ext := strings.ToLower(filepath.Ext(d.Name()))
				if ext != ".md" && ext != ".txt" {
					return nil
				}
				rel, rerr := filepath.Rel(docsRoot, p)
				if rerr != nil {
					return nil
				}
				addCandidate(p, "doc:docs/"+filepath.ToSlash(rel))
				return nil
			})
		}
	}

	if len(cands) == 0 {
		return nil
	}

	// 内容命中打分 + 排序 + TopK 截断
	type scored struct {
		candidate
		content string
	}
	var scoredCands []scored
	for _, c := range cands {
		content, err := readHead(c.path, 64*1024)
		if err != nil {
			continue
		}
		s := c.score
		lower := strings.ToLower(content)
		for _, kw := range kws {
			if cnt := strings.Count(lower, strings.ToLower(kw.keyword)); cnt > 0 {
				if cnt > 5 {
					cnt = 5
				}
				s += float64(cnt)
			}
		}
		scoredCands = append(scoredCands, scored{c, content})
	}
	sort.Slice(scoredCands, func(i, j int) bool {
		if scoredCands[i].score != scoredCands[j].score {
			return scoredCands[i].score > scoredCands[j].score
		}
		return scoredCands[i].modTime > scoredCands[j].modTime
	})
	if len(scoredCands) > MaxTopK {
		scoredCands = scoredCands[:MaxTopK]
	}

	// 构建摘录并执行 token 预算（超限按「命中度+文件新旧」从尾部剔除）
	var excerpts []DocExcerpt
	totalTokens := 0
	for _, sc := range scoredCands {
		ex := buildExcerpt(sc.path, sc.sourceID, sc.content, kws)
		ex.Score = sc.score
		tk := EstimateTokens(ex.Content)
		if totalTokens+tk > MaxTotalTokens && len(excerpts) > 0 {
			continue
		}
		totalTokens += tk
		excerpts = append(excerpts, ex)
	}
	return excerpts
}

// repoFixedFiles 仓库根固定数据源（方案 §3.2：CHANGELOG/VERSION/go.mod/frontend/package.json）
var repoFixedFiles = []string{"CHANGELOG.md", "VERSION", "go.mod", "frontend/package.json"}

// whitelistDirs docs/ 白名单目录（方案 §3.2/§3.3，路径已核实）
var whitelistDirs = []string{
	"01-架构设计",
	"知识库",
	"04-技术规范",
	"技术规范",
}

// matchKeywords 从 query 中抽取命中关键词表的词条（中文无分词器，用词表反向匹配）
func matchKeywords(query string) []kwEntry {
	var hit []kwEntry
	for _, e := range keywordTable {
		if strings.Contains(query, e.keyword) {
			hit = append(hit, e)
		}
	}
	return hit
}

// readHead 读取文件前 limit 字节（UTF-8 安全截断：截到最后一个完整 rune）
func readHead(path string, limit int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	buf := make([]byte, limit)
	n, err := f.Read(buf)
	if err != nil && n == 0 {
		return "", err
	}
	data := buf[:n]
	// 去除 UTF-8 BOM
	if len(data) >= 3 && data[0] == 0xEF && data[1] == 0xBB && data[2] == 0xBF {
		data = data[3:]
	}
	// 回退到完整 rune 边界
	for len(data) > 0 && !validRuneBoundary(data, len(data)-1) {
		data = data[:len(data)-1]
	}
	return string(data), nil
}

func validRuneBoundary(data []byte, pos int) bool {
	// pos 处应为某 rune 的起始字节（非 10xxxxxx 续字节）
	b := data[pos]
	return b&0xC0 != 0x80
}

// buildExcerpt 构建单篇摘录：标题 + 首段 + 命中段，截断 ≤MaxFileChars
func buildExcerpt(path, sourceID, content string, kws []kwEntry) DocExcerpt {
	ex := DocExcerpt{
		SourceID: sourceID,
		Path:     path,
	}
	lines := strings.Split(content, "\n")
	var body []string
	inFence := false
	for _, ln := range lines {
		trimmed := strings.TrimSpace(ln)
		if strings.HasPrefix(trimmed, "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if ex.Title == "" && strings.HasPrefix(trimmed, "# ") {
			ex.Title = strings.TrimSpace(strings.TrimPrefix(trimmed, "# "))
		}
		body = append(body, ln)
	}
	// 剔除代码围栏后的正文，避免摘录中混入大段代码
	cleaned := strings.Join(body, "\n")

	var sb strings.Builder
	// 标题
	if ex.Title != "" {
		sb.WriteString(ex.Title)
		sb.WriteString("\n\n")
	}
	// 首段（首个非空段落）
	paras := splitParagraphs(cleaned)
	first := pickFirstParagraph(paras)
	if first != "" {
		sb.WriteString(first)
		sb.WriteString("\n\n")
	}
	// 命中段：包含关键词的段落（按顺序取，直到预算用尽）
	for _, p := range paras {
		if p == first {
			continue
		}
		if sb.Len() >= MaxFileChars {
			break
		}
		if paragraphHits(p, kws) {
			sb.WriteString(p)
			sb.WriteString("\n\n")
		}
	}
	ex.Content = truncateRunes(strings.TrimSpace(sb.String()), MaxFileChars)
	if info, err := os.Stat(path); err == nil {
		ex.ModTime = info.ModTime().Unix()
	}
	return ex
}

// splitParagraphs 按空行切分段落
func splitParagraphs(content string) []string {
	raw := strings.Split(content, "\n\n")
	var paras []string
	for _, p := range raw {
		p = strings.TrimSpace(p)
		if p != "" {
			paras = append(paras, p)
		}
	}
	return paras
}

func pickFirstParagraph(paras []string) string {
	for _, p := range paras {
		if strings.HasPrefix(p, "#") {
			continue // 跳过纯标题段
		}
		return truncateRunes(p, 300)
	}
	return ""
}

// paragraphHits 判断段落是否命中任一关键词
func paragraphHits(p string, kws []kwEntry) bool {
	lower := strings.ToLower(p)
	for _, kw := range kws {
		if strings.Contains(lower, strings.ToLower(kw.keyword)) {
			return true
		}
	}
	return false
}

// truncateRunes 按 rune 截断
func truncateRunes(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "…"
}

// ReferenceMaterialHeader 参考素材注入头（主程序与架构辅助模式共用同一口径）。
// 明确「素材」定位，避免模型把检索结果当任务、或向用户复述检索过程。
const ReferenceMaterialHeader = "【参考素材｜自行判断取舍，无关内容直接忽略；不要向用户描述检索过程】"

// FormatExcerptSection 将摘录渲染为提示词参考素材段（编号供正文引用定位）。
func FormatExcerptSection(excerpts []DocExcerpt) string {
	if len(excerpts) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString(ReferenceMaterialHeader + "\n")
	sb.WriteString(fmt.Sprintf("以下为本地文档摘录（共 %d 篇），编号 [n] 仅供引用定位，正文不必复述编号：\n\n", len(excerpts)))
	for i, ex := range excerpts {
		sb.WriteString(fmt.Sprintf("[%d] %s\n", i+1, ex.SourceID))
		sb.WriteString(ex.Content)
		sb.WriteString("\n\n")
	}
	return sb.String()
}
