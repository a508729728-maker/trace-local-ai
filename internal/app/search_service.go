package app

import (
	"github.com/a508729728-maker/trace-local-ai/internal/event"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/service"
)

// SearchService 搜索服务 Wails 绑定
type SearchService struct {
	ss  service.SearchServicePort // 构造注入：搜索服务消费端口（kernel.GetSearchService()）
	bus *event.Bus                // 构造注入：事件总线（kernel.EventBus()）
}

// NewSearchService 创建搜索服务（P3-7 C3：构造注入搜索服务端口 + 事件总线，不再经 kernel Getter 取子系统）
func NewSearchService(ss service.SearchServicePort, bus *event.Bus) *SearchService {
	return &SearchService{ss: ss, bus: bus}
}

// Search 执行搜索
func (s *SearchService) Search(req model.SearchRequest) (*model.Response, error) {
	timer := model.NewTimer()
	result := s.ss.Search(&req)
	// EventBus 预留：发布搜索完成事件（零订阅时近乎零开销；消费方见 event.TopicSearchCompleted）
	if s.bus != nil {
		took := timer.ElapsedMilliseconds()
		cacheHits, cacheMisses, _ := s.ss.GetSearchCacheStats()
		semHits, semMiss := s.ss.SemanticCacheStats()
		s.bus.Publish(event.TopicSearchCompleted, event.SearchCompletedEvent{
			Query:        req.Query,
			DurationMs:   took,
			Hits:         result.Total,
			ErrMsg:       result.ErrorMessage,
			CacheHits:    cacheHits,
			CacheMisses:  cacheMisses,
			SemCacheHits: semHits,
			SemCacheMiss: semMiss,
		})
	}
	if result.ErrorMessage != "" {
		response := model.NewErrorResponse(model.CodeUnknownError, result.ErrorMessage)
		response.Took = timer.ElapsedMilliseconds()
		return response, nil
	}
	return model.NewSuccessResponse(result, timer.ElapsedMilliseconds()), nil
}

// SearchMedia 主程序统一媒体检索（图片以文搜图走向量，视频/音频走文件名关键词）。
// 依赖不可用/超时/空索引均以 degraded+info 返回，不抛 error。
func (s *SearchService) SearchMedia(req model.MediaSearchRequest) (*model.Response, error) {
	timer := model.NewTimer()
	result := s.ss.SearchMedia(&req)
	return model.NewSuccessResponse(result, timer.ElapsedMilliseconds()), nil
}

// GetHistory 获取搜索历史
func (s *SearchService) GetHistory(limit int) ([]string, error) {
	return s.ss.GetHistory(limit)
}

// RecordSearchFeedback 记录搜索结果反馈（👍/👎/点击），本地聚合用于动态调权。
// 前端只传查询类型所需的 query 与结果模态/动作；后端不持久化 query 原文与文件路径。
func (s *SearchService) RecordSearchFeedback(req model.SearchFeedbackRequest) error {
	return s.ss.RecordSearchFeedback(req)
}

// RecordSearchEvent 记录普通/语义搜索的隐式行为事件（一期）。
// 只落文件摘要级画像与会话内负信号；开关关闭或动作非法时不产生任何影响。
func (s *SearchService) RecordSearchEvent(req model.SearchEventRequest) error {
	return s.ss.RecordSearchEvent(req)
}

// ClearHistory 清除搜索历史
func (s *SearchService) ClearHistory() error {
	return s.ss.ClearHistory()
}

// RemoveHistory 移除单条搜索历史
func (s *SearchService) RemoveHistory(query string) error {
	return s.ss.RemoveHistory(query)
}

// OpenFile 打开文件
func (s *SearchService) OpenFile(path string) error {
	return s.ss.OpenFile(path)
}

// OpenFolder 打开文件夹
func (s *SearchService) OpenFolder(path string) error {
	return s.ss.OpenFolder(path)
}

// ActivateSearchItem 激活聚合搜索结果条目（网址/文件/笔记统一入口）
func (s *SearchService) ActivateSearchItem(item model.SearchItem) error {
	return s.ss.ActivateSearchItem(item)
}

// CopyPath 复制路径
func (s *SearchService) CopyPath(path string) (string, error) {
	return s.ss.CopyPath(path)
}

// CopyFileName 复制文件名
func (s *SearchService) CopyFileName(path string) (string, error) {
	return s.ss.CopyFileName(path)
}

// ClassifyIntent 统一搜索框意图路由（url/path/action/question/unknown）。
// 纯本地规则，单次判定 ≤1ms；异常回落 unknown，由前端走普通搜索。
func (s *SearchService) ClassifyIntent(query string) string {
	return s.ss.ClassifyIntent(query)
}
