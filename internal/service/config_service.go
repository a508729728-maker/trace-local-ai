package service

import (
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/repository"
)

// ConfigService 配置服务
type ConfigService struct {
	repo *repository.ConfigRepo
	data *model.AppConfig
	mu   sync.RWMutex
	// heatEnabler 热度开启回调（kernel 注入 HeatService.Enable）：
	// 用户在设置里打开"文件热度"后立即加载历史并启动落盘协程，无需重启软件。
	heatEnabler func()
}

// NewConfigService 创建配置服务实例
func NewConfigService(repo *repository.ConfigRepo) *ConfigService {
	// 加载配置
	data, err := repo.Load()
	if err != nil {
		// 使用默认配置
		data = model.NewDefaultAppConfig()
	}

	return &ConfigService{
		repo: repo,
		data: data,
	}
}

// Get 获取配置项
func (s *ConfigService) Get(key string) (interface{}, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	// 根据 key 获取对应配置
	switch key {
	case "first_run":
		return s.data.FirstRun, nil
	case "index_paths":
		return s.data.IndexPaths, nil
	case "index_strategy":
		return s.data.IndexStrategy, nil
	case "thread_count":
		return s.data.ThreadCount, nil
	case "database":
		return s.data.Database, nil
	case "watcher_enabled":
		return s.data.WatcherEnabled, nil
	case "watcher_interval":
		return s.data.WatcherInterval, nil
	case "watcher_paths":
		// 2-17: 切片深拷贝，避免外部修改共享底层数组
		paths := make([]string, len(s.data.WatcherPaths))
		copy(paths, s.data.WatcherPaths)
		return paths, nil
	case "watcher_excludes":
		// 切片深拷贝，避免外部修改共享底层数组
		rules := make([]string, len(s.data.WatcherExcludes))
		copy(rules, s.data.WatcherExcludes)
		return rules, nil
	case "hybrid_search":
		return s.data.HybridSearch, nil
	case "search_result_bias":
		if s.data.SearchResultBias == nil {
			return model.DefaultResultBiasConfig(), nil
		}
		return s.data.SearchResultBias.Normalize(), nil
	case "auto_analyze":
		return s.data.AutoAnalyze, nil
	case "index_checkpoint_path":
		return s.data.IndexCheckpointPath, nil
	case "index_checkpoint_count":
		return s.data.IndexCheckpointCount, nil
	case "index_checkpoints":
		// 盘级索引断点（深拷贝，防止外部修改共享底层数据）
		if s.data.IndexCheckpoints == nil {
			return nil, nil
		}
		cp := make(map[string]string, len(s.data.IndexCheckpoints))
		for k, v := range s.data.IndexCheckpoints {
			cp[k] = v
		}
		return cp, nil
	case "config_version":
		return s.data.ConfigVersion, nil
	case "stream":
		return s.data.Stream, nil
	case "close_behavior":
		// 关闭行为偏好（"exit"/"tray"/""）：未注册时 Get 恒返回 nil，
		// 导致「记住选择」重启后失效、每次退出都弹确认框。
		return s.data.CloseBehavior, nil
	case "notify":
		return s.data.Notify.Normalize(), nil
	default:
		return nil, nil
	}
}

// Set 设置配置项
func (s *ConfigService) Set(key string, value interface{}) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	// 根据 key 设置对应配置
	switch key {
	case "first_run":
		if v, ok := value.(bool); ok {
			s.data.FirstRun = v
		}
	case "index_paths":
		if v, ok := value.(model.IndexPathConfig); ok {
			s.data.IndexPaths = v
		}
	case "index_strategy":
		if v, ok := value.(string); ok {
			s.data.IndexStrategy = v
		}
	case "thread_count":
		if v, ok := value.(int); ok {
			s.data.ThreadCount = v
		}
	case "database":
		if v, ok := value.(model.DatabaseConfig); ok {
			s.data.Database = v
		}
	case "watcher_enabled":
		if v, ok := value.(bool); ok {
			s.data.WatcherEnabled = v
		}
	case "watcher_interval":
		if v, ok := value.(int); ok {
			s.data.WatcherInterval = v
		}
	case "watcher_paths":
		if v, ok := toStringSlice(value); ok {
			s.data.WatcherPaths = v
		}
	case "watcher_excludes":
		if v, ok := toStringSlice(value); ok {
			s.data.WatcherExcludes = v
		}
	case "hybrid_search":
		if v, ok := value.(model.HybridConfig); ok {
			s.data.HybridSearch = v
		}
	case "auto_analyze":
		if v, ok := value.(bool); ok {
			s.data.AutoAnalyze = v
		}
	case "index_checkpoint_path":
		if v, ok := value.(string); ok {
			s.data.IndexCheckpointPath = v
		}
	case "index_checkpoint_count":
		if v, ok := value.(int); ok {
			s.data.IndexCheckpointCount = v
		}
	case "index_checkpoints":
		if v, ok := value.(map[string]string); ok {
			if v == nil {
				s.data.IndexCheckpoints = nil
			} else {
				// 深拷贝存储，防止调用方后续修改 map 影响已保存配置
				cp := make(map[string]string, len(v))
				for k, vv := range v {
					cp[k] = vv
				}
				s.data.IndexCheckpoints = cp
			}
		}
	case "config_version":
		if v, ok := value.(int); ok {
			s.data.ConfigVersion = v
		}
	case "stream":
		if v, ok := value.(model.StreamConfig); ok {
			s.data.Stream = v
		}
	case "close_behavior":
		// 仅接受 "exit"/"tray"/""，非法值按「每次询问」处理，避免脏数据导致退出流程异常
		if v, ok := value.(string); ok {
			switch v {
			case "exit", "tray":
				s.data.CloseBehavior = v
			default:
				s.data.CloseBehavior = ""
			}
		}
	case "notify":
		if v, ok := value.(model.NotifySettings); ok {
			v.Initialized = true
			s.data.Notify = v.Normalize()
		}
	}

	return s.safeSave()
}

