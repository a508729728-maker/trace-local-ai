package service

// ai_read_chapter.go read_file 章节定位（长文档「第N章讲了啥」专用链路）。
//
// 问题现场（2026-11-07 部署机日志）：用户问「本地小说《超脑纪元》第10章讲了啥」，
// 检索切片只有 300 字窗口且语义不可用时召回错误文件，AI 拿碎片拼不出章节级答案；
// AI 自行推断「第3011行是章节标题的正则判断」——模型想按章节读整本书但没有工具。
//
// 结构识别三层递进（2026-11-07 v2：新增目录特征提取与滑动窗口，不替换原有正则）：
//   层2（原有保留）正则「第N章/Chapter N」：命中 ≥2 视为章节结构，语义最强，优先采用；
//   层1（新增）结构化大纲：办公文档抓格式自带的目录标签——
//       PDF 页级目录（每页首行+页码）、DOCX Heading 样式、PPTX 幻灯片标题，
//       条目锚定回正文偏移（标题 LastIndex，规避目录页先出现导致的错锚）；
//       注：PDF 真书签（Bookmark）需 pdfcpu 依赖，列为后续项；
//   层3（新增兜底）滑动窗口+重叠：无任何结构时按 6000 字窗口 + 800 字重叠确定性分段，
//       被切断的上下文在相邻窗口完整可见；chapter="list" 返回窗口地图，"N" 读第 N 窗口。
//
//   LLM 语义分段不进工具热路径：read_file 调用方本身就是大模型，拿到目录/窗口地图后
//   自行导航；工具内再调 LLM 会翻倍延迟与费用。其正确位置是索引期语义分块（切片库链路）。
//
// 对外接口（chapter 参数语义不变，模式自动识别）：
//   - chapter="list"           → 章节目录 / 大纲目录 / 页目录 / 窗口地图（按识别结果）
//   - chapter="10"/"第10章"/"第十章" → regex=第10章 / outline=条目10 / page=第10页 / window=窗口10
//   - 纯文本 .txt 支持 GBK 解码（老小说 txt 常见非 UTF-8 编码）
//
// 办公文档走 loadDocumentText（复用提取预算 + LRU 缓存 + 无文字层兜底）；
// 纯文本放开 read_file 的 500KB 常规上限（章节定位一次性操作，16MB 封顶）。

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"

	"github.com/a508729728-maker/trace-local-ai/internal/extract"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

const (
	// chapterReadMaxBytes 章节定位模式下纯文本整文读取上限（16MB）。
	chapterReadMaxBytes = 16 << 20
	// chapterBodyMaxRunes 单章正文返回上限（约 4000 汉字），超出截断并注明。
	chapterBodyMaxRunes = 12000
	// chapterListMaxEntries 目录列表最大条目数。
	chapterListMaxEntries = 300
	// chapterHeadingMaxRunes 标题行长度上限：超过视为正文段落误以「第N章」开头，不算标题。
	chapterHeadingMaxRunes = 60

	// chapterWindowRunes 滑动窗口大小（字）。
	chapterWindowRunes = 6000
	// chapterWindowOverlapRunes 相邻窗口重叠（字）：被切断的上下文在相邻窗口完整可见。
	chapterWindowOverlapRunes = 800
	// chapterWindowMinRunes 正文超过该字数才启用窗口模式（不足则视为短文档）。
	chapterWindowMinRunes = 9000
	// chapterWindowMaxWindows 窗口数量上限（超过说明文档超大，目录截断）。
	chapterWindowMaxWindows = 600
	// chapterOutlineCacheMax 大纲缓存条目数（LRU，按路径+大小+修改时间失效）。
	chapterOutlineCacheMax = 8
)

// chapterHeadingRe 匹配独立成行的章节标题：
//   - 「第N章 / 节 / 回 / 卷」（N 支持阿拉伯、全角、中文数字）
//   - 「Chapter N」
//
// 仅取行首（(?m)^），并要求标题行短小（运行期用 chapterHeadingMaxRunes 复核），
// 避免正文段落「第1章内容主要讲了……」这类长行误判。
var chapterHeadingRe = regexp.MustCompile(
	`(?m)^[\s　]*第[\s　]*([0-9０-９〇零一二三四五六七八九十百千万]+)[\s　]*[章节回卷][\s　]*[:：.、·\-—~～]?[\s　]*([^\n]*)|(?m)^[\s　]*[Cc]hapter[\s　]+([0-9]+)[\s　]*[:：.、·\-—~～]?[\s　]*([^\n]*)`)

