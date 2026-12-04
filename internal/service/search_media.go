package service

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
)

// search_media.go 主程序统一媒体检索（P1）。
//
// 职责边界：主程序是唯一搜索网关。图片的「以文搜图」由主程序直接 RPC 智能工坊的
// 图像索引（HookVectorSearchImageByText），关键词通道走主程序 FTS/Pebble；
// 媒体库插件只负责把图片推入图像索引与展示，不再内嵌任何检索逻辑。
//
// 设计约束：
//   - 永不返回 error：依赖不可用/超时/索引为空统一以 Degraded + Info 表达，卡片照常返回；
//   - 空查询走「最近媒体」默认流（按修改时间倒序 + 媒体后缀过滤），支撑相册式首屏；
//   - 向量通道返回但主程序未索引的路径用 os.Stat 兜底补全大小/时间，绝不因未索引丢弃卡片；
//   - 视频/音频不触发向量 RPC（CLIP 图像索引不含音视频）。

const (
	mediaSearchTopKDefault  = 24
	mediaSearchTopKMax      = 50
	mediaSearchLimitDefault = 40
	mediaSearchLimitMax     = 100
	// mediaKeywordCandidates 关键词通道召回深度：与展示分页解耦，融合后再分页。
	mediaKeywordCandidates = 200
	// mediaVectorBudget 单次媒体检索的向量通道预算（与全局语义宽限期同量级）。
	mediaVectorBudget = 1200 * time.Millisecond
	// mediaKeywordBudget 关键词通道预算（FTS 正常毫秒级，留足全表扫描兜底）。
	mediaKeywordBudget = 2 * time.Second
	// mediaRRFK RRF 融合常数（与全局混合搜索同族）。
	mediaRRFK = 60.0
	// mediaSemanticMinScore 图像向量地板阈值（只挡跨主题噪声，排序交给 RRF）。
	mediaSemanticMinScore = 0.3
	// mediaStatWorkers os.Stat 兜底并发上限（向量命中未入索引时的补全）。
	mediaStatWorkers = 8
	// mediaMetaHookBudget get_media_meta 元数据钩子单批预算（超时即放弃，卡片维持原图预览）。
	mediaMetaHookBudget = 600 * time.Millisecond
	// mediaMetaBatchSize 元数据钩子单批路径数（与插件契约对齐：≤50）。
	mediaMetaBatchSize = 50
)

// mediaVectorHit 图像向量命中（Path 即智能工坊图像索引的 file_id）
type mediaVectorHit struct {
	Path  string
	Score float64
}

// fusedMedia 融合后的候选（融合分 + 两路名次，用于确定 Match 与稳定排序）
type fusedMedia struct {
	Path        string
	Score       float64
	KeywordRnk  int // 0 = 该路未命中
	SemanticRnk int
}