// Save 保存配置（外部直接调用入口，线程安全）
func (s *ConfigService) Save() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.safeSave()
}

// safeSave 内部保存方法（调用方必须已持有锁）
func (s *ConfigService) safeSave() error {
	return s.repo.Save(s.data)
}

// toStringSlice 归一化字符串数组配置值：
// Wails 绑定传入 interface{} 时 JSON 解码结果为 []interface{}，内部调用则为 []string，
// 统一转换为 []string，避免因类型断言不中而静默丢弃配置（如监控排除规则）。
func toStringSlice(value interface{}) ([]string, bool) {
	switch v := value.(type) {
	case []string:
		return v, true
	case []interface{}:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if str, ok := item.(string); ok {
				out = append(out, str)
			}
		}
		return out, true
	}
	return nil, false
}

// GetAll 获取所有配置（2-17: 返回深拷贝，防止外部并发修改内部状态）
func (s *ConfigService) GetAll() *model.AppConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()

	copied := &model.AppConfig{}
	if data, err := json.Marshal(s.data); err == nil {
		if err := json.Unmarshal(data, copied); err == nil {
			return copied
		}
	}
	// 序列化失败时退回内部指针（理论不可达）
	return s.data
}

// GetBool 获取布尔值配置（带默认值）
func (s *ConfigService) GetBool(key string, defaultVal bool) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()

	switch key {
	case "first_run":
		return s.data.FirstRun
	case "watcher_enabled":
		return s.data.WatcherEnabled
	default:
		return defaultVal
	}
}

// GetHybridConfig 获取混合搜索配置
// 短查询优化（MinSemanticQueryLen）在老版本配置文件中可能缺失（反序列化为 0），
// 这里统一按默认值 2 兜底（仅 1 字符/纯标点跳过语义），保证升级后优化立即生效。
// 历史值 5 由 MigrateConfig 的 v3 迁移改写，见 configVersionSemanticThresholdV2。
// P3-9：FusionMode 老版本配置缺失时统一归一为 "rrf"（RRF 融合主链默认），
// 用户无需配置即可平滑演进到新融合算法；如需传统加权融合可在配置界面切换。
func (s *ConfigService) GetHybridConfig() model.HybridConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	hc := s.data.HybridSearch
	if hc.MinSemanticQueryLen <= 0 {
		hc.MinSemanticQueryLen = 2
	}
	if hc.FusionMode == "" {
		hc.FusionMode = "rrf"
	}
	// C2/C3：负值无意义（负权重会反向压制），统一收敛为 0（= 关闭该路/不按比例剪枝）。
	// 默认值由 MigrateConfig v4 与 NewDefaultAppConfig 写入，这里不做"0→默认"改写，
	// 以免用户显式关闭后每次读取又被覆盖。
	if hc.FilenameTierGamma < 0 {
		hc.FilenameTierGamma = 0
	}
	if hc.SemanticRelativeRatio < 0 {
		hc.SemanticRelativeRatio = 0
	}
	// 相关性熔断阈值：<=0（老配置/未配置）统一按默认 0.45 兜底，保证升级即生效。
	if hc.RelevanceGateScore <= 0 {
		hc.RelevanceGateScore = model.DefaultRelevanceGateScore
	}
	return hc
}

// SetHybridConfig 设置混合搜索配置
func (s *ConfigService) SetHybridConfig(hc model.HybridConfig) error {
	s.mu.Lock()
	s.data.HybridSearch = hc
	defer s.mu.Unlock()
	return s.safeSave()
}

