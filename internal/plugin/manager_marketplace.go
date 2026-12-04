package plugin

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	pkgerrors "github.com/a508729728-maker/trace-local-ai/internal/errors"
)

// ==================== 商城集成 ====================

// marketplaceReadyWait 健康检查等待商城客户端配置完成的上限。
// 启动时 UI 可能早于后台初始化调用健康检查，短暂等待可避免误报"未配置"。
const marketplaceReadyWait = 3 * time.Second

// SetMarketplaceConfig 配置商城客户端
// baseURL: 商城 API 地址（如 https://shop.example.com）
// cacheDir: 本地缓存目录（存储公钥等），为空则使用 plugins 目录下的 marketplace 子目录
func (m *Manager) SetMarketplaceConfig(baseURL string, cacheDir string) {
	if cacheDir == "" {
		cacheDir = filepath.Join(m.configManager.pluginsDir, "..", "marketplace")
	}
	client := NewMarketplaceClient(baseURL, cacheDir, m.logger)

	m.marketplaceMu.Lock()
	m.marketplaceURL = baseURL
	m.marketplaceCacheDir = cacheDir
	m.marketplaceClient = client
	m.marketplaceMu.Unlock()

	// 就绪信号：唤醒可能在等待的启动期健康检查（只会关闭一次）
	m.marketplaceReadyOnce.Do(func() {
		if m.marketplaceReady != nil {
			close(m.marketplaceReady)
		}
	})
	m.logger.Infof("[Marketplace] Configured: baseURL=%s, cacheDir=%s", baseURL, cacheDir)
}

// GetMarketplaceURL 获取商城地址
func (m *Manager) GetMarketplaceURL() string {
	m.marketplaceMu.RLock()
	defer m.marketplaceMu.RUnlock()
	return m.marketplaceURL
}

// marketplaceCacheDirOrDefault 线程安全读取商城缓存目录
func (m *Manager) marketplaceCacheDirOrDefault() string {
	m.marketplaceMu.RLock()
	defer m.marketplaceMu.RUnlock()
	return m.marketplaceCacheDir
}

// marketplaceClientOrNil 线程安全地读取商城客户端（后台初始化写入 / UI 协程读取）
func (m *Manager) marketplaceClientOrNil() *MarketplaceClient {
	m.marketplaceMu.RLock()
	defer m.marketplaceMu.RUnlock()
	return m.marketplaceClient
}

// UpdatePackageVerifier 返回主程序更新包的 Ed25519 验签闭包（D-SEC-001，供 app.UpdateService 注入）。
// 闭包在每次调用时实时解析当前商城客户端（client 可能后台异步创建/重建），
// 复用其 TOFU 公钥固定（首次获取即缓存公钥与指纹）与验签能力；client 未就绪时返回可读错误。
func (m *Manager) UpdatePackageVerifier() func(zipPath string, signatureBase64 string) error {
	return func(zipPath string, signatureBase64 string) error {
		client := m.marketplaceClientOrNil()
		if client == nil {
			return fmt.Errorf("商城客户端未就绪，无法验证更新包签名")
		}
		return client.VerifySignature(zipPath, signatureBase64)
	}
}

// waitMarketplaceClient 等待商城客户端配置完成（最多 marketplaceReadyWait）。
// 启动期 UI 早于后台初始化时不再直接报"未配置"，而是短暂等待就绪信号。
func (m *Manager) waitMarketplaceClient() *MarketplaceClient {
	if c := m.marketplaceClientOrNil(); c != nil {
		return c
	}
	ready := m.marketplaceReady
	if ready == nil {
		return nil
	}
	select {
	case <-ready:
	case <-time.After(marketplaceReadyWait):
		return nil
	}
	return m.marketplaceClientOrNil()
}

// UploadLogBundle 上传日志排障包到商城（POST /api/logs/upload）。
// 自动读取持久化的商城登录 token：已登录 → 关联 user_id（可传插件日志、≤20MB）；
// 未登录 → 匿名上传（服务端仅接受主程序日志且压缩后 < 2MB）。
// clientID 为客户端本地随机标识（X-Client-Id），不含任何个人信息。
func (m *Manager) UploadLogBundle(manifest []byte, zipPath, clientID string) (*LogUploadAck, error) {
	client := m.marketplaceClientOrNil()
	if client == nil {
		return nil, pkgerrors.NewUserFacing(fmt.Errorf("云端商城未配置，无法上传日志"))
	}
	token := m.getStoreTokenAutoRefresh()
	return client.UploadLogBundle(manifest, zipPath, clientID, token)
}

