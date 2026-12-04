package app

import (
	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/service"
)

// BriefingService 智能晨报 / 关联推荐 Wails 绑定（阶段四·阶梯四）。
//
// 只做透传，不含业务逻辑：晨报与推荐均为纯本地计算（内存聚合 + FTS5 检索），
// 不调用大模型、不走向量推理；服务未就绪时返回空结构，绝不影响搜索主链路。
type BriefingService struct {
	bs *service.BriefingService
}

// NewBriefingService 创建晨报绑定服务（构造注入 kernel.GetBriefingService()）
func NewBriefingService(bs *service.BriefingService) *BriefingService {
	return &BriefingService{bs: bs}
}

// GetBriefing 获取今日智能晨报（今日/昨日活动计数 + 目录/文件类型分布）。
// 数据源是文件监控事件的内存台账，零索引扫描、零 IO。
func (s *BriefingService) GetBriefing() (*model.Briefing, error) {
	if s == nil || s.bs == nil {
		return &model.Briefing{Dirs: []model.BriefingGroup{}, Exts: []model.BriefingGroup{}}, nil
	}
	return s.bs.Get(), nil
}