// cnNumDigit 中文数字字符 → 数值。
var cnNumDigit = map[rune]int{
	'零': 0, '〇': 0, '一': 1, '二': 2, '两': 2, '三': 3, '四': 4,
	'五': 5, '六': 6, '七': 7, '八': 8, '九': 9,
}

// cnNumUnit 中文数字单位权重。
var cnNumUnit = map[rune]int{'十': 10, '百': 100, '千': 1000, '万': 10000}

// cnNumToInt 中文/阿拉伯/全角数字串 → int（"10"、"１０"、"十"、"一百零三"、"二十" 等）。
func cnNumToInt(s string) (int, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	// 阿拉伯/全角数字：先归一化再走 strconv
	allArabic := true
	var sb strings.Builder
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			sb.WriteRune(r)
		case r >= '０' && r <= '９':
			sb.WriteRune(r - 0xFEE0) // 全角 → 半角
		default:
			allArabic = false
		}
	}
	if allArabic {
		n, err := strconv.Atoi(sb.String())
		if err != nil {
			return 0, false
		}
		return n, true
	}
	// 中文数字：权重累加法（"十"开头按 1 处理 → 十=10；万为分段节点）
	total, cur := 0, 0
	for _, r := range s {
		if d, ok := cnNumDigit[r]; ok {
			cur = cur*10 + d
			continue
		}
		u, ok := cnNumUnit[r]
		if !ok {
			return 0, false // 非数字字符
		}
		if r == '万' {
			total = (total + cur) * 10000
			cur = 0
			continue
		}
		if cur == 0 {
			cur = 1 // "十" = 1*10
		}
		total += cur * u
		cur = 0
	}
	total += cur
	if total <= 0 {
		return 0, false
	}
	return total, true
}

// parseChapterQuery 解析 chapter 参数：
//   - "list"/"目录" → list 模式（返回 -1, true）
//   - "10"/"第10章"/"第十章" → 章号
func parseChapterQuery(q string) (int, bool) {
	q = strings.TrimSpace(q)
	if q == "" {
		return 0, false
	}
	if q == "list" || q == "目录" || q == "章节目录" || strings.EqualFold(q, "list") {
		return -1, true
	}
	// 整串先按数字试（"10"、"第10章" 拆出的数字段）
	if n, ok := cnNumToInt(q); ok {
		return n, true
	}
	// 去掉「第…章」外壳取中间数字串
	m := regexp.MustCompile(`第[\s　]*([0-9０-９〇零一二三四五六七八九十百千万]+)[\s　]*[章节回卷]`).FindStringSubmatch(q)
	if len(m) >= 2 {
		if n, ok := cnNumToInt(m[1]); ok {
			return n, true
		}
	}
	return 0, false
}

// chapterMark 章节标记：编号 + 标题在全文中的起始字节偏移。
// num 在 regex 模式下为章号；outline 模式下为目录序号。
type chapterMark struct {
	num   int
	start int
	title string
	level int // 大纲层级（regex 恒为 1）
}

// scanChapterMarks 扫描全文中的章节标题（过滤超长行误判 + 重复章号取首次出现）。
func scanChapterMarks(text string) []chapterMark {
	type rawMark struct {
		num   int
		start int
		title string
	}
	var raws []rawMark
	for _, loc := range chapterHeadingRe.FindAllStringSubmatchIndex(text, -1) {
		start := loc[0]
		// 标题行长度复核：从行首到本行结束超过上限即视为正文，跳过
		lineEnd := strings.IndexByte(text[start:], '\n')
		if lineEnd < 0 {
			lineEnd = len(text) - start
		}
		title := strings.TrimSpace(text[start : start+lineEnd])
		if len([]rune(title)) > chapterHeadingMaxRunes {
			continue
		}
		// 组1：第N章（数字子串 idx=2）；组3：Chapter N（数字子串 idx=6）
		numStr := ""
		if loc[2] >= 0 {
			numStr = text[loc[2]:loc[3]]
		} else if loc[6] >= 0 {
			numStr = text[loc[6]:loc[7]]
		}
		n, ok := cnNumToInt(numStr)
		if !ok || n <= 0 {
			continue
		}
		raws = append(raws, rawMark{num: n, start: start, title: title})
	}
	// 同一章号取首次出现（卷一/卷二重复「第一章」时以先出现为准）
	seen := make(map[int]bool, len(raws))
	marks := make([]chapterMark, 0, len(raws))
	for _, m := range raws {
		if seen[m.num] {
			continue
		}
		seen[m.num] = true
		marks = append(marks, chapterMark{num: m.num, start: m.start, title: m.title, level: 1})
	}
	return marks
}

