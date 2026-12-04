package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/a508729728-maker/trace-local-ai/internal/extract"
	"github.com/a508729728-maker/trace-local-ai/internal/media"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/skills"
)

// ai_material.go 大文档素材提取（任务一）。
//
// 问题链路：search_files 命中大文件（如 28MB 小说 PDF）后，旧实现只把「路径 + 大小」交给模型，
// 模型再去调 read_file，而 read_file 有 500KB 上限，必然返回「文件过大」，最终答不出正文。
//
// 修复原则：检索命中即给「与查询相关的高分文本切片」，绝不把解析正文的活推给模型。
// 取正文顺序（P0 §3.5 起）：
//  0. 切片库命中（索引期写入或上次懒入库）：按文件内 BM25 直接取真切片，零解析；
//  1. 未建切片 → 办公文档（PDF/DOCX/...）走 extract 提取层（200MB 闸）；
//  2. 其它小文件 → readFileContent；
//  3. 超大纯文本 → 只读头部窗口；
//  4. 解析结果异步懒入库，下一次检索直接命中第 0 步。
//
// 提取结果按「路径 + 大小 + 修改时间」做有界 LRU 缓存，避免同一轮对话反复解析几十 MB 文档。

const (
	// materialSnippetRunes 单条素材片段的目标字数（与知识库 500 字分块口径对齐）。
	materialSnippetRunes = 500
	// materialSnippetLimit 单文件最多返回的片段数（断崖裁剪后通常只剩 1 条）。
	materialSnippetLimit = 3
	// materialExtractBudget 单次大文档提取预算：超时即返回已解析部分（PDF 逐页提取），
	// 绝不让工具调用无限阻塞。
	materialExtractBudget = 20 * time.Second
	// materialPreviewBytes 提取正文的字节上限（约 270 万汉字），足够覆盖长篇小说的检索需要。
	materialPreviewBytes = 8 << 20
	// materialLargeTextReadBytes 超大纯文本只读头部窗口（后续段落由向量索引分块覆盖）。
	materialLargeTextReadBytes = 1 << 20
	// materialCacheMaxFiles 提取正文缓存的最大文件数（LRU）。
	materialCacheMaxFiles = 4
	// materialCacheMaxBytes 缓存正文总字节上限：超出即淘汰最旧条目，防常驻内存膨胀。
	materialCacheMaxBytes = 64 << 20
	// materialSnippetHeader 素材片段注入头：明确告诉模型这是正文切片而不是文件名。
	materialSnippetHeader = "相关段落："
	// materialChunkHitLimit 单文件切片回填的召回条数（BM25 排序取头部）。
	materialChunkHitLimit = 3
	// materialLazyIndexMaxChunks 单次懒入库的切片上限：超大正文只入库前 N 段，
	// 避免后台写库长时间占用切片库写锁。
	materialLazyIndexMaxChunks = 4000
	// materialMediaMergeWindowMs「画面」与「对白」切片合并的时间窗（30 秒）。
	materialMediaMergeWindowMs int64 = 30_000
	// materialChunkSourceText 懒入库切片的来源标记（AI 侧正文提取）。
	materialChunkSourceText = "text"
)

// errNoTextLayer 文档无文字层（扫描件/图片型 PDF、加密或损坏文档）。
// 与「读取失败」区分：调用方据此给出可操作解释，且不得把提示文案写入切片库
// （否则提示语会被当正文检索，污染后续命中）。
var errNoTextLayer = errors.New("document has no extractable text layer")

// noTextLayerHint 无文字层时回给模型/用户的诚实说明（含可操作路径）。
const noTextLayerHint = "（本文档未能提取到文字内容，可能是扫描件/图片型 PDF、加密或损坏文档。" +
	"可先在智能工坊完成该文档的向量化（启用 OCR），再换用语义问答获取内容。）"

// materialCacheEntry 文档提取结果缓存条目
type materialCacheEntry struct {
	text    string
	size    int64
	modTime int64
}

var (
	materialCacheMu    sync.Mutex
	materialCacheOrder []string
	materialCacheByKey = map[string]materialCacheEntry{}
)

