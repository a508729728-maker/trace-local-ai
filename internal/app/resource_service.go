package app

import (
	"encoding/json"
	"fmt"

	pkgerrors "github.com/a508729728-maker/trace-local-ai/internal/errors"
	"github.com/a508729728-maker/trace-local-ai/internal/config"
	"github.com/a508729728-maker/trace-local-ai/internal/kernel"
	"github.com/a508729728-maker/trace-local-ai/internal/sysload"
)

// ResourceService 全局资源调度接口（Wails 绑定）。
//
// 该服务属于主程序，不依赖任何插件是否安装/运行：读取与切换资源模式、
// 查询当前调度档位，均由内核持有的全局调度中心提供。
type ResourceService struct {
	k  *kernel.Kernel
	cm *config.AppConfigManager
}

// NewResourceService 创建全局资源调度服务。
func NewResourceService(k *kernel.Kernel) *ResourceService {
	return &ResourceService{k: k, cm: k.GetAppConfigManager()}
}

// resourceStatus 前端消费的状态结构（JSON 字符串返回，避免额外的模型绑定）。
type resourceStatus struct {
	Mode       string  `json:"mode"`
	Gear       string  `json:"gear"`
	GearReason string  `json:"gear_reason"`
	Ceiling    float64 `json:"ceiling"`
}

// GetStatus 返回全局资源模式与当前调度档位。
func (s *ResourceService) GetStatus() string {
	return s.statusJSON()
}

// SetMode 切换全局资源模式：校验 → 持久化 → 驱动全局调度中心 → 下发插件。
func (s *ResourceService) SetMode(mode string) (string, error) {
	parsed, ok := sysload.ParsePowerModeStrict(mode)
	if !ok {
		return "", pkgerrors.NewUserFacing(fmt.Errorf("无效的资源模式，请重新选择"))
	}
	if s.cm != nil {
		if err := s.cm.SetResourceMode(string(parsed)); err != nil {
			s.k.GetLogger().Warnf("[Resource] save resource mode failed: %v", err)
			return "", pkgerrors.NewUserFacing(fmt.Errorf("保存资源模式失败，请稍后重试"))
		}
	}
	if g := s.k.GetResourceGovernor(); g != nil {
		g.SetMode(parsed)
	}
	return s.statusJSON(), nil
}

func (s *ResourceService) statusJSON() string {
	st := resourceStatus{
		Mode:       string(sysload.PowerModeBalanced),
		Gear:       "init",
		GearReason: "init",
	}
	if g := s.k.GetResourceGovernor(); g != nil {
		st.Mode = string(g.Mode())
		st.Ceiling = g.EffectiveCeiling()
		// 未启动（如隐私政策尚未同意）时档位保持初始化态，不伪装成"均衡调度"
		if g.Running() {
			b := g.Budget()
			st.Gear = b.Gear.String()
			st.GearReason = b.Reason
			if st.GearReason == "" {
				st.GearReason = "init"
			}
		}
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return `{"mode":"balanced","gear":"normal","gear_reason":"init"}`
	}
	return string(raw)
}