// extractMarkText 按标记定位正文（标题起、下一标记止）。
func extractMarkText(text string, marks []chapterMark, num int) (string, int, bool) {
	for i, m := range marks {
		if m.num != num {
			continue
		}
		end := len(text)
		if i+1 < len(marks) {
			end = marks[i+1].start
		}
		if end <= m.start {
			end = len(text)
		}
		return strings.TrimSpace(text[m.start:end]), len(marks), true
	}
	return "", len(marks), false
}

// listMarkHeadings 渲染标记目录（outline 条目按层级缩进），超上限截断注明。
func listMarkHeadings(marks []chapterMark, maxEntries int) string {
	var sb strings.Builder
	truncated := false
	for i, m := range marks {
		if i >= maxEntries {
			truncated = true
			break
		}
		indent := ""
		if m.level > 1 {
			indent = strings.Repeat("  ", m.level-1)
		}
		title := m.title
		if title == "" {
			title = "(未命名)"
		}
		fmt.Fprintf(&sb, "%s%d. %s\n", indent, m.num, title)
	}
	if truncated {
		sb.WriteString(fmt.Sprintf("…（超过 %d 条已截断，共 %d 项）\n", maxEntries, len(marks)))
	}
	return sb.String()
}

// extractChapterText 定位指定章号的正文（标题行起、下一章标题止）。
// 返回 (正文, 总章数, 是否找到)。保留原签名供既有测试与调用方使用。
func extractChapterText(text string, chapterNum int) (string, int, bool) {
	return extractMarkText(text, scanChapterMarks(text), chapterNum)
}

// listChapterHeadings 输出章节目录（"1. 第1章 她醒了" 逐行）。保留原签名供既有测试使用。
func listChapterHeadings(text string, maxEntries int) string {
	marks := scanChapterMarks(text)
	if len(marks) == 0 {
		return ""
	}
	return listMarkHeadings(marks, maxEntries)
}

// ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
// 层1：结构化大纲（目录特征提取）——PDF 页目录 / DOCX Heading / PPTX 幻灯片
// ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━

// outlineCacheEntry 大纲缓存条目（路径 + 大小 + 修改时间失效）。
type outlineCacheEntry struct {
	entries []extract.OutlineEntry
	size    int64
	mtime   int64
}

var (
	outlineCacheMu    sync.Mutex
	outlineCacheOrder []string
	outlineCacheMap   = map[string]outlineCacheEntry{}
)

// cachedOutline 提取文档大纲（带 LRU 缓存）：页模式下 chapter="N" 每次都会重建索引，
// 不缓存会让每次读页都重扫全 PDF（最坏 15s）。
func cachedOutline(ctx context.Context, abs string, info os.FileInfo, onStatus func(string)) []extract.OutlineEntry {
	key := abs
	size, mtime := info.Size(), info.ModTime().UnixNano()
	outlineCacheMu.Lock()
	if e, ok := outlineCacheMap[key]; ok && e.size == size && e.mtime == mtime {
		outlineCacheMu.Unlock()
		return e.entries
	}
	outlineCacheMu.Unlock()

	if onStatus != nil {
		onStatus("提取文档大纲目录…")
	}
	entries, err := extract.ExtractOutline(ctx, abs, filepath.Ext(abs))

	outlineCacheMu.Lock()
	if err == nil && len(entries) > 0 {
		if _, exists := outlineCacheMap[key]; !exists {
			outlineCacheOrder = append(outlineCacheOrder, key)
			if len(outlineCacheOrder) > chapterOutlineCacheMax {
				oldest := outlineCacheOrder[0]
				outlineCacheOrder = outlineCacheOrder[1:]
				delete(outlineCacheMap, oldest)
			}
		}
		outlineCacheMap[key] = outlineCacheEntry{entries: entries, size: size, mtime: mtime}
	}
	outlineCacheMu.Unlock()

	if err != nil {
		return nil
	}
	return entries
}