// CheckMarketplaceHealth 检查商城服务健康状态并执行版本协商（3-13）
// 服务不可达时返回 Reachable=false，不返回错误，调用方可直接展示状态。
func (m *Manager) CheckMarketplaceHealth() *MarketplaceHealthStatus {
	// 启动期 UI 可能早于后台初始化：先等待客户端配置就绪，避免误报"未配置"噪音
	client := m.waitMarketplaceClient()
	if client == nil {
		if !m.IsMarketplaceConfigured() {
			// 未同意全局隐私 / 尚未配置：属于预期状态，降为 Debug 不刷屏
			m.logger.Debugf("[Marketplace] Client not configured yet, health check skipped")
		}
		return &MarketplaceHealthStatus{
			Reachable:        false,
			ClientAPIVersion: MinMarketplaceAPIVersion,
			Message:          "商城正在初始化，请稍后重试",
		}
	}
	return client.NegotiateVersion()
}

// IsMarketplaceConfigured 商城客户端是否已完成配置（供 UI 判断「初始化中」与「未配置」）
func (m *Manager) IsMarketplaceConfigured() bool {
	return m.marketplaceClientOrNil() != nil
}

// releasePluginContext 释放插件上下文持有的日志文件句柄（Windows 文件锁修复）
// PluginEntry.Ctx 的 logger 持续占用插件目录下 runtime_cache/logs 的日志文件，
// 不释放时对插件目录执行 rename/RemoveAll 会报 "Access is denied"，且 renameDirRetry 重试无效
// （句柄未释放时重试不会自动恢复）。升级/回滚/替换插件目录前必须调用，
// 行为与 UnloadPlugin 中的 entry.Ctx.Close() 保持一致，对所有插件类型通用。
func (m *Manager) releasePluginContext(pluginID string) {
	if ctx := m.registry.TakeCtx(pluginID); ctx != nil {
		ctx.Close()
		m.logger.Infof("[Plugin] Released plugin context (log file handle) for %s", pluginID)
	}
}

// ==================== 商城登录态（1-10） ====================

// StoreLoginStatus 商城登录状态
type StoreLoginStatus struct {
	LoggedIn bool   `json:"loggedIn"`
	Username string `json:"username"`
}

// StoreLogin 登录商城并持久化 token（AES 加密存储）
func (m *Manager) StoreLogin(username, password string) (*StoreLoginStatus, error) {
	client := m.marketplaceClientOrNil()
	if client == nil {
		return nil, fmt.Errorf("商城客户端未配置，请先设置商城地址")
	}
	result, err := client.Login(username, password)
	if err != nil {
		return nil, err
	}
	mgr := m.configManager.GetAppConfigManager()
	if mgr == nil {
		return nil, fmt.Errorf("全局配置管理器未初始化")
	}
	if err := mgr.SetStoreAuth(result.Username, result.Token, result.RefreshToken); err != nil {
		return nil, fmt.Errorf("保存商城登录态失败: %w", err)
	}
	m.logger.Infof("[Marketplace] Store login success, token persisted: user=%s", result.Username)
	return &StoreLoginStatus{LoggedIn: true, Username: result.Username}, nil
}

// StoreRegister 注册商城账号并持久化登录态（注册成功服务端直接返回 token）
// 与 StoreLogin 同构：注册成功即视为已登录，token 落盘供付费插件安装鉴权。
func (m *Manager) StoreRegister(username, password, nickname string) (*StoreLoginStatus, error) {
	client := m.marketplaceClientOrNil()
	if client == nil {
		return nil, fmt.Errorf("商城客户端未配置，请先设置商城地址")
	}
	result, err := client.Register(username, password, nickname)
	if err != nil {
		return nil, err
	}
	mgr := m.configManager.GetAppConfigManager()
	if mgr == nil {
		m.logger.Errorf("[Marketplace] Store register failed (technical detail): app config manager not initialized")
		code := pkgerrors.ErrConfigWriteFail
		return nil, pkgerrors.WrapWithCode(fmt.Errorf("%s", pkgerrors.ErrorMessage(code)), code)
	}
	if err := mgr.SetStoreAuth(result.Username, result.Token, result.RefreshToken); err != nil {
		// 登录态持久化失败：技术细节只入日志，用户侧统一 10103（写入失败检查磁盘/权限）
		m.logger.Errorf("[Marketplace] Store register save auth failed (technical detail): %v", err)
		code := pkgerrors.ErrConfigWriteFail
		return nil, pkgerrors.WrapWithCode(fmt.Errorf("%s", pkgerrors.ErrorMessage(code)), code)
	}
	m.logger.Infof("[Marketplace] Store register success, token persisted: user=%s", result.Username)
	return &StoreLoginStatus{LoggedIn: true, Username: result.Username}, nil
}