// GetHeatConfig 获取搜索热度配置（老配置文件缺该节点时按默认值兜底，默认关闭）
func (s *ConfigService) GetHeatConfig() model.HeatConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.data.SearchHeat.Normalize()
}

// SetHeatConfig 设置搜索热度配置
func (s *ConfigService) SetHeatConfig(hc model.HeatConfig) error {
	s.mu.Lock()
	s.data.SearchHeat = hc
	defer s.mu.Unlock()
	return s.safeSave()
}

// GetResultBiasConfig 获取文件级隐式反馈重排配置（老配置缺节点时按默认开启兜底）。
func (s *ConfigService) GetResultBiasConfig() model.ResultBiasConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.data.SearchResultBias == nil {
		return model.DefaultResultBiasConfig()
	}
	return s.data.SearchResultBias.Normalize()
}

// SetResultBiasConfig 设置文件级隐式反馈重排配置（持久化；关闭后立即回到接入前行为）。
func (s *ConfigService) SetResultBiasConfig(cfg model.ResultBiasConfig) error {
	normalized := cfg.Normalize()
	s.mu.Lock()
	s.data.SearchResultBias = &normalized
	s.mu.Unlock()
	return s.safeSave()
}

// SetHeatEnabler 注入热度开启回调（kernel 初始化时注入 HeatService.Enable）
func (s *ConfigService) SetHeatEnabler(fn func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.heatEnabler = fn
}

// GetHeatEnabled 文件热度开关状态（冷热分离阶段的用户开关，默认关闭）
func (s *ConfigService) GetHeatEnabled() bool {
	return s.GetHeatConfig().Enabled
}

// SetHeatEnabled 设置文件热度开关（持久化）。
// 开启时立即触发回调启动热度服务：历史曝光/打开记录会被加载，
// 热清单随即可供智能工坊拉取（冷热双表据此迁移）；关闭时仅落盘，重启后生效。
func (s *ConfigService) SetHeatEnabled(enabled bool) error {
	hc := s.GetHeatConfig()
	hc.Enabled = enabled
	if err := s.SetHeatConfig(hc); err != nil {
		return err
	}
	if enabled {
		s.mu.RLock()
		enabler := s.heatEnabler
		s.mu.RUnlock()
		if enabler != nil {
			enabler()
		}
	}
	return nil
}

// GetAIConsent 获取 AI 使用条款同意状态
func (s *ConfigService) GetAIConsent() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.data.AIConsent
}

// SetAIConsent 设置 AI 使用条款同意状态
func (s *ConfigService) SetAIConsent(consent bool) error {
	s.mu.Lock()
	s.data.AIConsent = consent
	defer s.mu.Unlock()
	return s.safeSave()
}

// GetBriefingEnabled 获取「在消息中心展示每日简报」开关。
// 默认关闭（false），用户可在「设置 → 通知」中手动开启。
func (s *ConfigService) GetBriefingEnabled() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.data.BriefingEnabled
}

// SetBriefingEnabled 设置「展示每日简报」开关
func (s *ConfigService) SetBriefingEnabled(enabled bool) error {
	s.mu.Lock()
	s.data.BriefingEnabled = enabled
	defer s.mu.Unlock()
	return s.safeSave()
}

// GetNotifySettings 获取通知中心设置（老配置自动补齐默认值，不写盘）。
func (s *ConfigService) GetNotifySettings() model.NotifySettings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.data.Notify.Normalize()
}

// SetNotifySettings 保存通知中心设置并立即生效。
func (s *ConfigService) SetNotifySettings(settings model.NotifySettings) error {
	s.mu.Lock()
	settings.Initialized = true
	s.data.Notify = settings.Normalize()
	defer s.mu.Unlock()
	return s.safeSave()
}

// GetPrivacyPolicyVersion 获取已同意的隐私政策版本（空字符串=尚未全局同意）
func (s *ConfigService) GetPrivacyPolicyVersion() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.data.PrivacyPolicyVersion
}

// IsPrivacyFeatureConsented 判断分项授权是否已同意（feature: "ai"/"store"）
func (s *ConfigService) IsPrivacyFeatureConsented(feature string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	switch feature {
	case "ai":
		return s.data.PrivacyAIConsentedAt > 0
	case "store":
		return s.data.PrivacyStoreConsentedAt > 0
	}
	return false
}

// IsPrivacyDeclined 用户是否明确拒绝过全局隐私政策（拒绝后进入受限模式）
func (s *ConfigService) IsPrivacyDeclined() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.data.PrivacyDeclinedAt > 0
}

