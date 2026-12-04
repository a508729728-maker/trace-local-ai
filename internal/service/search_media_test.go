package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/database"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/repository"
)

func newMediaTestService(t *testing.T) (*SearchService, *repository.IndexRepo) {
	t.Helper()
	db, err := database.NewDB(filepath.Join(t.TempDir(), "media-search-test-db"))
	if err != nil {
		t.Fatalf("NewDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return &SearchService{repo: repository.NewSearchRepo(db)}, repository.NewIndexRepo(db)
}

func insertMediaRecords(t *testing.T, idx *repository.IndexRepo, records []model.FileIndexRecord) {
	t.Helper()
	if err := idx.BatchInsert(records); err != nil {
		t.Fatalf("BatchInsert: %v", err)
	}
}

func mediaRecord(path, name, ext string, size, modified int64) model.FileIndexRecord {
	return model.FileIndexRecord{
		Path:         path,
		Name:         name,
		LowerName:    strings.ToLower(name),
		LowerPath:    strings.ToLower(path),
		Size:         size,
		ModifiedTime: modified,
		Extension:    ext,
		FileType:     "file",
		Drive:        "E:",
	}
}

// TestSearchMediaRecentEmptyQuery 空查询走最近媒体流：媒体后缀过滤 + 修改时间倒序 + 分页。
func TestSearchMediaRecentEmptyQuery(t *testing.T) {
	svc, idx := newMediaTestService(t)
	const (
		imgOld   = `E:\photos\old.jpg`
		video    = `E:\videos\clip.mp4`
		imgNew   = `E:\photos\new.jpg`
		document = `E:\docs\report.txt`
	)
	insertMediaRecords(t, idx, []model.FileIndexRecord{
		mediaRecord(imgOld, "old.jpg", ".jpg", 100, 1000),
		mediaRecord(video, "clip.mp4", ".mp4", 200, 2000),
		mediaRecord(imgNew, "new.jpg", ".jpg", 300, 3000),
		mediaRecord(document, "report.txt", ".txt", 400, 4000),
	})

	// 默认相册流：全部媒体，按修改时间倒序，非媒体后缀（txt）被过滤
	res := svc.SearchMedia(&model.MediaSearchRequest{})
	if res.Total != 3 {
		t.Fatalf("album total = %d, want 3", res.Total)
	}
	wantOrder := []string{imgNew, video, imgOld}
	for i, want := range wantOrder {
		if res.Items[i].Path != want {
			t.Errorf("items[%d] = %q, want %q", i, res.Items[i].Path, want)
		}
		if res.Items[i].Match != model.MediaMatchRecent {
			t.Errorf("items[%d].Match = %q, want recent", i, res.Items[i].Match)
		}
	}
	if res.Items[1].MediaType != "video" || res.Items[0].MediaType != "image" {
		t.Errorf("media types = %q/%q, want image/video", res.Items[0].MediaType, res.Items[1].MediaType)
	}
	if res.Degraded || res.Info != model.MediaMatchRecent {
		t.Errorf("degraded=%v info=%q, want false/recent", res.Degraded, res.Info)
	}

	// 显式类型：只返回图片
	images := svc.SearchMedia(&model.MediaSearchRequest{MediaType: "image"})
	if images.Total != 2 {
		t.Fatalf("image total = %d, want 2", images.Total)
	}

	// 分页：limit/offset 作用于最近媒体流
	page := svc.SearchMedia(&model.MediaSearchRequest{Limit: 1, Offset: 1})
	if page.Total != 3 || len(page.Items) != 1 || page.Items[0].Path != video {
		t.Fatalf("page = %+v, want second item %q", page.Items, video)
	}
}

// TestSearchMediaKeywordChannel 关键词通道：类型过滤生效；向量不可用时降级但不报错。
func TestSearchMediaKeywordChannel(t *testing.T) {
	svc, idx := newMediaTestService(t)
	const (
		beachImg  = `E:\photos\beach.jpg`
		beachVid  = `E:\videos\beach_clip.mp4`
		beachNote = `E:\docs\beach.txt`
	)
	insertMediaRecords(t, idx, []model.FileIndexRecord{
		mediaRecord(beachImg, "beach.jpg", ".jpg", 100, 1000),
		mediaRecord(beachVid, "beach_clip.mp4", ".mp4", 200, 2000),
		mediaRecord(beachNote, "beach.txt", ".txt", 300, 3000),
	})

	// C6：非视觉查询（"beach" 无视觉特征词）→ 意图闸跳过 CLIP 向量通道，
	// 即使 pluginManager 缺失也不报降级（通道根本未发起）。
	img := svc.SearchMedia(&model.MediaSearchRequest{Query: "beach", MediaType: "image"})
	if img.Total != 1 || len(img.Items) != 1 {
		t.Fatalf("image hits = %d/%d, want 1", len(img.Items), img.Total)
	}
	if img.Items[0].Path != beachImg || img.Items[0].Match != model.MediaMatchKeyword {
		t.Errorf("image hit = %+v", img.Items[0])
	}
	if img.Items[0].Vectorized {
		t.Errorf("keyword-only hit must not be marked vectorized")
	}
	if img.Degraded || !strings.Contains(img.Info, "vector skipped by intent gate") {
		t.Errorf("degraded=%v info=%q, want false with intent-gate note", img.Degraded, img.Info)
	}

	// 视频不依赖向量：不降级，info=keyword only
	vid := svc.SearchMedia(&model.MediaSearchRequest{Query: "beach", MediaType: "video"})
	if vid.Total != 1 || vid.Items[0].Path != beachVid {
		t.Fatalf("video hits = %+v", vid.Items)
	}
	if vid.Degraded || vid.Info != "keyword only" {
		t.Errorf("video degraded=%v info=%q, want false/keyword only", vid.Degraded, vid.Info)
	}
}

// TestFuseMediaHitsRRF 两路融合排序与 match 标注（同分时关键词名次优先）。
func TestFuseMediaHitsRRF(t *testing.T) {
	keyword := []model.FileInfo{
		{Path: `E:\a.jpg`, Name: "a.jpg", Extension: ".jpg"},
		{Path: `E:\b.jpg`, Name: "b.jpg", Extension: ".jpg"},
	}
	semantic := []mediaVectorHit{
		{Path: `E:\b.jpg`, Score: 0.9},
		{Path: `E:\d.jpg`, Score: 0.8},
	}

	fused := fuseMediaHits(keyword, semantic, mediaRRFK)
	if len(fused) != 3 {
		t.Fatalf("fused len = %d, want 3", len(fused))
	}
	want := []string{`E:\b.jpg`, `E:\a.jpg`, `E:\d.jpg`}
	for i, p := range want {
		if fused[i].Path != p {
			t.Errorf("fused[%d] = %q, want %q", i, fused[i].Path, p)
		}
	}

	cards := buildMediaCards(fused, nil)
	wantMatch := []string{model.MediaMatchHybrid, model.MediaMatchKeyword, model.MediaMatchSemantic}
	for i, m := range wantMatch {
		if cards[i].Match != m {
			t.Errorf("cards[%d].Match = %q, want %q", i, cards[i].Match, m)
		}
		if cards[i].Rank != i+1 {
			t.Errorf("cards[%d].Rank = %d, want %d", i, cards[i].Rank, i+1)
		}
		if cards[i].MediaType != "image" {
			t.Errorf("cards[%d].MediaType = %q, want image", i, cards[i].MediaType)
		}
	}
	if !cards[0].Vectorized || cards[1].Vectorized || !cards[2].Vectorized {
		t.Errorf("vectorized flags = %v/%v/%v", cards[0].Vectorized, cards[1].Vectorized, cards[2].Vectorized)
	}
	if cards[0].Score <= cards[1].Score || cards[1].Score <= cards[2].Score {
		t.Errorf("scores not descending: %v %v %v", cards[0].Score, cards[1].Score, cards[2].Score)
	}
}

// TestLoadMediaMetaStatFallback 向量命中但主程序未索引的路径：os.Stat 兜底补全基础元数据。
func TestLoadMediaMetaStatFallback(t *testing.T) {
	svc, _ := newMediaTestService(t)
	dir := t.TempDir()
	orphan := filepath.Join(dir, "orphan.jpg")
	if err := os.WriteFile(orphan, []byte("img"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	missing := filepath.Join(dir, "missing.jpg")

	meta := svc.loadMediaMeta([]string{orphan, missing})
	got, ok := meta[strings.ToLower(orphan)]
	if !ok {
		t.Fatalf("stat fallback missing entry for %q", orphan)
	}
	if got.Size != 3 || got.ModifiedTime == 0 || got.Extension != ".jpg" || got.Name != "orphan.jpg" {
		t.Errorf("stat fallback meta = %+v", got)
	}
	if _, ok := meta[strings.ToLower(missing)]; ok {
		t.Errorf("missing file should not produce meta entry")
	}

	// 未补全到元数据的向量命中仍保留卡片（路径/名称/扩展名可渲染）
	cards := buildMediaCards([]fusedMedia{{Path: missing, SemanticRnk: 1}}, meta)
	if len(cards) != 1 || cards[0].Path != missing || cards[0].Name != "missing.jpg" || cards[0].Match != model.MediaMatchSemantic {
		t.Fatalf("orphan card = %+v", cards)
	}
}

// TestIsVisualQuery C6：短词/视觉特征词判为视觉意图，文档型长查询放行关键词通道。
func TestIsVisualQuery(t *testing.T) {
	cases := []struct {
		query string
		want  bool
	}{
		{"海边风景", true},              // 视觉特征词
		{"截图", true},                // 短词 + 特征词
		{"日落", true},                // 短词（<=3 rune）
		{"海边日落照片", true},            // 特征词"照片"
		{"项目验收总结", false},           // 文档型长查询
		{"quarterly report", false}, // 非视觉长查询
		{"", false},
	}
	for _, tc := range cases {
		if got := isVisualQuery(tc.query); got != tc.want {
			t.Errorf("isVisualQuery(%q)=%v, want %v", tc.query, got, tc.want)
		}
	}
}

// TestSearchMediaSkipVectorForDocQuery C6：非视觉查询不发起图片向量检索（不降级、Info 标注意图闸）。
func TestSearchMediaSkipVectorForDocQuery(t *testing.T) {
	svc, idx := newMediaTestService(t)
	const img = `E:\photos\project.jpg`
	insertMediaRecords(t, idx, []model.FileIndexRecord{
		mediaRecord(img, "project.jpg", ".jpg", 100, 1000),
	})

	// 文档型查询：意图闸关闭向量通道；无 pluginManager 也不会报"vector plugin unavailable"
	res := svc.SearchMedia(&model.MediaSearchRequest{Query: "项目验收总结", MediaType: "image"})
	if res.Degraded {
		t.Fatalf("意图闸命中时不应降级: %q", res.Info)
	}
	if !strings.Contains(res.Info, "vector skipped by intent gate") {
		t.Fatalf("Info=%q, want intent-gate note", res.Info)
	}
}

// TestInferMediaTypeFromQuery 动作2：查询关键词 → 媒体类型的本地分流规则。
func TestInferMediaTypeFromQuery(t *testing.T) {
	cases := []struct {
		query string
		want  string
	}{
		{"项目截图", "image"},
		{"找一张海边照片", "image"},
		{"视频截图", "image"}, // 混合表述按静态图片处理
		{"培训录像", "video"},
		{"会议视频片段", "video"},
		{"会议录音", "audio"},
		{"背景音乐", "audio"},
		{"项目验收总结", ""},
		{"", ""},
	}
	for _, tc := range cases {
		if got := inferMediaTypeFromQuery(tc.query); got != tc.want {
			t.Errorf("inferMediaTypeFromQuery(%q)=%q, want %q", tc.query, got, tc.want)
		}
	}
}

// TestSearchMediaRouteByQueryKeywords 动作2：media_type=all（前端默认）时按查询词收敛类型；
// 显式 media_type 始终优先，不被关键词覆盖。
func TestSearchMediaRouteByQueryKeywords(t *testing.T) {
	svc, idx := newMediaTestService(t)
	const (
		img  = `E:\photos\项目截图.jpg`
		vid  = `E:\videos\培训录像.mp4`
		vid2 = `E:\videos\会议录音.mp4`
		aud  = `E:\audio\会议录音.mp3`
	)
	insertMediaRecords(t, idx, []model.FileIndexRecord{
		mediaRecord(img, "项目截图.jpg", ".jpg", 100, 1000),
		mediaRecord(vid, "培训录像.mp4", ".mp4", 200, 2000),
		mediaRecord(vid2, "会议录音.mp4", ".mp4", 300, 3000),
		mediaRecord(aud, "会议录音.mp3", ".mp3", 400, 4000),
	})

	// 「截图」→ 图片（图片意图会真正进入 CLIP 通道；此处无插件，仅验证类型收敛）
	imgRes := svc.SearchMedia(&model.MediaSearchRequest{Query: "项目截图", MediaType: "all"})
	if imgRes.Total != 1 || imgRes.Items[0].Path != img || imgRes.Items[0].MediaType != "image" {
		t.Fatalf("截图路由结果 = %+v", imgRes.Items)
	}

	// 「录像」→ 视频
	vidRes := svc.SearchMedia(&model.MediaSearchRequest{Query: "培训录像", MediaType: "all"})
	if vidRes.Total != 1 || vidRes.Items[0].Path != vid || vidRes.Items[0].MediaType != "video" {
		t.Fatalf("录像路由结果 = %+v", vidRes.Items)
	}

	// 「录音」→ 音频（同名的 mp4 不属于音频）
	audRes := svc.SearchMedia(&model.MediaSearchRequest{Query: "会议录音", MediaType: "all"})
	if audRes.Total != 1 || audRes.Items[0].Path != aud || audRes.Items[0].MediaType != "audio" {
		t.Fatalf("录音路由结果 = %+v", audRes.Items)
	}

	// 显式 video 覆盖关键词推断：同查询只返回 mp4
	explicit := svc.SearchMedia(&model.MediaSearchRequest{Query: "会议录音", MediaType: "video"})
	if explicit.Total != 1 || explicit.Items[0].Path != vid2 {
		t.Fatalf("显式类型结果 = %+v", explicit.Items)
	}
}

// TestSearchMediaRouteFallbackToAll 动作3：推断类型通道无命中时，优雅降级回全部媒体关键词通道。
func TestSearchMediaRouteFallbackToAll(t *testing.T) {
	svc, idx := newMediaTestService(t)
	const vid = `E:\videos\会议录音.mp4`
	insertMediaRecords(t, idx, []model.FileIndexRecord{
		mediaRecord(vid, "会议录音.mp4", ".mp4", 200, 2000),
	})

	// 查询推断为 audio，但库里只有 mp4：降级到全部媒体后仍能命中，不漏召回。
	res := svc.SearchMedia(&model.MediaSearchRequest{Query: "会议录音", MediaType: "all"})
	if res.Total != 1 || len(res.Items) != 1 || res.Items[0].Path != vid {
		t.Fatalf("兜底结果 = %+v", res.Items)
	}
	if !strings.Contains(res.Info, "route fallback") {
		t.Fatalf("Info=%q, want route fallback note", res.Info)
	}
}

// TestNormalizeMediaSearch 参数归一：类型白名单、topK/limit 上限、offset 下限、相册流默认 all。
func TestNormalizeMediaSearch(t *testing.T) {
	cases := []struct {
		name      string
		req       *model.MediaSearchRequest
		album     bool
		wantType  string
		wantTopK  int
		wantLimit int
		wantOff   int
	}{
		{"album default", &model.MediaSearchRequest{}, true, "all", mediaSearchTopKDefault, mediaSearchLimitDefault, 0},
		{"query default image", &model.MediaSearchRequest{}, false, "image", mediaSearchTopKDefault, mediaSearchLimitDefault, 0},
		{"explicit video upper", &model.MediaSearchRequest{MediaType: "VIDEO", TopK: 999, Limit: 999, Offset: -3}, false, "video", mediaSearchTopKMax, mediaSearchLimitMax, 0},
		{"explicit all", &model.MediaSearchRequest{MediaType: "all"}, false, "all", mediaSearchTopKDefault, mediaSearchLimitDefault, 0},
		{"invalid falls back", &model.MediaSearchRequest{MediaType: "gif"}, false, "image", mediaSearchTopKDefault, mediaSearchLimitDefault, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mediaType, topK, limit, offset := normalizeMediaSearch(tc.req, tc.album)
			if mediaType != tc.wantType || topK != tc.wantTopK || limit != tc.wantLimit || offset != tc.wantOff {
				t.Errorf("got (%s,%d,%d,%d), want (%s,%d,%d,%d)",
					mediaType, topK, limit, offset, tc.wantType, tc.wantTopK, tc.wantLimit, tc.wantOff)
			}
		})
	}
}

// TestIsMediaQuery 媒体意图门：
//   - 视觉词优先放行（含 ASCII 技术词也不拦，如「vue logo」仍是找图）；
//   - 疑问句、多行文本 → 拦截；
//   - 中英混合（ASCII 技术词 + 汉字）且无视觉词 → 拦截（技术/文档检索，曾误放行导致
//     「Vue前端核心功能迁移步骤」命中几十张 vue logo 噪点图）；
//   - 纯 ASCII 短词不拦（beach 是合法的媒体文件名搜索）；
//   - 短中文主题词（海边日落等）→ 放行，保留相册式检索能力。
func TestIsMediaQuery(t *testing.T) {
	cases := []struct {
		name  string
		query string
		want  bool
	}{
		{"空查询", "", false},
		{"短主题词", "海边日落", true},
		{"主题词带空格", "赛博朋克 城市", true},
		{"视觉词优先", "vue logo", true},
		{"视觉词优先2", "cat icon", true},
		{"纯英文文件名", "beach.jpg", true},
		{"中英混合拦截", "Vue前端核心功能迁移步骤", false},
		{"中英混合拦截2", "app.go 上传逻辑", false},
		{"疑问句拦截", "项目架构怎么梳理", false},
		{"多行文本拦截", "第一行\n第二行", false},
		{"超长无视觉词", strings.Repeat("夜", 31), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isMediaQuery(tc.query); got != tc.want {
				t.Errorf("isMediaQuery(%q) = %v, want %v", tc.query, got, tc.want)
			}
		})
	}
}