// SyncStoreAuth 同步商城登录态（网页端 iframe 内登录后，把 token 同步持久化到桌面端）
// 与 StoreLogin 不同：不走密码登录，直接信任网页端已获取的 token
// 供付费插件安装鉴权（InstallFromMarketplace 需要 authToken）
// 注意：该路径拿不到 refresh_token，token 过期后需用户在网页端重新登录再同步
func (m *Manager) SyncStoreAuth(username, token string) error {
	if username == "" || token == "" {
		return pkgerrors.NewUserFacing(fmt.Errorf("用户名或 token 不能为空"))
	}
	mgr := m.configManager.GetAppConfigManager()
	if mgr == nil {
		m.logger.Errorf("[Marketplace] SyncStoreAuth failed (technical detail): app config manager not initialized")
		code := pkgerrors.ErrConfigWriteFail
		return pkgerrors.WrapWithCode(fmt.Errorf("%s", pkgerrors.ErrorMessage(code)), code)
	}
	if err := mgr.SetStoreAuth(username, token, ""); err != nil {
		// 登录态持久化失败：技术细节只入日志，用户侧统一 10103
		m.logger.Errorf("[Marketplace] SyncStoreAuth save auth failed (technical detail): %v", err)
		code := pkgerrors.ErrConfigWriteFail
		return pkgerrors.WrapWithCode(fmt.Errorf("%s", pkgerrors.ErrorMessage(code)), code)
	}
	m.logger.Infof("[Marketplace] Store auth synced from web, token persisted: user=%s", username)
	return nil
}

// StoreLogout 登出商城并清除持久化 token
func (m *Manager) StoreLogout() error {
	mgr := m.configManager.GetAppConfigManager()
	if mgr == nil {
		return nil
	}
	if err := mgr.ClearStoreAuth(); err != nil {
		// 登录态清除失败：技术细节只入日志，用户侧统一 10103
		m.logger.Errorf("[Marketplace] Store logout clear auth failed (technical detail): %v", err)
		code := pkgerrors.ErrConfigWriteFail
		return pkgerrors.WrapWithCode(fmt.Errorf("%s", pkgerrors.ErrorMessage(code)), code)
	}
	m.logger.Infof("[Marketplace] Store logout, token cleared")
	return nil
}

// GetStoreLoginStatus 获取商城登录状态
func (m *Manager) GetStoreLoginStatus() StoreLoginStatus {
	mgr := m.configManager.GetAppConfigManager()
	if mgr == nil {
		return StoreLoginStatus{}
	}
	username := mgr.GetStoreUsername()
	if username == "" {
		return StoreLoginStatus{}
	}
	// access token 已过期且没有 refresh_token（旧版本登录态或续期失败残留）：
	// 不再报告"已登录"，避免 UI 状态与实际鉴权能力脱节（有 refresh_token 时
	// 静默续期可自行恢复，仍视为已登录）
	if token := mgr.GetStoreToken(); token != "" {
		if exp, ok := jwtExpiry(token); ok && time.Until(exp) <= 0 && mgr.GetStoreRefreshToken() == "" {
			return StoreLoginStatus{}
		}
	}
	return StoreLoginStatus{LoggedIn: true, Username: username}
}

// VerifyInstalledLicenses 校验所有已安装的云端付费插件许可证
// 返回被撤销/失效的插件列表（1-10：安装后/启动时调用，撤销后插件不自动禁用，交由上层提示）
func (m *Manager) VerifyInstalledLicenses() ([]LicenseStatus, error) {
	client := m.marketplaceClientOrNil()
	if client == nil {
		return nil, nil
	}
	mgr := m.configManager.GetAppConfigManager()
	if mgr == nil {
		return nil, nil
	}
	token := m.getStoreTokenAutoRefresh()
	if token == "" {
		return nil, nil // 未登录，无法校验
	}

	var paidIDs []struct{ PluginID string }
	allPlugins := m.registry.ListAll()
	for _, entry := range allPlugins {
		if entry.Info == nil {
			continue
		}
		paidIDs = append(paidIDs, struct{ PluginID string }{PluginID: entry.Info.ID})
	}
	if len(paidIDs) == 0 {
		return nil, nil
	}

	resp, err := client.VerifyLicense(token, paidIDs)
	if err != nil {
		return nil, err
	}

	var invalid []LicenseStatus
	for _, st := range resp.Results {
		if st.Status != "valid" && st.Status != "unknown" {
			invalid = append(invalid, st)
		}
	}
	if len(invalid) > 0 {
		m.logger.Warnf("[Marketplace] %d installed plugin(s) have invalid license", len(invalid))
	}
	return invalid, nil
}

