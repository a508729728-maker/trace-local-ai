package app

import "github.com/a508729728-maker/trace-local-ai/internal/kernel"

// PrivacyService 隐私政策授权服务 Wails 绑定（合规：全局首次同意 + 分项 opt-in）
type PrivacyService struct {
	k *kernel.Kernel
}

// NewPrivacyService 创建隐私服务
func NewPrivacyService(k *kernel.Kernel) *PrivacyService {
	return &PrivacyService{k: k}
}

// PrivacyPolicyURL 线上完整隐私政策网页（用户可点击跳转阅读）
const PrivacyPolicyURL = "https://chajian.hechugui.top/yinsi/260816.html"

// PrivacyStatus 隐私授权状态（前端首次启动与分项弹窗使用）
type PrivacyStatus struct {
	GlobalConsented bool   `json:"global_consented"` // 是否已完成全局隐私政策同意
	AIConsented     bool   `json:"ai_consented"`     // AI 分项授权是否已同意
	StoreConsented  bool   `json:"store_consented"`  // 插件商城分项授权是否已同意
	PolicyVersion   string `json:"policy_version"`   // 当前隐私政策版本
	PolicyURL       string `json:"policy_url"`       // 线上完整隐私政策链接
	// Declined 用户明确拒绝过隐私政策（受限模式：不扫描/不索引/不加载插件）
	Declined bool `json:"declined"`
	// Restricted 当前处于受限模式（= 未同意，含首次启动未选择与明确拒绝两种）
	Restricted bool `json:"restricted"`
}

// GetStatus 获取隐私授权状态
func (s *PrivacyService) GetStatus() PrivacyStatus {
	consented := s.k.IsGlobalPrivacyConsented()
	return PrivacyStatus{
		GlobalConsented: consented,
		AIConsented:     s.k.IsFeatureConsented("ai"),
		StoreConsented:  s.k.IsFeatureConsented("store"),
		PolicyVersion:   "1.0",
		PolicyURL:       PrivacyPolicyURL,
		Declined:        s.k.IsPrivacyDeclined(),
		Restricted:      !consented,
	}
}

// ConsentGlobal 记录全局隐私政策同意（解锁联网/AI/商城能力）。
// 兼容旧绑定：内部委托 AcceptAgreement，会一并开闸启动后端的扫描/索引任务。
func (s *PrivacyService) ConsentGlobal(version string) error {
	return s.AcceptAgreement(version)
}

// AcceptAgreement 同意隐私政策：持久化同意 → 开闸 → 启动挂起的插件/监控/索引任务
func (s *PrivacyService) AcceptAgreement(version string) error {
	return s.k.AcceptPrivacyAgreement(version)
}

// DeclineAgreement 拒绝隐私政策：仅标记状态进入受限模式，不退出主程序、不启动任何扫描
func (s *PrivacyService) DeclineAgreement() error {
	return s.k.DeclinePrivacyAgreement()
}

// ConsentFeature 记录分项授权同意（feature: "ai"/"store"）
func (s *PrivacyService) ConsentFeature(feature string) error {
	return s.k.ConsentPrivacyFeature(feature)
}
