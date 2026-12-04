package app

import (
	"encoding/json"
	"os"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/a508729728-maker/trace-local-ai/internal/event"
	"github.com/a508729728-maker/trace-local-ai/internal/kernel"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
	"github.com/a508729728-maker/trace-local-ai/internal/service"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// IndexService 索引服务 Wails 绑定
type IndexService struct {
	k  *kernel.Kernel
	is service.IndexServicePort  // 构造注入：索引服务消费端口（kernel.GetIndexService()）
	ss service.SearchServicePort // 构造注入：搜索服务消费端口（kernel.GetSearchService()）
	pm plugin.AppPluginPort      // 构造注入：仅需插件钩子调用能力（ISP 窄化）
}

// NewIndexService 创建索引服务（P3-7 C3：注入 index/search/plugin 端口；k 保留用于 EventBus/Wails 上下文/扫描标记）
func NewIndexService(k *kernel.Kernel, is service.IndexServicePort, ss service.SearchServicePort, pm plugin.AppPluginPort) *IndexService {
	return &IndexService{k: k, is: is, ss: ss, pm: pm}
}

// errPrivacyNotAllowed 未同意隐私政策时的统一拒绝（受限模式不触碰用户文件）
func errPrivacyNotAllowed() *model.Response {
	return model.NewErrorResponse(model.CodePermissionDenied, "尚未同意隐私政策，索引/扫描功能不可用，请先在设置中同意隐私政策")
}

// ExecuteIndex 执行索引
func (s *IndexService) ExecuteIndex(req model.IndexRequest) (*model.Response, error) {
	// 隐私闸门：未同意前禁止任何文件扫描与索引写入
	if !s.k.IsPrivacyTaskAllowed() {
		return errPrivacyNotAllowed(), nil
	}
	timer := model.NewTimer()
	indexSvc := s.is
	if indexSvc == nil {
		return model.NewErrorResponse(-1, "索引服务未初始化"), nil
	}
	// 前端绑定入口必属前台任务（用户主动触发并等待结果），在后台自动判定，
	// 前端无需传参、也不提供开关（节奏节流仅对后台巡检类任务生效）
	req.Foreground = true
	// 断点续扫是内核内部机制，前端传入的 Resume 一律忽略，防伪造断点破坏扫描语义
	req.Resume = nil
	got, err := indexSvc.ExecuteIndex(&req)
	// EventBus 预留：发布索引完成事件（零订阅时近乎零开销；消费方见 event.TopicIndexCompleted）
	if bus := s.k.EventBus(); bus != nil {
		indexed, errMsg := int64(0), ""
		if err != nil {
			errMsg = err.Error()
		} else if got != nil {
			indexed = int64(got.IndexedFiles)
			errMsg = got.ErrorMessage
		}
		bus.Publish(event.TopicIndexCompleted, event.IndexCompletedEvent{
			Indexed:  indexed,
			Duration: timer.ElapsedMilliseconds(),
			ErrMsg:   errMsg,
		})
	}
	if err != nil {
		return model.NewErrorResponse(model.CodeIndexingInProgress, err.Error()), nil
	}
	return model.NewSuccessResponse(got, timer.ElapsedMilliseconds()), nil
}

// GetIndexStatus 获取索引状态（供前端轮询使用）
// 业务聚合已下沉 service 层 GetIndexStatusSnapshot（审计 §6.1）：绑定层仅采集 kernel 态并委托
func (s *IndexService) GetIndexStatus() (*model.IndexStatus, error) {
	flags := service.IndexRuntimeFlags{
		IsInitialScanning: s.k.IsInitialScanning(),
		IsInitialScanDone: s.k.IsInitialScanDone(),
	}
	if store := s.k.GetNavSiteStore(); store != nil {
		flags.PushedSites = store.Count()
	}
	return s.is.GetIndexStatusSnapshot(flags)
}

// VectorPreIndexInfo 向量索引构建前置信息（v1.1 Layer 1 启动前弹窗数据源）
type VectorPreIndexInfo struct {
	TotalFiles       int     `json:"total_files"`        // 主索引文件总数（Pebble 脏缓存计数，非磁盘扫描，通常 < 3 秒）
	HasSpeedBaseline bool    `json:"has_speed_baseline"` // 是否存在上次构建均速校准
	SpeedPerMin      float64 `json:"speed_per_min"`      // 上次构建均速（文件/分钟，无校准为 0）
	EstimatedSeconds int     `json:"estimated_seconds"`  // 预估总耗时秒数（-1 = 无校准，前端显示"计算中"）
}

// GetVectorPreIndexInfo 获取向量索引构建前置信息（用户点击"重建索引"后、开始构建前调用）。
// 文件数走 SearchRepo.GetFileCount（脏缓存计数）；均速校准读 vector 插件 config 的
// last_build_speed_per_min（logBuildCompletion 完成时持久化），首次运行无校准返回
// estimated_seconds=-1 由前端显示"计算中"，构建开始 2 分钟内状态面板会给出实际估算。
// 向量化仅覆盖文档/代码类白名单文件，此处以主索引总数预估偏保守（高估耗时）可接受。
// 任何采集失败都静默降级（文件数 0 / 无校准），不阻断弹窗展示。
func (s *IndexService) GetVectorPreIndexInfo() *VectorPreIndexInfo {
	info := &VectorPreIndexInfo{EstimatedSeconds: -1}
	if s.ss != nil {
		if n, err := s.ss.GetFileCount(); err == nil && n > 0 {
			info.TotalFiles = n
		}
	}
	if s.pm != nil {
		// 经管理通道读取 vector 插件配置快照（复用 collectVectorStoreScale 同款链路；
		// 返回错误包装 JSON 时不含目标键，断言失败即视为无校准）
		if resp := s.pm.TriggerHook("vector.get_config", []byte("{}")); len(resp) > 0 {
			var cfg map[string]interface{}
			if err := json.Unmarshal(resp, &cfg); err == nil {
				if v, ok := cfg["last_build_speed_per_min"].(float64); ok && v > 0 {
					info.SpeedPerMin = v
					info.HasSpeedBaseline = true
					if info.TotalFiles > 0 {
						info.EstimatedSeconds = int(float64(info.TotalFiles) / v * 60)
					}
				}
			}
		}
	}
	return info
}

// ForceRebuild 强制重建索引
func (s *IndexService) ForceRebuild() (*model.Response, error) {
	// 隐私闸门：重建索引会清空并重新扫描全部路径，未同意前必须拦截
	if !s.k.IsPrivacyTaskAllowed() {
		return errPrivacyNotAllowed(), nil
	}
	// 复用组合根日志器（原 3 处 utils.NewLogger() 每次新建实例且从不 Close，泄漏文件句柄）
	logger := s.k.GetLogger()
	if logger == nil {
		logger = utils.NewLogger()
	}
	logger.Info("[ForceRebuild] Starting...")
	timer := model.NewTimer()

	// 先抢索引互斥槽位，成功后才允许清库：
	// 旧实现先 ClearAllData 再 ExecuteIndex，索引进行中会「库被清空 + 请求被拒」，留下空索引。
	if !s.is.ReserveIndexing() {
		logger.Warn("[ForceRebuild] Indexing already in progress, abort before clearing data")
		return model.NewErrorResponse(model.CodeIndexingInProgress, "索引正在构建中，请稍后再试"), nil
	}
	defer s.is.CancelReservedIndexing()

	s.is.ClearAllData()

	req := model.IndexRequest{
		Scope:      "all",
		Strategy:   "parallel",
		Timeout:    3600,
		Foreground: true, // 手动重建为前台任务：用户盯着重建进度等待结果
	}
	result, err := s.is.ExecuteIndex(&req)
	if err != nil {
		logger.Errorf("[ForceRebuild] ExecuteIndex returned error: %v", err)
		return model.NewErrorResponse(model.CodeIndexingInProgress, "重建索引失败: "+err.Error()), nil
	}
	logger.Infof("[ForceRebuild] ExecuteIndex completed, success=%v, indexedFiles=%d", result.Success, result.IndexedFiles)
	return model.NewSuccessResponse(result, timer.ElapsedMilliseconds()), nil
}

// SelectFolder 使用 Wails 原生 API 选择文件夹
func (s *IndexService) SelectFolder() (string, error) {
	return runtime.OpenDirectoryDialog(s.k.GetWailsContext(), runtime.OpenDialogOptions{
		Title: "选择要索引的文件夹",
	})
}

// GetDrives 获取系统所有可用盘符列表
func (s *IndexService) GetDrives() []string {
	drives := make([]string, 0, 26)
	for _, letter := range "ABCDEFGHIJKLMNOPQRSTUVWXYZ" {
		p := string(letter) + ":\\"
		if _, err := os.Stat(p); err == nil {
			drives = append(drives, p)
		}
	}
	return drives
}