// SearchMedia 主程序媒体聚合检索入口。
func (s *SearchService) SearchMedia(req *model.MediaSearchRequest) *model.MediaSearchResult {
	start := time.Now()
	if req == nil {
		req = &model.MediaSearchRequest{}
	}
	query := strings.TrimSpace(req.Query)
	mediaType, topK, limit, offset := normalizeMediaSearch(req, query == "")

	// 动作2 多模态关键词分流：调用方未指定具体类型（空/all，前端默认 all）时，
	// 按查询词推断媒体类型——「截图/图片」才会真正触发 CLIP 以文搜图通道，
	// 「视频/录音」收敛到对应后缀，避免媒体卡片混入无关类型。显式类型始终优先。
	routed := false
	if rawType := strings.ToLower(strings.TrimSpace(req.MediaType)); rawType == "" || rawType == "all" {
		if inferred := inferMediaTypeFromQuery(query); inferred != "" {
			routed = true
			if inferred != mediaType && s != nil && s.logger != nil {
				s.logger.Infof("[MediaSearch] query keyword route: %q → %s", query, inferred)
			}
			mediaType = inferred
		}
	}

	res := &model.MediaSearchResult{Items: []model.MediaCard{}}
	defer func() { res.Took = time.Since(start).Milliseconds() }()

	if s == nil || s.repo == nil {
		res.Degraded = true
		res.Info = "search repository not ready"
		return res
	}

	exts := plugin.MediaExts(plugin.MediaKind(mediaType))

	// 空查询：最近媒体流（默认相册流），按修改时间倒序 + 媒体后缀过滤。
	if query == "" {
		res.Info = model.MediaMatchRecent
		ctx, cancel := context.WithTimeout(context.Background(), mediaKeywordBudget)
		defer cancel()
		files, total, err := s.repo.Search(ctx, "", model.SearchFilters{FileTypes: exts}, "modified", "desc", limit, offset)
		if err != nil {
			res.Degraded = true
			res.Info = "recent media query failed: " + err.Error()
			return res
		}
		res.Items = mediaCardsFromFiles(files)
		res.Total = total
		s.enrichMediaCards(res.Items)
		return res
	}

	// 意图闸（任务三）：非视觉查询直接短路，媒体列表返回空。
	// 关键词通道对长文本/小说片段仍会命中几十张噪点图，仅靠 CLIP 语义闸挡不住。
	// 前端在 Media 列表为空时自然不展示媒体卡片，无需改动。
	if !isMediaQuery(query) {
		res.Info = "intent gate: non-visual text query, media search skipped"
		return res
	}

	// 关键词通道（图片/视频/音频通用）
	kwFiles, kwErr := s.searchMediaKeyword(query, exts)

	// 语义通道：仅图片（CLIP 图像索引不含视频/音频）。
	// C6：内容意图闸——文档型查询（如"项目验收总结"）走 CLIP 只会白发一次推理，
	// 判为视觉意图才检索向量；非视觉查询只跑关键词通道，媒体卡片仍有结果。
	var semHits []mediaVectorHit
	var semErrMsg string
	visualQuery := isVisualQuery(query)
	semAttempted := mediaType == string(plugin.MediaKindImage) && visualQuery
	if semAttempted {
		semHits, semErrMsg = s.searchMediaSemantic(query, topK)
	}

	// 动作3 兜底：关键词推断的类型通道完全无命中时，优雅降级回「全部媒体」关键词通道，
	// 避免「视频里的截图」这类混合表述或文件名不匹配推断类型时漏召回。
	routeFallbackNote := ""
	if routed && len(kwFiles) == 0 && len(semHits) == 0 {
		if fbFiles, fbErr := s.searchMediaKeyword(query, plugin.MediaExts("")); fbErr == nil && len(fbFiles) > 0 {
			kwFiles = fbFiles
			mediaType = "all"
			routeFallbackNote = "route fallback: inferred type had no hits, searched all media"
			if s != nil && s.logger != nil {
				s.logger.Infof("[MediaSearch] route fallback: %q → all (%d hits)", query, len(fbFiles))
			}
		}
	}

	res.Degraded = semErrMsg != "" || kwErr != nil

	notes := make([]string, 0, 2)
	if semErrMsg != "" {
		notes = append(notes, semErrMsg)
	}
	if kwErr != nil {
		notes = append(notes, "keyword channel failed: "+kwErr.Error())
	}
	if routeFallbackNote != "" {
		notes = append(notes, routeFallbackNote)
	}

	switch {
	case len(semHits) > 0 && len(kwFiles) > 0:
		res.Info = "vector+keyword rrf"
	case len(semHits) > 0:
		res.Info = "vector rrf"
	case mediaType == string(plugin.MediaKindImage) && !visualQuery:
		res.Info = "keyword only (vector skipped by intent gate)"
	case semAttempted && semErrMsg == "":
		res.Info = "keyword only (image index empty)"
	default:
		res.Info = "keyword only"
	}
	if len(notes) > 0 {
		res.Info = strings.Join(append([]string{res.Info}, notes...), "; ")
	}

	fused := fuseMediaHits(kwFiles, semHits, mediaRRFK)
	res.Total = len(fused)
	// 媒体混合检索同样只持有候选池（关键词 + 向量 RRF），非全库精确计数
	res.TotalIsEstimate = true

	// 候选元数据：关键词通道自带 FileInfo；向量独有路径先回查主程序索引，
	// 未索引则 os.Stat 兜底（大小/时间），仍失败也保留卡片（路径/名称/扩展名可渲染）。
	meta := make(map[string]model.FileInfo, len(kwFiles))
	statTargets := make([]string, 0, len(fused))
	for _, f := range kwFiles {
		meta[strings.ToLower(f.Path)] = f
	}
	for _, f := range fused {
		if _, ok := meta[strings.ToLower(f.Path)]; !ok {
			statTargets = append(statTargets, f.Path)
		}
	}
	if len(statTargets) > 0 {
		for k, v := range s.loadMediaMeta(statTargets) {
			meta[k] = v
		}
	}

	cards := buildMediaCards(fused, meta)
	if offset >= len(cards) {
		return res
	}
	end := offset + limit
	if end > len(cards) {
		end = len(cards)
	}
	res.Items = cards[offset:end]
	s.enrichMediaCards(res.Items)
	return res
}