// materialText 提取整篇可检索正文。
// 办公文档永远走提取层（readFileContent 对 PDF 等二进制只会返回二进制提示）。
func materialText(ctx context.Context, path string, onStatus func(string)) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("无法访问文件: %w", err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("是目录")
	}

	var text string
	if extract.IsOfficeDocExt(filepath.Ext(path)) {
		text, err = loadDocumentText(ctx, path, info, onStatus)
	} else if info.Size() > maxFileReadSize {
		text, err = readHeadWindow(path, materialLargeTextReadBytes)
	} else {
		text, err = readFileContent(path)
	}
	if err != nil {
		return "", err
	}
	text = strings.TrimSpace(text)
	if text == "" || strings.HasPrefix(text, "[二进制文件") {
		return "", fmt.Errorf("无可提取正文")
	}
	return text, nil
}

// materialSnippet 一条回填正文及其定位信息（页码或媒体时间轴）。
type materialSnippet struct {
	text    string
	pageNum int
	startMs int64
	endMs   int64
	source  string
}

// materialContentWithLocation 检索回填入口（P0 §3.5）：切片库优先，未建切片才解析原文件。
// 返回正文与条目定位文案（「第 12 页」/「00:00:35 - 00:01:05」，无定位为空串）。
// onStatus 用于把「调用本地读取技能」的过程实时展示给前端。
func (s *AIService) materialContentWithLocation(ctx context.Context, fileID, query string, onStatus func(string)) (string, string, error) {
	if strings.TrimSpace(fileID) == "" {
		return "", "", fmt.Errorf("文件标识为空")
	}
	// 1) 切片库优先：索引期或上一次懒入库已写入真切片，直接按 BM25 取最相关段，
	//    不再回读并解析几十 MB 的原文件。
	if snippets := s.fileChunkSnippets(fileID, query); len(snippets) > 0 {
		content, location := renderMaterialSnippets(snippets)
		s.logD(ctx, "切片回填命中：%s（%d 条）", fileID, len(snippets))
		return content, location, nil
	}
	// 2) 该文件未建切片：回退到原文件解析（旧行为）。
	text, err := materialText(ctx, fileID, onStatus)
	if err != nil {
		// 无文字层（扫描件/加密 PDF）：回诚实说明，但不懒入库——提示文案不是正文。
		if errors.Is(err, errNoTextLayer) {
			return noTextLayerHint, "", nil
		}
		return "", "", err
	}
	// 3) 懒入库：本次解析结果写入切片库，下一次检索直接命中。
	s.indexMaterialChunksAsync(fileID, text)
	return selectRelevantSnippets(text, query), "", nil
}

// fileChunkSnippets 从切片库取该文件与查询最相关的切片；切片库不可用/无命中返回 nil。
func (s *AIService) fileChunkSnippets(fileID, query string) []materialSnippet {
	if s.chunkReader == nil || strings.TrimSpace(query) == "" {
		return nil
	}
	hits, err := s.chunkReader.SearchChunksInFile(fileID, query, materialChunkHitLimit)
	if err != nil || len(hits) == 0 {
		return nil
	}
	snippets := mergeMediaSnippets(chunkHitsToSnippets(hits))
	if onlyFrameSnippets(snippets) {
		return nil
	}
	return snippets
}

// onlyFrameSnippets 判断片段是否只有画面时间轴占位（没有可交给模型的正文）。
func onlyFrameSnippets(snippets []materialSnippet) bool {
	if len(snippets) == 0 {
		return true
	}
	for _, sn := range snippets {
		if sn.source != "frame" {
			return false
		}
	}
	return true
}

// chunkHitsToSnippets 过滤空正文，把切片命中转成素材片段。
func chunkHitsToSnippets(hits []model.ChunkHit) []materialSnippet {
	snippets := make([]materialSnippet, 0, len(hits))
	for _, hit := range hits {
		text := strings.TrimSpace(hit.Text)
		if text == "" {
			continue
		}
		snippets = append(snippets, materialSnippet{
			text:    text,
			pageNum: hit.PageNum,
			startMs: hit.TSStartMs,
			endMs:   hit.TSEndMs,
			source:  hit.Source,
		})
	}
	return snippets
}

// mergeMediaSnippets 把 30 秒内的「画面」与「对白」切片合并为一条来源。
// 画面切片正文只有时间轴占位（如「画面 00:00:35」），单独交给模型没有信息量；
// 与同时段的字幕/ASR 正文合并后才是可用的「画面 + 对白」素材。
func mergeMediaSnippets(snippets []materialSnippet) []materialSnippet {
	merged := make([]materialSnippet, 0, len(snippets))
	for _, sn := range snippets {
		if sn.source != "frame" {
			merged = append(merged, sn)
			continue
		}
		target := -1
		for i := range merged {
			if merged[i].source == "frame" {
				continue
			}
			if absInt64(merged[i].startMs-sn.startMs) <= materialMediaMergeWindowMs {
				target = i
				break
			}
		}
		if target < 0 {
			merged = append(merged, sn)
			continue
		}
		merged[target].text = strings.TrimSpace(sn.text) + " / " + merged[target].text
	}
	return merged
}