// outlineToMarks 把大纲条目锚定到提取正文的字节偏移。
// 锚定策略：文档自带目录页（TOC）先于正文出现 → 取标题最后一次出现（LastIndex）；
// 同名标题导致锚点回退时，回退为「上一个锚点之后首次出现」，保证锚点单调递增。
func outlineToMarks(text string, entries []extract.OutlineEntry) []chapterMark {
	marks := make([]chapterMark, 0, len(entries))
	prevEnd := 0 // 上一锚点标题结束位置（防同名标题锚到同一处）
	for _, e := range entries {
		title := strings.TrimSpace(e.Title)
		if len([]rune(title)) < 2 {
			continue
		}
		idx := strings.LastIndex(text, title)
		if idx >= 0 && idx < prevEnd {
			// 同名标题冲突：改在上一个锚点之后找首次出现
			if j := strings.Index(text[prevEnd:], title); j >= 0 {
				idx = prevEnd + j
			} else {
				idx = -1
			}
		}
		if idx < 0 {
			continue
		}
		prevEnd = idx + len(title)
		marks = append(marks, chapterMark{num: len(marks) + 1, start: idx, title: title, level: e.Level})
	}
	return marks
}

// ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
// 层3：滑动窗口 + 重叠（无任何结构时的确定性兜底）
// ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━

// windowSpan 一个滑动窗口：字节偏移 [start,end) + 起始 rune 序号（渲染「第 N 字」用）。
type windowSpan struct {
	num        int
	start      int
	end        int
	startRunes int
	title      string
}

// advanceRunes 从字节偏移 start 起跳过 n 个 rune，返回新字节偏移（rune 边界安全）。
func advanceRunes(text string, start, n int) int {
	i := start
	for cnt := 0; i < len(text) && cnt < n; cnt++ {
		_, sz := utf8.DecodeRuneInString(text[i:])
		i += sz
	}
	return i
}

// windowIndex 滑动窗口分段：窗口 6000 字 + 相邻重叠 800 字。
// 返回 ok=false 表示文本过短无需窗口（短文档直接读全文）。
func windowIndex(text string) ([]windowSpan, bool) {
	runes := utf8.RuneCountInString(text)
	if runes <= chapterWindowMinRunes {
		return nil, false
	}
	step := chapterWindowRunes - chapterWindowOverlapRunes
	wins := make([]windowSpan, 0, runes/step+1)
	start, startRunes := 0, 0
	for start < len(text) && len(wins) < chapterWindowMaxWindows {
		end := advanceRunes(text, start, chapterWindowRunes)
		wins = append(wins, windowSpan{
			num:        len(wins) + 1,
			start:      start,
			end:        end,
			startRunes: startRunes,
			title:      firstMeaningfulLineIn(text[start:end], 40),
		})
		if end >= len(text) {
			break
		}
		start = advanceRunes(text, start, step)
		startRunes += step
	}
	if len(wins) == 0 {
		return nil, false
	}
	return wins, true
}

// firstMeaningfulLineIn 取文本首个非空非纯数字行（窗口标题用），超长截断。
func firstMeaningfulLineIn(s string, capRunes int) string {
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		digitsOnly := true
		for _, r := range t {
			if r < '0' || r > '9' {
				digitsOnly = false
				break
			}
		}
		if digitsOnly {
			continue
		}
		r := []rune(t)
		if len(r) > capRunes {
			return string(r[:capRunes]) + "…"
		}
		return t
	}
	return "(空白窗口)"
}

// ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
// 统一索引：三层递进的识别结果
// ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━

// chapterIndex 章节/结构识别结果（mode 决定 list 与数字 chapter 的解释方式）。
type chapterIndex struct {
	mode  string // "regex" 章节正则 / "outline" 大纲条目 / "page" PDF 页目录 / "window" 滑动窗口 / "short" 短文档
	marks []chapterMark
	pages []extract.OutlineEntry // page 模式
	wins  []windowSpan           // window 模式
}

// buildChapterIndex 三层递进识别文档结构：
// 正则章节（≥2）→ 结构化大纲（PDF 页目录 / DOCX/PPTX 标题锚定 ≥2）→ 滑动窗口 / 短文档。
func buildChapterIndex(ctx context.Context, abs, ext, text string, info os.FileInfo, onStatus func(string)) chapterIndex {
	// 层2（优先）：正则「第N章」语义最强，正文自带章节标题时直接可用
	if marks := scanChapterMarks(text); len(marks) >= 2 {
		return chapterIndex{mode: "regex", marks: marks}
	}
	// 层1：结构化大纲（仅办公文档；PDF=页目录，DOCX/PPTX=标题结构锚定回正文）
	if extract.IsOfficeDocExt(ext) {
		if entries := cachedOutline(ctx, abs, info, onStatus); len(entries) >= 2 {
			if strings.EqualFold(ext, ".pdf") {
				return chapterIndex{mode: "page", pages: entries}
			}
			if marks := outlineToMarks(text, entries); len(marks) >= 2 {
				return chapterIndex{mode: "outline", marks: marks}
			}
		}
	}
	// 层3：滑动窗口兜底（正文足够长才启用）
	if wins, ok := windowIndex(text); ok {
		return chapterIndex{mode: "window", wins: wins}
	}
	return chapterIndex{mode: "short"}
}