// storeRefreshMu 序列化 refresh_token 续期：服务端轮转会立即作废旧 refresh_token，
// 并发续期会让后者触发重放检测、吊销该用户全部会话
var storeRefreshMu sync.Mutex

// jwtExpiry 解析 JWT payload 的 exp（秒级 Unix 时间戳）。
// 仅读取自身持久化 token 的过期时间用于触发提前续期，不验签（签名由服务端校验）。
func jwtExpiry(token string) (time.Time, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return time.Time{}, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return time.Time{}, false
	}
	var claims struct {
		Exp int64 `json:"exp"`
	}
	if json.Unmarshal(raw, &claims) != nil || claims.Exp <= 0 {
		return time.Time{}, false
	}
	return time.Unix(claims.Exp, 0), true
}

// getStoreTokenAutoRefresh 返回可用的商城 access token（D-BIZ-001）：
// token 剩余有效期 > 60s 时直接返回；已过期或无法解析时用持久化的 refresh_token
// 静默续期并落盘新 token 对；服务端明确拒绝续期时清除登录态返回空串（上层按
// 未登录处理），网络等瞬时故障保留原 token 走原有 401 提示路径，避免误登出。
func (m *Manager) getStoreTokenAutoRefresh() string {
	mgr := m.configManager.GetAppConfigManager()
	if mgr == nil {
		return ""
	}
	token := mgr.GetStoreToken()
	if token == "" {
		return ""
	}
	if exp, ok := jwtExpiry(token); ok && time.Until(exp) > 60*time.Second {
		return token
	}
	refresh := mgr.GetStoreRefreshToken()
	if refresh == "" {
		// 旧版本登录态无 refresh_token：维持旧行为，由 401 引导用户重新登录
		return token
	}

	storeRefreshMu.Lock()
	defer storeRefreshMu.Unlock()
	// 双检：等锁期间可能已被其他协程续期
	if current := mgr.GetStoreToken(); current != "" {
		if exp, ok := jwtExpiry(current); ok && time.Until(exp) > 60*time.Second {
			return current
		}
	}

	client := m.marketplaceClientOrNil()
	if client == nil {
		return token
	}
	return m.refreshStoreTokenLocked(client)
}

// forceRefreshStoreToken 强制用 refresh_token 续期一次，不检查本地 JWT 是否临近过期。
// 适用场景：服务端已判定 401（token 被吊销/时钟偏差），但本地 exp 仍显示有效，
// getStoreTokenAutoRefresh 会直接返回旧 token，导致重试仍然 401。
// 返回空串表示无法续期（未登录 / 续期被服务端明确拒绝）。
func (m *Manager) forceRefreshStoreToken() string {
	mgr := m.configManager.GetAppConfigManager()
	if mgr == nil || mgr.GetStoreRefreshToken() == "" {
		return ""
	}
	client := m.marketplaceClientOrNil()
	if client == nil {
		return ""
	}
	storeRefreshMu.Lock()
	defer storeRefreshMu.Unlock()
	return m.refreshStoreTokenLocked(client)
}

// refreshStoreTokenLocked 执行一次续期并落盘；调用方必须持有 storeRefreshMu。
func (m *Manager) refreshStoreTokenLocked(client *MarketplaceClient) string {
	mgr := m.configManager.GetAppConfigManager()
	if mgr == nil {
		return ""
	}
	refresh := mgr.GetStoreRefreshToken()
	if refresh == "" {
		return mgr.GetStoreToken()
	}
	result, err := client.Refresh(refresh)
	if err != nil {
		if errors.Is(err, ErrStoreRefreshRejected) {
			m.logger.Warnf("[Marketplace] Refresh token rejected, clearing store login state")
			if clearErr := mgr.ClearStoreAuth(); clearErr != nil {
				m.logger.Errorf("[Marketplace] Clear store auth after refresh rejection: %v", clearErr)
			}
			return ""
		}
		// 瞬时故障（网络/服务不可达）：保留登录态，本次按无续期处理
		m.logger.Warnf("[Marketplace] Store token refresh failed (transient?): %v", err)
		return mgr.GetStoreToken()
	}
	if err := mgr.SetStoreAuth(result.Username, result.Token, result.RefreshToken); err != nil {
		m.logger.Errorf("[Marketplace] Persist refreshed store auth failed: %v", err)
	}
	m.logger.Infof("[Marketplace] Store token refreshed silently: user=%s", result.Username)
	return result.Token
}
