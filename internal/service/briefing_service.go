package service

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/repository"
	"github.com/a508729728-maker/trace-local-ai/internal/search"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// ============================================================================
// 智能化阶梯四：智能晨报 + 关联推荐
//
// 方案要求（《最终方案.txt》阶梯四）：复用文件监控事件流，实现晨报与关联推荐；
// 放在搜索结果侧边栏默认折叠，绝不弹窗打扰。
//
// 设计铁律：
//  1. 纯本地、零大模型：「晨报」= 活动台账的内存聚合（零索引扫描、零 IO）；
//     「关联推荐」= FTS5 关键词检索 + 时间新鲜度重排（不走向量、不调云端）；
//  2. 轻量：晨报聚合是几百次内存运算，无需缓存；推荐一次检索 ≤5ms（FTS5 承诺）；
//  3. 失败即空：FTS 未就绪 / 索引为空 / 检索报错一律返回空推荐，绝不影响搜索主链路；
//  4. 不打扰：本服务只提供数据，展示形态由前端决定（默认折叠，绝不主动弹窗）。
// ============================================================================

const (
	// briefingDirGroupLimit 晨报最多展示的目录分组数
	briefingDirGroupLimit = 6
	// briefingExtGroupLimit 晨报最多展示的扩展名分组数
	briefingExtGroupLimit = 6
	// briefingRelatedDefaultLimit 关联推荐默认条数
	briefingRelatedDefaultLimit = 6
	// briefingRelatedMaxLimit 关联推荐条数上限（防止前端传入过大值）
	briefingRelatedMaxLimit = 12
	// briefingRelatedFetchFactor 候选放大倍数：FTS 多取一些，排除当前页结果后再取前 N
	briefingRelatedFetchFactor = 4
)

// BriefingService 智能晨报与关联推荐服务
type BriefingService struct {
	ledger     *FileActivityLedger
	ftsIndex   *search.FTSIndex
	searchRepo *repository.SearchRepo
	logger     *utils.Logger

	// monitoring 文件监控运行状态提供者（由 Kernel 注入；未注入时按「未知=按运行中」处理）
	monitoring func() bool
}

// NewBriefingService 创建晨报服务。ftsIndex / searchRepo 任一为 nil 时，
// 关联推荐自动降级为空（晨报仍可用，因为它只依赖活动台账）。
func NewBriefingService(ledger *FileActivityLedger, ftsIndex *search.FTSIndex, searchRepo *repository.SearchRepo, logger *utils.Logger) *BriefingService {
	return &BriefingService{
		ledger:     ledger,
		ftsIndex:   ftsIndex,
		searchRepo: searchRepo,
		logger:     logger,
	}
}

// SetMonitoringProvider 注入「文件监控是否正在运行」的判定函数。
// 未注入时 Monitoring 字段保留 false，前端会提示数据可能不完整（宁可明示，不做假设）。
func (s *BriefingService) SetMonitoringProvider(fn func() bool) {
	if s != nil {
		s.monitoring = fn
	}
}

// ============================================================================
// 晨报
// ============================================================================

// Get 生成当前晨报。
// 数据口径：今日活动 + 昨日活动（计数），分组分布优先取今日；今日无活动时回落昨日，
// 使「早上第一次打开」看到的是昨天的工作痕迹（这才是晨报该有的样子）。
func (s *BriefingService) Get() *model.Briefing {
	now := time.Now()
	date := now.Format(activityDateLayout)
	yester := now.AddDate(0, 0, -1).Format(activityDateLayout)

	b := &model.Briefing{
		GeneratedAt: now.UnixMilli(),
		Date:        date,
		Dirs:        []model.BriefingGroup{},
		Exts:        []model.BriefingGroup{},
	}
	if s == nil || s.ledger == nil {
		return b
	}

	b.Monitoring = s.monitoringEnabled()
	b.HasData = s.ledger.HasData()

	today := s.ledger.Day(date)
	prev := s.ledger.Day(yester)
	b.TodayCreated = today.Created
	b.TodayModified = today.Modified
	b.TodayDeleted = today.Deleted
	b.YesterCreated = prev.Created
	b.YesterModified = prev.Modified
	b.YesterDeleted = prev.Deleted

	src := today
	if src.Total() == 0 {
		src = prev // 今日尚无活动 → 用昨天的分布填充晨报主体
	}
	b.Dirs = toBriefingGroups(topGroups(src.Dirs, briefingDirGroupLimit))
	b.Exts = toBriefingGroups(topGroups(src.Exts, briefingExtGroupLimit))
	return b
}

func (s *BriefingService) monitoringEnabled() bool {
	if s.monitoring == nil {
		return false
	}
	return s.monitoring()
}

// ============================================================================
// 关联推荐
// ============================================================================