// renderChapterList 按 mode 渲染目录（regex/outline 共用标记渲染；
// window 模式需原文计算窗口 rune 范围）。
func renderChapterList(idx chapterIndex, text string, maxEntries int) string {
	switch idx.mode {
	case "regex", "outline":
		return listMarkHeadings(idx.marks, maxEntries)
	case "page":
		var sb strings.Builder
		truncated := false
		for i, e := range idx.pages {
			if i >= maxEntries {
				truncated = true
				break
			}
			fmt.Fprintf(&sb, "p%d: %s\n", e.Page, e.Title)
		}
		if truncated {
			sb.WriteString(fmt.Sprintf("…（超过 %d 条已截断，共 %d 页）\n", maxEntries, len(idx.pages)))
		}
		sb.WriteString("（chapter 参数直接传页码，如 \"12\" 即读取第 12 页全文）")
		return sb.String()
	case "window":
		var sb strings.Builder
		truncated := false
		for i, w := range idx.wins {
			if i >= maxEntries {
				truncated = true
				break
			}
			endRunes := w.startRunes + utf8.RuneCountInString(text[w.start:w.end])
			fmt.Fprintf(&sb, "%d. 窗口（第 %d-%d 字）：%s\n", w.num, w.startRunes+1, endRunes, w.title)
		}
		if truncated {
			sb.WriteString(fmt.Sprintf("…（超过 %d 条已截断，共 %d 个窗口）\n", maxEntries, len(idx.wins)))
		}
		sb.WriteString("（chapter 参数传窗口号，如 \"3\" 即读取第 3 个窗口全文）")
		return sb.String()
	}
	return ""
}

// truncateChapterBody 单章/单页/窗口正文上限截断。
func truncateChapterBody(body string) string {
	runes := []rune(body)
	if len(runes) > chapterBodyMaxRunes {
		return string(runes[:chapterBodyMaxRunes]) + fmt.Sprintf("\n...(超过 %d 字，已截断；如需后续内容可分次读取或指定更小范围)", chapterBodyMaxRunes)
	}
	return body
}

