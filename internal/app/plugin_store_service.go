package app

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/a508729728-maker/trace-local-ai/internal/kernel"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// PluginStoreService 插件商城域服务（P3-2：按域拆分）
// 承载：商城目录 / 安装升级 / 账号登录态 / 首页总览 / 商城健康检查
type PluginStoreService struct {
	pluginBase
}

// NewPluginStoreService 创建插件商城域服务（P3-7 C3：构造注入插件管理器端口）
func NewPluginStoreService(k *kernel.Kernel, pm plugin.PluginManagerPort) *PluginStoreService {
	return &PluginStoreService{pluginBase: pluginBase{k: k, pm: pm}}
}

// GetStoreCatalog 获取插件商城目录
func (s *PluginStoreService) GetStoreCatalog() []*plugin.StoreItem {
	pm, err := s.getPluginManager()
	if err != nil {
		return nil
	}
	return pm.GetStoreCatalog()
}

// InstallFromStore 从商城安装插件
// variant: 分发包变体（full=全量版 / lite=轻量版），空串等价 full
func (s *PluginStoreService) InstallFromStore(pluginID string, variant string) error {
	pm, err := s.getPluginManager()
	if err != nil {
		return err
	}
	return pm.InstallFromStore(pluginID, variant)
}

// UpgradeFromStore 从商城升级已安装插件（覆盖安装，自动读取持久化 token）
// 供商城网页端"升级"桥接调用。
// variant: 分发包变体（full/lite），空串等价 full
func (s *PluginStoreService) UpgradeFromStore(pluginID string, variant string) error {
	pm, err := s.getPluginManager()
	if err != nil {
		return err
	}
	return pm.UpgradeFromStore(pluginID, variant)
}

// ConsumeInstallWarning 取出并清除安装/升级降级提示（P2-2）
// 前端在安装/升级成功后调用；返回空串表示本次无降级（如备份正常、有 .bak 回滚点）。
func (s *PluginStoreService) ConsumeInstallWarning(pluginID string) string {
	pm, err := s.getPluginManager()
	if err != nil {
		return ""
	}
	return pm.ConsumeInstallWarning(pluginID)
}

// StoreLogin 登录商城并持久化 token（1-10）
func (s *PluginStoreService) StoreLogin(username, password string) error {
	pm, err := s.getPluginManager()
	if err != nil {
		return err
	}
	_, err = pm.StoreLogin(username, password)
	return err
}

// StoreRegister 注册商城账号并持久化登录态
// 注册成功后服务端直接返回 token，桌面端自动登录（供付费插件安装鉴权）。
func (s *PluginStoreService) StoreRegister(username, password, nickname string) error {
	pm, err := s.getPluginManager()
	if err != nil {
		return err
	}
	_, err = pm.StoreRegister(username, password, nickname)
	return err
}

// StoreLogout 登出商城并清除 token（1-10）
func (s *PluginStoreService) StoreLogout() error {
	pm, err := s.getPluginManager()
	if err != nil {
		return err
	}
	return pm.StoreLogout()
}

// GetStoreLoginStatus 获取商城登录状态（1-10）
func (s *PluginStoreService) GetStoreLoginStatus() map[string]interface{} {
	pm, err := s.getPluginManager()
	if err != nil {
		return map[string]interface{}{"loggedIn": false, "username": ""}
	}
	st := pm.GetStoreLoginStatus()
	return map[string]interface{}{
		"loggedIn": st.LoggedIn,
		"username": st.Username,
	}
}

// HomeNoticeItem 首页公告项（运营中心配置，桌面端首页搜索框下方展示）
type HomeNoticeItem struct {
	ID              int    `json:"id"`
	Content         string `json:"content"`
	Link            string `json:"link"`
	DisplayPlatform string `json:"display_platform"`
}

// HomeAdItem 首页文字广告项（运营中心配置，桌面端首页搜索框下方展示）
type HomeAdItem struct {
	ID   int    `json:"id"`
	Text string `json:"text"`
	Link string `json:"link"`
}

// HomeOverviewData 首页总览数据（公告 + 文字广告）
type HomeOverviewData struct {
	NoticeBarEnabled bool             `json:"noticeBarEnabled"`
	Notices          []HomeNoticeItem `json:"notices"`
	Ads              []HomeAdItem     `json:"ads"`
}

// GetHomeOverview 获取首页公告与文字广告
// 服务端直连商城接口（Go http client，无浏览器跨域限制），规避 WebView2 跨域 fetch 的不确定性。
// 失败时返回空数据并记录日志，不影响主程序核心功能。
func (s *PluginStoreService) GetHomeOverview() HomeOverviewData {
	pm, err := s.getPluginManager()
	if err != nil {
		return HomeOverviewData{}
	}
	base := pm.GetMarketplaceURL()
	if base == "" {
		base = "https://chajian.hechugui.top"
	}
	apiURL := strings.TrimRight(base, "/") + "/api/home/overview?platform=desktop"

	client := &http.Client{Timeout: 8 * time.Second}
	resp, err := client.Get(apiURL)
	if err != nil {
		if lg := s.k.GetLogger(); lg != nil {
			lg.Warnf("[HomeOverview] 请求首页总览失败: %v", err)
		}
		return HomeOverviewData{}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if lg := s.k.GetLogger(); lg != nil {
			lg.Warnf("[HomeOverview] 首页总览接口非 200: %d", resp.StatusCode)
		}
		return HomeOverviewData{}
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		if lg := s.k.GetLogger(); lg != nil {
			lg.Warnf("[HomeOverview] 读取响应失败: %v", err)
		}
		return HomeOverviewData{}
	}

	var payload struct {
		Success bool             `json:"success"`
		Data    HomeOverviewData `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || !payload.Success {
		if lg := s.k.GetLogger(); lg != nil {
			lg.Warnf("[HomeOverview] 解析响应失败: %v (body=%s)", err, truncateStr(string(body), 120))
		}
		return HomeOverviewData{}
	}
	return payload.Data
}

// truncateStr 截断字符串，用于日志输出避免过长
func truncateStr(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}

// CheckMarketplaceHealth 检查商城服务健康状态并执行版本协商（3-13）
// 返回 {reachable, service, serverVersion, apiVersion, compatible, clientApiVersion, message}
func (s *PluginStoreService) CheckMarketplaceHealth() map[string]interface{} {
	pm, err := s.getPluginManager()
	if err != nil {
		return map[string]interface{}{
			"reachable":        false,
			"compatible":       false,
			"clientApiVersion": plugin.MinMarketplaceAPIVersion,
			"message":          "插件管理器未初始化",
		}
	}
	st := pm.CheckMarketplaceHealth()
	return map[string]interface{}{
		"reachable":        st.Reachable,
		"service":          st.Service,
		"serverVersion":    st.ServerVersion,
		"apiVersion":       st.APIVersion,
		"compatible":       st.Compatible,
		"clientApiVersion": st.ClientAPIVersion,
		"message":          st.Message,
	}
}

// OpenStoreInBrowser 在系统默认浏览器中打开商城地址（WebView iframe 外的独立入口）
func (s *PluginStoreService) OpenStoreInBrowser(url string) error {
	// SEC-008：只允许 http/https，避免渲染层借 file:// 等协议触发本机程序
	target, err := utils.NormalizeHTTPURL(url)
	if err != nil {
		return err
	}
	runtime.BrowserOpenURL(s.k.GetWailsContext(), target)
	return nil
}