// Related 基于当前搜索词给出「相关文件」推荐（侧边栏展示，默认折叠）。
//
// 算法：FTS5 取候选（limit×4）→ 排除当前结果页已展示的路径 → 打分排序 → 取前 N。
// 打分 = FTS 命中位置线性权重（首位 1.0 → 末位 0.5，与混合搜索的分数归一化同构）
//
//	× 时间新鲜度因子（与 ranker 的 ageDays 档位一致：<7天×1.3 / <30天×1.1）。
//
// 整个过程零 IO 扫描、零大模型、零向量推理。
func (s *BriefingService) Related(ctx context.Context, query string, excludePaths []string, limit int) []model.BriefingFile {
	if s == nil || s.ftsIndex == nil || s.searchRepo == nil {
		return nil
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return nil
	}
	if limit <= 0 {
		limit = briefingRelatedDefaultLimit
	}
	if limit > briefingRelatedMaxLimit {
		limit = briefingRelatedMaxLimit
	}

	paths, err := s.ftsIndex.Search(query, limit*briefingRelatedFetchFactor)
	if err != nil {
		s.warnf("[Briefing] 关联推荐检索失败（忽略）：%v", err)
		return nil
	}
	if len(paths) == 0 {
		return nil
	}

	files, err := s.searchRepo.GetFilesByPaths(ctx, paths)
	if err != nil {
		s.warnf("[Briefing] 关联推荐回表失败（忽略）：%v", err)
		return nil
	}
	if len(files) == 0 {
		return nil
	}

	excluded := make(map[string]struct{}, len(excludePaths))
	for _, p := range excludePaths {
		if p != "" {
			excluded[strings.ToLower(p)] = struct{}{}
		}
	}
	// FTS 返回顺序即相关度顺序：建立 path(小写) → 名次，用于位置权重
	rankOf := make(map[string]int, len(paths))
	for i, p := range paths {
		rankOf[strings.ToLower(p)] = i
	}

	nowMs := time.Now().UnixMilli()
	total := len(paths)
	type scored struct {
		file  model.BriefingFile
		score float64
	}
	candidates := make([]scored, 0, len(files))
	seen := make(map[string]struct{}, len(files))
	for _, f := range files {
		lower := strings.ToLower(f.Path)
		if _, dup := seen[lower]; dup {
			continue
		}
		seen[lower] = struct{}{}
		if _, skip := excluded[lower]; skip {
			continue
		}
		rank, ok := rankOf[lower]
		if !ok {
			rank = total // 回表顺序未知时按末位计权
		}
		posWeight := briefingPositionWeight(rank, total)
		fresh, reason := briefingFreshness(f.ModifiedTime, nowMs)
		candidates = append(candidates, scored{
			file: model.BriefingFile{
				Path:         f.Path,
				Name:         f.Name,
				Extension:    strings.ToLower(f.Extension),
				Size:         f.Size,
				ModifiedTime: f.ModifiedTime,
				Reason:       reason,
			},
			score: posWeight * fresh,
		})
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].score != candidates[j].score {
			return candidates[i].score > candidates[j].score
		}
		return candidates[i].file.Path < candidates[j].file.Path
	})
	if len(candidates) > limit {
		candidates = candidates[:limit]
	}

	out := make([]model.BriefingFile, 0, len(candidates))
	for _, c := range candidates {
		out = append(out, c.file)
	}
	return out
}

// briefingPositionWeight 命中位置线性权重：首位 1.0，末位约 0.5（与混合搜索分数归一同构）
func briefingPositionWeight(rank, total int) float64 {
	if total <= 1 || rank <= 0 {
		return 1.0
	}
	if rank >= total {
		return 0.5
	}
	return 1.0 - 0.5*float64(rank)/float64(total)
}

// briefingFreshness 时间新鲜度因子 + 可读理由码（档位与 execution.Ranker 的新鲜度加权一致）
func briefingFreshness(modifiedMs, nowMs int64) (float64, string) {
	ageDays := float64(nowMs-modifiedMs) / float64(86400000)
	switch {
	case ageDays < 0:
		return 1.3, "recent7"
	case ageDays < 7:
		return 1.3, "recent7"
	case ageDays < 30:
		return 1.1, "recent30"
	default:
		return 1.0, "normal"
	}
}

// toBriefingGroups 内部计数结构 → 展示结构
func toBriefingGroups(items []groupCount) []model.BriefingGroup {
	out := make([]model.BriefingGroup, 0, len(items))
	for _, it := range items {
		out = append(out, model.BriefingGroup{Label: it.Key, Count: it.Count})
	}
	return out
}

func (s *BriefingService) warnf(format string, args ...interface{}) {
	if s != nil && s.logger != nil {
		s.logger.Warnf(format, args...)
	}
}