// readFullTextForChapter 纯文本整文读取（章节定位专用）：16MB 上限 + GBK 兜底解码。
func readFullTextForChapter(path string, info os.FileInfo) (string, error) {
	if info.Size() > chapterReadMaxBytes {
		return "", fmt.Errorf("文件过大 (%d bytes)，无法整文读取做章节定位", info.Size())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if !utf8.Valid(data) {
		// 老小说 txt 常见 GBK/GB18030 编码；解码失败保持原样交由上层判空
		if dec, derr := simplifiedchinese.GBK.NewDecoder().Bytes(data); derr == nil {
			data = dec
		}
	}
	return string(data), nil
}

// readDocumentWithChapter read_file 的文档/章节定位分支。
// chapter 为空 → 开头摘录（沿用大文档兜底口径）；"list" → 目录；数字 → 单章/单页/单窗口全文。
// 返回串已带 [来源N] 标注（与常规 read_file 同口径，编号接入本轮全局分配）。
func (s *AIService) readDocumentWithChapter(ctx context.Context, abs, chapter string, onStatus func(string)) string {
	info, err := os.Stat(abs)
	if err != nil {
		return fmt.Sprintf("读取文件失败: %v", err)
	}
	ext := filepath.Ext(abs)
	var text string
	if extract.IsOfficeDocExt(ext) {
		text, err = loadDocumentText(ctx, abs, info, onStatus)
	} else {
		text, err = readFullTextForChapter(abs, info)
	}
	if err != nil {
		if errors.Is(err, errNoTextLayer) {
			return noTextLayerHint
		}
		s.auditToolFileOp("read_file", abs, err.Error(), "error")
		return fmt.Sprintf("读取文件失败: %v", err)
	}
	text = strings.TrimSpace(text)
	if text == "" || strings.HasPrefix(text, "[二进制文件") {
		return "读取文件失败: 无法提取到正文文本"
	}
	mapping := s.submitTurnRefs(ctx, []model.Reference{{SourceFile: abs}}, 0)
	prefix := fmt.Sprintf("[来源%d] 文件 %s", mapping[0], abs)

	idx := buildChapterIndex(ctx, abs, ext, text, info, onStatus)

	q := strings.TrimSpace(chapter)
	// 无章节参数 → 开头摘录（与大文档兜底口径一致：1500 字）
	if q == "" {
		runes := []rune(text)
		if len(runes) > 1500 {
			return prefix + " 的内容（已截取开头部分，可用 chapter=\"list\" 查看章节目录/大纲/页目录/窗口地图，或 chapter=\"N\" 读取指定部分）：\n" + string(runes[:1500]) + "\n...(内容较长，已截断)"
		}
		return prefix + " 的内容：\n" + text
	}
	num, ok := parseChapterQuery(q)
	if !ok {
		return fmt.Sprintf("%s：无法从 %q 解析章节号。可传 \"list\" 获取目录，或传 \"N\"（如 10）读取指定章节/页/窗口", prefix, q)
	}
	if num == -1 {
		if idx.mode == "short" {
			return fmt.Sprintf("%s：全文共 %d 字，未识别到章节标题或结构化大纲，文档较短可直接读取全文。", prefix, utf8.RuneCountInString(text))
		}
		list := renderChapterList(idx, text, chapterListMaxEntries)
		return prefix + " 的章节目录：\n" + strings.TrimRight(list, "\n")
	}

	switch idx.mode {
	case "regex", "outline":
		body, total, found := extractMarkText(text, idx.marks, num)
		if !found {
			if idx.mode == "regex" && total > 0 {
				return fmt.Sprintf("%s：未找到第 %d 章（识别到共 %d 章）。可用 chapter=\"list\" 查看章节目录核对章号。", prefix, num, total)
			}
			if idx.mode == "outline" {
				return fmt.Sprintf("%s：未找到大纲条目 %d（大纲共 %d 项）。可用 chapter=\"list\" 查看目录核对编号。", prefix, num, total)
			}
			return prefix + "：未识别到「第N章」格式的章节标题。"
		}
		body = truncateChapterBody(body)
		noun := fmt.Sprintf("第 %d 章", num)
		if idx.mode == "outline" {
			noun = fmt.Sprintf("大纲条目 %d", num)
		}
		return fmt.Sprintf("%s %s全文（目录共 %d 项）：\n%s", prefix, noun, total, body)
	case "page":
		return s.readPDFPageForChapter(abs, num, prefix)
	case "window":
		return readWindowForChapter(text, idx.wins, num, prefix)
	}
	return prefix + "：未识别到章节结构。"
}

// readPDFPageForChapter 页目录模式下按页码读取 PDF 单页全文。
func (s *AIService) readPDFPageForChapter(abs string, num int, prefix string) string {
	if num <= 0 {
		return fmt.Sprintf("%s：页码必须为正整数（可用 chapter=\"list\" 查看页目录）。", prefix)
	}
	chunks, _, err := extract.ExtractPDFPages(abs, num, num, materialExtractBudget)
	if err != nil {
		s.auditToolFileOp("read_file", abs, err.Error(), "error")
		return fmt.Sprintf("%s：读取第 %d 页失败：%v。可用 chapter=\"list\" 查看页目录核对页码。", prefix, num, err)
	}
	parts := make([]string, 0, len(chunks))
	for _, c := range chunks {
		if t := strings.TrimSpace(c.Text); t != "" {
			parts = append(parts, t)
		}
	}
	body := strings.Join(parts, "\n")
	if body == "" {
		return fmt.Sprintf("%s：第 %d 页无可提取文本（可能是扫描页/空白页）。", prefix, num)
	}
	body = truncateChapterBody(body)
	return fmt.Sprintf("%s 第 %d 页全文：\n%s", prefix, num, body)
}

// readWindowForChapter 窗口模式下按窗口号读取（含与前窗口 800 字重叠，上下文不断裂）。
func readWindowForChapter(text string, wins []windowSpan, num int, prefix string) string {
	if num < 1 || num > len(wins) {
		return fmt.Sprintf("%s：未找到窗口 %d（共 %d 个窗口）。可用 chapter=\"list\" 查看窗口地图。", prefix, num, len(wins))
	}
	w := wins[num-1]
	span := text[w.start:w.end]
	body := truncateChapterBody(strings.TrimSpace(span))
	return fmt.Sprintf("%s 窗口 %d 全文（约第 %d-%d 字）：\n%s",
		prefix, w.num, w.startRunes+1, w.startRunes+utf8.RuneCountInString(span), body)
}