// mediaImageKeywords / mediaVideoKeywords / mediaAudioKeywords 查询词 → 媒体类型分流特征词。
// 纯本地字符串匹配，零 RPC、零 IO；只用于「调用方没指定具体类型」时的自动收敛。
var (
	mediaImageKeywords = []string{"截图", "照片", "图片", "图像", "壁纸", "海报", "头像", "相册", "封面", "找图", "画面", "插画"}
	mediaVideoKeywords = []string{"视频", "影片", "短片", "录像", "电影", "镜头"}
	mediaAudioKeywords = []string{"音频", "录音", "音乐", "歌曲", "播客", "语音"}
)

// inferMediaTypeFromQuery 按查询关键词推断媒体类型；无法判定返回空串（保持调用方原类型）。
// 优先级 image → video → audio：「视频截图」这类混合表述按静态图片处理（截图即图片）。
func inferMediaTypeFromQuery(query string) string {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return ""
	}
	for _, kw := range mediaImageKeywords {
		if strings.Contains(q, kw) {
			return string(plugin.MediaKindImage)
		}
	}
	for _, kw := range mediaVideoKeywords {
		if strings.Contains(q, kw) {
			return string(plugin.MediaKindVideo)
		}
	}
	for _, kw := range mediaAudioKeywords {
		if strings.Contains(q, kw) {
			return string(plugin.MediaKindAudio)
		}
	}
	return ""
}

// visualQueryKeywords 视觉意图特征词（零 RPC、零 IO 的本地规则）。
// 只做"要不要发 CLIP 推理 / 要不要走媒体检索"的粗筛：命中任一特征词才认为用户是在找媒体。
var visualQueryKeywords = []string{
	"截图", "照片", "图片", "图像", "壁纸", "海报", "头像", "相册",
	"风景", "封面", "动图", "自拍", "插画", "logo", "icon",
	"找图", "画面", "视频", "影片", "短片", "镜头", "摄影", "音频", "录音", "音乐",
}