// absInt64 取绝对值（切片时间差比较用）。
func absInt64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

// renderMaterialSnippets 渲染素材正文与条目定位文案。
// 单条切片把定位放到条目行（[来源N]《文件名》第 12 页）；多条则逐条标注，避免定位歧义。
func renderMaterialSnippets(snippets []materialSnippet) (string, string) {
	if len(snippets) == 0 {
		return "", ""
	}
	if len(snippets) == 1 {
		return strings.TrimSpace(snippets[0].text), snippetLocation(snippets[0])
	}
	parts := make([]string, 0, len(snippets))
	for _, sn := range snippets {
		if loc := snippetLocation(sn); loc != "" {
			parts = append(parts, "〔"+loc+"〕"+strings.TrimSpace(sn.text))
			continue
		}
		parts = append(parts, strings.TrimSpace(sn.text))
	}
	return strings.Join(parts, "\n…\n"), ""
}

// snippetLocation 切片定位文案：页码优先，其次媒体时间区间。
func snippetLocation(s materialSnippet) string {
	if s.pageNum > 0 {
		return fmt.Sprintf("第 %d 页", s.pageNum)
	}
	if s.startMs <= 0 && s.endMs <= 0 {
		return ""
	}
	if s.endMs > s.startMs {
		return media.FormatClock(s.startMs) + " - " + media.FormatClock(s.endMs)
	}
	return media.FormatClock(s.startMs)
}

// indexMaterialChunksAsync 把本次解析出的正文切片写入切片库（source=text），供下次检索直接命中。
// 异步执行：正文解析已在工具调用热路径上，写库不能拖慢本轮回答；失败只告警。
func (s *AIService) indexMaterialChunksAsync(fileID, text string) {
	if s.chunkReader == nil || strings.TrimSpace(text) == "" {
		return
	}
	blocks := splitMaterialBlocks(text, materialSnippetRunes)
	if len(blocks) == 0 {
		return
	}
	if len(blocks) > materialLazyIndexMaxChunks {
		blocks = blocks[:materialLazyIndexMaxChunks]
	}
	records := make([]model.ChunkRecord, 0, len(blocks))
	for i, block := range blocks {
		records = append(records, model.ChunkRecord{
			FileID:     fileID,
			ChunkIndex: i,
			Text:       block,
			Source:     materialChunkSourceText,
		})
	}
	go func() {
		// 后台 goroutine 的 panic 会直接终止进程，这里兜底记录。
		defer func() {
			if r := recover(); r != nil && s.logger != nil {
				s.logger.Warnf("[AIService] 懒入库 panic（file=%s）：%v", fileID, r)
			}
		}()
		if _, err := s.chunkReader.UpsertChunks(fileID, records); err != nil && s.logger != nil {
			s.logger.Warnf("[AIService] 懒入库失败（file=%s, chunks=%d）：%v", fileID, len(records), err)
		}
	}()
}

// readLargeDocumentExcerpt read_file 兜底：大文档（办公文档或超大纯文本）提取正文开头摘录。
// 返回 ok=false 表示无法提取正文（调用方保持原有「读取失败」口径）。
func readLargeDocumentExcerpt(ctx context.Context, path string, onStatus func(string)) (string, bool) {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return "", false
	}
	var text string
	if extract.IsOfficeDocExt(filepath.Ext(path)) {
		text, err = loadDocumentText(ctx, path, info, onStatus)
	} else {
		text, err = readHeadWindow(path, materialLargeTextReadBytes)
	}
	if err != nil {
		// 无文字层（扫描件/加密 PDF）：把可操作说明当作兜底摘录交给模型如实转述
		if errors.Is(err, errNoTextLayer) {
			return noTextLayerHint, true
		}
		return "", false
	}
	text = strings.TrimSpace(text)
	if text == "" || strings.HasPrefix(text, "[二进制文件") {
		return "", false
	}
	runes := []rune(text)
	if len(runes) > 1500 {
		return string(runes[:1500]) + "\n...(内容较长，已截断)", true
	}
	return text, true
}