// MarkPrivacyDeclined 记录用户拒绝全局隐私政策（仅标记状态，不退出、不启动扫描）
func (s *ConfigService) MarkPrivacyDeclined() error {
	s.mu.Lock()
	s.data.PrivacyDeclinedAt = time.Now().UnixMilli()
	defer s.mu.Unlock()
	return s.safeSave()
}

// ConsentGlobalPrivacy 记录全局隐私政策同意（含政策版本）
func (s *ConfigService) ConsentGlobalPrivacy(version string) error {
	s.mu.Lock()
	if version == "" {
		version = "1.0"
	}
	s.data.PrivacyPolicyVersion = version
	s.data.PrivacyGlobalConsentedAt = time.Now().UnixMilli()
	// 同意后清除拒绝标记：受限模式解除，避免下次启动又按「曾拒绝」处理
	s.data.PrivacyDeclinedAt = 0
	defer s.mu.Unlock()
	return s.safeSave()
}

// ConsentPrivacyFeature 记录分项授权同意（feature: "ai"/"store"）
func (s *ConfigService) ConsentPrivacyFeature(feature string) error {
	s.mu.Lock()
	switch feature {
	case "ai":
		s.data.PrivacyAIConsentedAt = time.Now().UnixMilli()
	case "store":
		s.data.PrivacyStoreConsentedAt = time.Now().UnixMilli()
	default:
		defer s.mu.Unlock()
		return fmt.Errorf("未知的授权类型: %s", feature)
	}
	defer s.mu.Unlock()
	return s.safeSave()
}

// configVersionSemanticThresholdV2 短查询阈值 5→2 的迁移版本号（P5）。
// 老配置文件里 MinSemanticQueryLen=5 是旧默认值，不清洗的话 2 字专业名词
// （架构/支付/登录）永远走不到语义通道，升级后优化等于没生效。
const configVersionSemanticThresholdV2 = 3

// configVersionRRFTuningV2 RRF 归一/质量闸/档位第三路/精确命中秒回的迁移版本号。
// 老配置缺这些字段（反序列化为 0/false），升级时必须写入新默认值，否则优化等于关闭。
const configVersionRRFTuningV2 = 4

// configVersionRelevanceGate 检索相关性熔断阈值的迁移版本号。
// 老配置缺 RelevanceGateScore（反序列化为 0），不写默认值等于熔断关闭。
const configVersionRelevanceGate = 5

// MigrateConfig 配置版本迁移
func (s *ConfigService) MigrateConfig() {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.data.ConfigVersion < 1 {
		s.data.WatcherEnabled = false
		s.data.ConfigVersion = 1
		_ = s.safeSave()
	}

	// 版本 1→2: 添加流式配置默认值
	if s.data.ConfigVersion < 2 {
		s.data.Stream = model.DefaultStreamConfig()
		s.data.ConfigVersion = 2
		_ = s.safeSave()
	}

	// 版本 2→3（P5）: 短查询阈值旧默认值 5 → 2。
	// 只改写"仍是旧默认值"的配置，用户手动设过的其他值保持不动。
	if s.data.ConfigVersion < configVersionSemanticThresholdV2 {
		if s.data.HybridSearch.MinSemanticQueryLen <= 0 || s.data.HybridSearch.MinSemanticQueryLen == 5 {
			s.data.HybridSearch.MinSemanticQueryLen = 2
		}
		s.data.ConfigVersion = configVersionSemanticThresholdV2
		_ = s.safeSave()
	}

	// 版本 3→4（C1~C7）：RRF 名次归一/相对质量闸/档位第三路/精确命中秒回的新默认值。
	// 老配置文件反序列化后这些字段为 0/false，不清洗的话等于开关全关，优化不生效。
	if s.data.ConfigVersion < configVersionRRFTuningV2 {
		if s.data.HybridSearch.FilenameTierGamma <= 0 {
			s.data.HybridSearch.FilenameTierGamma = model.DefaultFilenameTierGamma
		}
		if s.data.HybridSearch.SemanticRelativeRatio <= 0 {
			s.data.HybridSearch.SemanticRelativeRatio = model.DefaultSemanticRelativeRatio
		}
		s.data.HybridSearch.ExactHitFastReturn = true
		s.data.ConfigVersion = configVersionRRFTuningV2
		_ = s.safeSave()
	}

	// 版本 4→5：检索相关性熔断阈值（Top1 相似度 < 0.45 判定本地未命中）。
	if s.data.ConfigVersion < configVersionRelevanceGate {
		if s.data.HybridSearch.RelevanceGateScore <= 0 {
			s.data.HybridSearch.RelevanceGateScore = model.DefaultRelevanceGateScore
		}
		s.data.ConfigVersion = configVersionRelevanceGate
		_ = s.safeSave()
	}
}

// GetStreamConfig 获取流式对话配置
func (s *ConfigService) GetStreamConfig() model.StreamConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.data.Stream
}