// isVisualQuery 视觉意图判定（C6）：短词（<=3 rune，如"海边""日落"）或含视觉特征词时返回 true。
// 文档型长查询（如"项目验收总结"）返回 false，媒体检索据此跳过 CLIP 向量通道。
func isVisualQuery(q string) bool {
	q = strings.TrimSpace(q)
	if q == "" {
		return false
	}
	if len([]rune(q)) <= 3 {
		return true
	}
	lower := strings.ToLower(q)
	for _, kw := range visualQueryKeywords {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

// normalizeMediaSearch 归一化请求参数。
// album=true（空查询且未显式指定类型）时返回 all，用于默认相册流展示全部媒体。
func normalizeMediaSearch(req *model.MediaSearchRequest, album bool) (mediaType string, topK, limit, offset int) {
	mediaType = strings.ToLower(strings.TrimSpace(req.MediaType))
	switch mediaType {
	case "all", string(plugin.MediaKindImage), string(plugin.MediaKindVideo), string(plugin.MediaKindAudio):
	case "":
		if album {
			mediaType = "all"
		} else {
			mediaType = string(plugin.MediaKindImage)
		}
	default:
		mediaType = string(plugin.MediaKindImage)
	}

	topK = req.TopK
	if topK <= 0 {
		topK = mediaSearchTopKDefault
	}
	if topK > mediaSearchTopKMax {
		topK = mediaSearchTopKMax
	}

	limit = req.Limit
	if limit <= 0 {
		limit = mediaSearchLimitDefault
	}
	if limit > mediaSearchLimitMax {
		limit = mediaSearchLimitMax
	}

	offset = req.Offset
	if offset < 0 {
		offset = 0
	}
	return mediaType, topK, limit, offset
}

// searchMediaKeyword 关键词通道：优先 FTS/前缀索引三层降级，未就绪时回退全表扫描。
func (s *SearchService) searchMediaKeyword(query string, exts []string) ([]model.FileInfo, error) {
	req := &model.SearchRequest{
		Query:   query,
		Filters: model.SearchFilters{FileTypes: exts},
		SortBy:  "relevance",
		Limit:   mediaKeywordCandidates,
	}
	ctx, cancel := context.WithTimeout(context.Background(), mediaKeywordBudget)
	defer cancel()

	if s.keywordSearcher != nil {
		files, _, err := s.keywordSearcher.SearchWithFallback(ctx, req)
		if err == nil {
			return filterMediaFiles(files, exts), nil
		}
		if s.logger != nil {
			s.logger.Debugf("[MediaSearch] keyword channel fallback: %v", err)
		}
	}

	files, _, err := s.repo.Search(ctx, query, req.Filters, "relevance", "desc", mediaKeywordCandidates, 0)
	if err != nil {
		return nil, err
	}
	return filterMediaFiles(files, exts), nil
}

// searchMediaSemantic 图像向量通道：主程序直接 RPC 智能工坊图像索引。
// 返回 (命中, 降级原因)；降级原因为空表示通道正常（可能只是索引为空）。
func (s *SearchService) searchMediaSemantic(query string, topK int) ([]mediaVectorHit, string) {
	if s.pluginManager == nil {
		return nil, "vector plugin unavailable: plugin manager not initialized"
	}
	if !s.pluginManager.HasHooks(plugin.HookVectorSearchImageByText) {
		return nil, "vector plugin unavailable: image search hook not registered"
	}

	params, err := json.Marshal(map[string]interface{}{
		"query":     query,
		"top_k":     topK,
		"min_score": mediaSemanticMinScore,
	})
	if err != nil {
		return nil, "vector request marshal failed: " + err.Error()
	}

	rawCh := make(chan []byte, 1)
	go func() {
		rawCh <- s.pluginManager.TriggerHook(plugin.HookVectorSearchImageByText, params)
	}()

	var raw []byte
	select {
	case raw = <-rawCh:
	case <-time.After(mediaVectorBudget):
		return nil, "vector search timeout"
	}
	if len(raw) == 0 {
		return nil, "vector search failed: empty response"
	}

	var resp struct {
		Hits []struct {
			FileID string  `json:"file_id"`
			Score  float64 `json:"score"`
		} `json:"hits"`
		Info  string `json:"info"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, "vector response parse failed: " + err.Error()
	}
	if resp.Error != "" {
		return nil, "vector search error: " + resp.Error
	}
	// 依赖未就绪时插件只回 info（如 "image embedder not initialized..."），无 error 字段。
	if len(resp.Hits) == 0 && resp.Info != "" && resp.Info != "image index empty" {
		return nil, resp.Info
	}

	hits := make([]mediaVectorHit, 0, len(resp.Hits))
	seen := make(map[string]struct{}, len(resp.Hits))
	for _, h := range resp.Hits {
		p := strings.TrimSpace(h.FileID)
		if p == "" {
			continue
		}
		// 图像索引只应含图片；防御异常 ID（非媒体/非图片）污染卡片列表
		if plugin.MediaKindOf(filepath.Ext(p)) != plugin.MediaKindImage {
			continue
		}
		key := strings.ToLower(p)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		hits = append(hits, mediaVectorHit{Path: p, Score: h.Score})
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].Path < hits[j].Path
	})
	return hits, ""
}

// fuseMediaHits RRF 融合两路结果：score = Σ 1/(k+rank)。
// 关键词路保持输入顺序（已按相关性排好），向量路保持分数降序。
func fuseMediaHits(keyword []model.FileInfo, semantic []mediaVectorHit, k float64) []fusedMedia {
	fused := make([]fusedMedia, 0, len(keyword)+len(semantic))
	index := make(map[string]int, len(keyword)+len(semantic))

	for i, f := range keyword {
		key := strings.ToLower(f.Path)
		if _, ok := index[key]; ok {
			continue
		}
		index[key] = len(fused)
		fused = append(fused, fusedMedia{
			Path:       f.Path,
			Score:      1 / (k + float64(i+1)),
			KeywordRnk: i + 1,
		})
	}
	for i, h := range semantic {
		key := strings.ToLower(h.Path)
		if idx, ok := index[key]; ok {
			fused[idx].Score += 1 / (k + float64(i+1))
			fused[idx].SemanticRnk = i + 1
			continue
		}
		index[key] = len(fused)
		fused = append(fused, fusedMedia{
			Path:        h.Path,
			Score:       1 / (k + float64(i+1)),
			SemanticRnk: i + 1,
		})
	}

	sort.SliceStable(fused, func(i, j int) bool {
		if fused[i].Score != fused[j].Score {
			return fused[i].Score > fused[j].Score
		}
		// 同分：关键词名次优先（0 视为无穷靠后），再按路径稳定
		ri, rj := fused[i].KeywordRnk, fused[j].KeywordRnk
		if ri == 0 {
			ri = mediaKeywordCandidates + 1
		}
		if rj == 0 {
			rj = mediaKeywordCandidates + 1
		}
		if ri != rj {
			return ri < rj
		}
		return fused[i].Path < fused[j].Path
	})
	return fused
}

// loadMediaMeta 为向量独有路径补全基础元数据：主程序索引优先，未索引则 os.Stat 兜底。
// Stat 失败不丢弃——卡片仍可用路径/名称/扩展名渲染（调用方保留该候选）。
func (s *SearchService) loadMediaMeta(paths []string) map[string]model.FileInfo {
	out := make(map[string]model.FileInfo, len(paths))
	if len(paths) == 0 {
		return out
	}

	if s.repo != nil {
		for p, rec := range s.repo.GetMany(paths) {
			if rec == nil {
				continue
			}
			out[strings.ToLower(p)] = model.FileInfo{
				Path:         rec.Path,
				Name:         rec.Name,
				Size:         rec.Size,
				ModifiedTime: rec.ModifiedTime,
				Extension:    rec.Extension,
			}
		}
	}

	missing := make([]string, 0, len(paths))
	for _, p := range paths {
		if _, ok := out[strings.ToLower(p)]; !ok {
			missing = append(missing, p)
		}
	}

	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, mediaStatWorkers)
	for _, p := range missing {
		wg.Add(1)
		sem <- struct{}{}
		go func(path string) {
			defer wg.Done()
			defer func() { <-sem }()
			info, err := os.Stat(path)
			if err != nil || info.IsDir() {
				return
			}
			mu.Lock()
			out[strings.ToLower(path)] = model.FileInfo{
				Path:         path,
				Name:         info.Name(),
				Size:         info.Size(),
				ModifiedTime: info.ModTime().UnixMilli(),
				Extension:    strings.ToLower(filepath.Ext(path)),
			}
			mu.Unlock()
		}(p)
	}
	wg.Wait()
	return out
}

// mediaMetaItem holomedia.get_media_meta 出参条目（与插件契约对齐）
type mediaMetaItem struct {
	Path      string `json:"path"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	TakenAt   int64  `json:"taken_at"`
	ThumbPath string `json:"thumb_path"`
	MediaType string `json:"media_type"`
}

// enrichMediaCards 经 holomedia.get_media_meta 钩子批量补全卡片元数据（缩略图/尺寸/拍摄时间）。
// 仅对 ThumbPath 为空的卡片发起；插件未启动/钩子未注册/超时/解析失败一律静默跳过，
// 卡片维持原图预览与路径推导字段（插件侧只读，本钩子不产生任何写入）。
func (s *SearchService) enrichMediaCards(cards []model.MediaCard) {
	if s == nil || s.pluginManager == nil || len(cards) == 0 {
		return
	}
	if !s.pluginManager.HasHooks(plugin.HookHolomediaGetMediaMeta) {
		return
	}
	targets := make([]string, 0, len(cards))
	for _, c := range cards {
		if c.ThumbPath == "" {
			targets = append(targets, c.Path)
		}
	}
	for start := 0; start < len(targets); start += mediaMetaBatchSize {
		end := start + mediaMetaBatchSize
		if end > len(targets) {
			end = len(targets)
		}
		s.enrichMediaBatch(cards, targets[start:end])
	}
}

// enrichMediaBatch 单批次元数据补全：钩子响应按路径合并回卡片。
// thumb_path 必须真实存在才采纳（否则前端加载失败只能落到类型占位，劣于原图预览）；
// 尺寸/拍摄时间仅在有效值时写入，失败/缺失保持零值（前端已有退化路径）。
func (s *SearchService) enrichMediaBatch(cards []model.MediaCard, paths []string) {
	params, err := json.Marshal(map[string]interface{}{"paths": paths})
	if err != nil {
		return
	}
	rawCh := make(chan []byte, 1)
	go func() {
		rawCh <- s.pluginManager.TriggerHook(plugin.HookHolomediaGetMediaMeta, params)
	}()
	var raw []byte
	select {
	case raw = <-rawCh:
	case <-time.After(mediaMetaHookBudget):
		return
	}
	if len(raw) == 0 {
		return
	}
	mergeMediaMeta(cards, raw)
}

// mergeMediaMeta 解析 get_media_meta 响应并把有效元数据合并回卡片（纯函数，便于单测）。
// 解析失败/响应含 error 一律静默跳过；thumb_path 必须真实存在才采纳
// （否则前端加载失败只能落到类型占位，劣于原图预览）；
// 尺寸/拍摄时间仅在有效值时写入，缺失保持零值（前端已有退化路径）。
func mergeMediaMeta(cards []model.MediaCard, raw []byte) {
	var resp struct {
		Items []mediaMetaItem `json:"items"`
		Error string          `json:"error"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil || resp.Error != "" {
		return
	}
	byPath := make(map[string]mediaMetaItem, len(resp.Items))
	for _, it := range resp.Items {
		if it.Path == "" || it.ThumbPath == "" {
			continue
		}
		byPath[strings.ToLower(it.Path)] = it
	}
	for i := range cards {
		if cards[i].ThumbPath != "" {
			continue
		}
		it, ok := byPath[strings.ToLower(cards[i].Path)]
		if !ok {
			continue
		}
		if info, err := os.Stat(it.ThumbPath); err != nil || info.IsDir() {
			continue
		}
		cards[i].ThumbPath = it.ThumbPath
		if it.Width > 0 && it.Height > 0 {
			cards[i].Width = it.Width
			cards[i].Height = it.Height
		}
		if it.TakenAt > 0 {
			cards[i].TakenAt = it.TakenAt
		}
	}
}

// mediaCardsFromFiles 把关键词/最近媒体结果转为卡片（无融合分，按输入顺序编号）。
func mediaCardsFromFiles(files []model.FileInfo) []model.MediaCard {
	cards := make([]model.MediaCard, 0, len(files))
	for i, f := range files {
		cards = append(cards, newMediaCard(f.Path, f.Name, f.Extension, f.Size, f.ModifiedTime, 0, i+1, model.MediaMatchRecent, false))
	}
	return cards
}

// buildMediaCards 按融合顺序构建卡片；meta 缺失时退化为路径推导，绝不丢弃候选。
func buildMediaCards(fused []fusedMedia, meta map[string]model.FileInfo) []model.MediaCard {
	cards := make([]model.MediaCard, 0, len(fused))
	for i, f := range fused {
		fi, ok := meta[strings.ToLower(f.Path)]
		path, name, ext := f.Path, "", ""
		size, modified := int64(0), int64(0)
		if ok {
			if fi.Path != "" {
				path = fi.Path
			}
			name, ext = fi.Name, fi.Extension
			size, modified = fi.Size, fi.ModifiedTime
		}
		match := model.MediaMatchKeyword
		switch {
		case f.KeywordRnk > 0 && f.SemanticRnk > 0:
			match = model.MediaMatchHybrid
		case f.SemanticRnk > 0:
			match = model.MediaMatchSemantic
		}
		cards = append(cards, newMediaCard(path, name, ext, size, modified, f.Score, i+1, match, f.SemanticRnk > 0))
	}
	return cards
}

// newMediaCard 统一卡片构造：名称/扩展名/媒体类型缺失时从路径推导。
func newMediaCard(path, name, ext string, size, modified int64, score float64, rank int, match string, vectorized bool) model.MediaCard {
	if name == "" {
		name = filepath.Base(path)
	}
	ext = strings.ToLower(ext)
	if ext == "" {
		ext = strings.ToLower(filepath.Ext(path))
	}
	if !strings.HasPrefix(ext, ".") && ext != "" {
		ext = "." + ext
	}
	return model.MediaCard{
		ID:           path,
		Path:         path,
		Name:         name,
		Ext:          ext,
		MediaType:    string(plugin.MediaKindOf(ext)),
		Size:         size,
		ModifiedTime: modified,
		Score:        score,
		Rank:         rank,
		Match:        match,
		Vectorized:   vectorized,
	}
}

// filterMediaFiles 扩展名白名单兜底过滤（FTS/全表扫描路径已过滤，此处防契约漂移）。
func filterMediaFiles(files []model.FileInfo, exts []string) []model.FileInfo {
	allowed := make(map[string]struct{}, len(exts))
	for _, e := range exts {
		allowed[strings.ToLower(e)] = struct{}{}
	}
	out := make([]model.FileInfo, 0, len(files))
	for _, f := range files {
		if _, ok := allowed[strings.ToLower(f.Extension)]; ok {
			out = append(out, f)
		}
	}
	return out
}