// loadDocumentText 办公文档正文提取（带预算与 LRU 缓存）。
// 超大的 PDF 不会因解析超时丢掉全部正文：extract 层会返回已解析的开头部分。
// 基础路由拦截：统一提取层没有得到正文字符（err 或空串）时，调度本地读取技能兜底。
func loadDocumentText(ctx context.Context, path string, info os.FileInfo, onStatus func(string)) (string, error) {
	if cached, ok := materialCacheGet(path, info); ok {
		return cached, nil
	}
	if info.Size() > extract.MaxOfficeDocRawBytes {
		return "", fmt.Errorf("文档过大 (%d bytes)", info.Size())
	}

	text, _, err := extract.ExtractDocumentPreview(path, materialExtractBudget, materialPreviewBytes)
	if err == nil && strings.TrimSpace(text) == "" {
		err = errNoTextLayer
	}
	if err != nil || strings.TrimSpace(text) == "" {
		// 路由拦截：提取正文长度为 0 → 触发 LocalFileReaderSkill（纯本地，不调大模型）
		if skillText, skillErr := runLocalReadSkill(ctx, path, onStatus); skillErr == nil && strings.TrimSpace(skillText) != "" {
			materialCachePut(path, skillText, info)
			return skillText, nil
		}
		if errors.Is(err, extract.ErrDocNoText) || err == nil {
			return "", errNoTextLayer
		}
		return "", err
	}
	materialCachePut(path, text, info)
	return text, nil
}

// ——— 技能调用状态上报 ———
//
// 检索链路拿不到结构化状态回调（只有 onStatus 字符串），为了在前端展示
// 「调用了什么技能、正在做什么」，用 context 传递一个状态 Handler：
// FC 循环在 dispatchTool 前注入，→ 技能执行处读取，→ 回流为 ai-stream-status-v2。

// skillStatusCtxKey context key（类型化，避免与其他包的 value key 冲突）。
type skillStatusCtxKey struct{}

// skillStatusHandler 技能状态回调：技能名 + 可读动作描述。
type skillStatusHandler func(skillName, detail string)

// withSkillStatusHandler 注入技能状态回调。
func withSkillStatusHandler(ctx context.Context, fn skillStatusHandler) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, skillStatusCtxKey{}, fn)
}

// reportSkillStatus 上报一次技能状态（同时兼容 v1 字符串状态，非流式路径也能记录）。
func reportSkillStatus(ctx context.Context, skillName, detail string, onStatus func(string)) {
	if ctx != nil {
		if fn, ok := ctx.Value(skillStatusCtxKey{}).(skillStatusHandler); ok && fn != nil {
			fn(skillName, detail)
		}
	}
	if onStatus != nil {
		onStatus(fmt.Sprintf("🛠 技能 %s：%s", skillName, detail))
	}
}

// runLocalReadSkill 基础路由拦截：统一提取层正文长度为 0 时调度本地文档读取技能。
// 技能内部只做纯本地解析（PDF/Docx/Xlsx/Pptx + OOXML 容器兜底），严禁调用大模型。
func runLocalReadSkill(ctx context.Context, path string, onStatus func(string)) (string, error) {
	sk, ok := skills.Default().Get(skills.NameOfficeRead)
	if !ok {
		return "", fmt.Errorf("skill not registered: %s", skills.NameOfficeRead)
	}
	reportSkillStatus(ctx, sk.Name(), "正在本地解析 "+filepath.Base(path), onStatus)
	text, err := sk.Execute(ctx, path)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(text), nil
}

// readHeadWindow 读取文件头部窗口（超大纯文本兜底，避免整文件读入内存）。
func readHeadWindow(path string, maxBytes int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("读取失败: %w", err)
	}
	defer f.Close()

	buf := make([]byte, maxBytes)
	n, err := f.Read(buf)
	if n <= 0 && err != nil {
		return "", fmt.Errorf("读取失败: %w", err)
	}
	return string(extract.TrimTrailingPartialRune(buf[:n])), nil
}

// selectRelevantSnippets 从整篇正文中挑出与查询最相关的若干片段（保持原文顺序）。
// 命中不足时回退到文档头部，保证总有可读正文交给模型。
func selectRelevantSnippets(text, query string) string {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if text == "" {
		return ""
	}
	blocks := splitMaterialBlocks(text, materialSnippetRunes)
	if len(blocks) <= 1 {
		return text
	}

	keywords := relevanceKeywords(query)
	type scoredBlock struct {
		index int
		hits  int
	}
	scored := make([]scoredBlock, 0, len(blocks))
	for i, block := range blocks {
		hits := 0
		lower := strings.ToLower(block)
		for _, kw := range keywords {
			if strings.Contains(lower, kw) {
				hits++
			}
		}
		scored = append(scored, scoredBlock{index: i, hits: hits})
	}

	sort.SliceStable(scored, func(i, j int) bool {
		if scored[i].hits != scored[j].hits {
			return scored[i].hits > scored[j].hits
		}
		return scored[i].index < scored[j].index
	})

	limit := materialSnippetLimit
	if limit > len(scored) {
		limit = len(scored)
	}
	picked := make([]int, 0, limit)
	for i := 0; i < limit && i < len(scored); i++ {
		if scored[i].hits == 0 && i > 0 {
			break
		}
		picked = append(picked, scored[i].index)
	}
	if len(picked) == 0 || (len(picked) == 1 && scored[0].hits == 0) {
		return blocks[0]
	}
	sort.Ints(picked)
	parts := make([]string, 0, len(picked))
	for _, idx := range picked {
		parts = append(parts, blocks[idx])
	}
	return strings.Join(parts, "\n…\n")
}

// splitMaterialBlocks 按段落把正文切成 ≤size 字的块；单段超长时按 rune 硬切。
func splitMaterialBlocks(text string, size int) []string {
	if size <= 0 {
		size = materialSnippetRunes
	}
	var blocks []string
	var sb strings.Builder
	cur := 0
	flush := func() {
		if s := strings.TrimSpace(sb.String()); s != "" {
			blocks = append(blocks, s)
		}
		sb.Reset()
		cur = 0
	}

	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			flush()
			continue
		}
		n := utf8.RuneCountInString(line)
		if n > size {
			flush()
			runes := []rune(line)
			for start := 0; start < len(runes); start += size {
				end := start + size
				if end > len(runes) {
					end = len(runes)
				}
				blocks = append(blocks, string(runes[start:end]))
			}
			continue
		}
		sep := 0
		if cur > 0 {
			sep = 1
		}
		if cur+sep+n > size {
			flush()
			sep = 0
		}
		if sep > 0 {
			sb.WriteString("\n")
		}
		sb.WriteString(line)
		cur += sep + n
	}
	flush()
	return blocks
}

// materialCacheGet 命中缓存时刷新 LRU 顺序并返回正文。
func materialCacheGet(path string, info os.FileInfo) (string, bool) {
	key := strings.ToLower(filepath.Clean(path))
	materialCacheMu.Lock()
	defer materialCacheMu.Unlock()

	entry, ok := materialCacheByKey[key]
	if !ok || entry.size != info.Size() || entry.modTime != info.ModTime().UnixNano() {
		return "", false
	}
	materialCacheTouch(key)
	return entry.text, true
}

// materialCachePut 写入缓存并按「文件数 + 总字节」双重上限淘汰最旧条目。
func materialCachePut(path, text string, info os.FileInfo) {
	if strings.TrimSpace(text) == "" {
		return
	}
	key := strings.ToLower(filepath.Clean(path))
	materialCacheMu.Lock()
	defer materialCacheMu.Unlock()

	materialCacheByKey[key] = materialCacheEntry{
		text:    text,
		size:    info.Size(),
		modTime: info.ModTime().UnixNano(),
	}
	materialCacheTouch(key)

	for len(materialCacheOrder) > materialCacheMaxFiles || materialCacheTotalBytes() > materialCacheMaxBytes {
		if len(materialCacheOrder) <= 1 {
			break
		}
		oldest := materialCacheOrder[0]
		materialCacheOrder = materialCacheOrder[1:]
		delete(materialCacheByKey, oldest)
	}
}

// materialCacheTouch 把 key 移到 LRU 队尾（最近使用）。
func materialCacheTouch(key string) {
	for i, k := range materialCacheOrder {
		if k == key {
			materialCacheOrder = append(materialCacheOrder[:i], materialCacheOrder[i+1:]...)
			break
		}
	}
	materialCacheOrder = append(materialCacheOrder, key)
}

// materialCacheTotalBytes 统计缓存正文总字节数（调用方需持锁）。
func materialCacheTotalBytes() int64 {
	var total int64
	for _, entry := range materialCacheByKey {
		total += int64(len(entry.text))
	}
	return total
}
