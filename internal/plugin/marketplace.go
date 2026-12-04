package plugin

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// downloadProgressReader 下载进度日志读取器。
// 大插件包（十几 MB 到数百 MB）在网络慢时可能数分钟无任何日志，容易被误判为卡死；
// 这里每 5s 输出一次已读字节数与百分比，只在日志层生效，不改变下载行为。
// onProgress 非空时按字节回调（供安装进度事件使用），由调用方自行节流。
type downloadProgressReader struct {
	r          io.Reader
	total      int64
	read       int64
	lastLog    time.Time
	logf       func(format string, args ...interface{})
	onProgress func(read, total int64)
}

func (p *downloadProgressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.read += int64(n)
	if p.onProgress != nil {
		p.onProgress(p.read, p.total)
	}
	if time.Since(p.lastLog) >= 5*time.Second {
		p.lastLog = time.Now()
		if p.total > 0 {
			p.logf("[Marketplace] Downloading: %d/%d bytes (%.1f%%)", p.read, p.total, float64(p.read)*100/float64(p.total))
		} else {
			p.logf("[Marketplace] Downloading: %d bytes", p.read)
		}
	}
	return n, err
}

// ==================== 商城客户端 ====================

// MarketplacePluginInfo 商城返回的插件信息
type MarketplacePluginInfo struct {
	ID           int64  `json:"id"` // 商城行 id 为数字（如 2），非字符串
	Name         string `json:"name"`
	Version      string `json:"version"`
	Description  string `json:"description"`
	Author       string `json:"author"`
	Category     string `json:"category"`
	Icon         string `json:"icon"`
	PriceType    string `json:"price_type"` // free | paid
	IsBuiltin    int    `json:"is_builtin"` // 商城返回 0/1 数字（MySQL TINYINT）
	InstallCount int    `json:"install_count"`
	// MinSDKVersion 插件所需宿主 SDK 最低版本（P3-9c 协商用；商城未下发时为空串，回退 zip 内 plugin.json 校验）
	MinSDKVersion string `json:"min_sdk_version,omitempty"`
	// Variant 分发包变体（full/lite）；商城未下发时为空串，按全量版处理
	Variant     string `json:"variant,omitempty"`
	VariantName string `json:"variant_name,omitempty"`
	// FileSize 该变体安装包字节数（商城下发，供 UI 展示体积）
	FileSize int64 `json:"file_size,omitempty"`
}

// MarketplaceVersion 商城返回的版本信息
type MarketplaceVersion struct {
	ID           int    `json:"id"`
	Version      string `json:"version"`
	ReleaseNotes string `json:"release_notes"`
	FileSize     int64  `json:"file_size"`
	Downloads    int    `json:"downloads"`
	CreatedAt    string `json:"created_at"`
}

// DownloadResult 下载结果
type DownloadResult struct {
	ZipPath    string // 下载的 zip 文件路径
	PluginDir  string // 解压后的插件目录
	PluginInfo MarketplacePluginInfo
	Version    string
	FileHash   string
	Signature  string
	Variant    string // 本次下载的变体（full/lite，归一化后）
}

// ==================== 商城 API 响应类型 ====================

type apiResponse struct {
	Success bool            `json:"success"`
	Data    json.RawMessage `json:"data"`
	Message string          `json:"message"`
}

type publicKeyData struct {
	Algorithm   string `json:"algorithm"`
	PublicKey   string `json:"publicKey"`
	Fingerprint string `json:"fingerprint"`
}

// ==================== MarketplaceClient ====================

// MarketplaceClient 商城客户端
// 负责与云端商城通信：获取公钥、下载插件、验签
type MarketplaceClient struct {
	baseURL    string
	httpClient *http.Client
	logger     *utils.Logger
	cacheDir   string // 本地缓存目录（存储公钥等）
}

// deviceFingerprint 本机设备指纹（持久化到 cacheDir/device_id），用于商城下载统计去重。
// 服务端只存指纹的 HMAC 哈希，不含任何个人信息；失败返回空串时跳过 X-Device-Id 头，
// 服务端降级为按次统计（与旧行为一致）。
func (c *MarketplaceClient) deviceFingerprint() string {
	return utils.DeviceID(c.cacheDir, c.logger)
}

// NewMarketplaceClient 创建商城客户端
func NewMarketplaceClient(baseURL string, cacheDir string, logger *utils.Logger) *MarketplaceClient {
	return &MarketplaceClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		httpClient: &http.Client{
			// 下载大文件需要较长超时：内置模型的插件包可达 1GB+，
			// 5 分钟在中低带宽下会把正常下载判为超时
			Timeout: 30 * time.Minute,
		},
		logger:   logger,
		cacheDir: cacheDir,
	}
}

// ==================== 商城登录 ====================

// LoginResult 商城登录结果（1-10）
type LoginResult struct {
	ID           int    `json:"id"`
	Username     string `json:"username"`
	Nickname     string `json:"nickname"`
	Role         string `json:"role"`
	Token        string `json:"token"`
	RefreshToken string `json:"refresh_token"`
}

// Login 使用用户名密码登录商城，返回 access token（1-10）
func (c *MarketplaceClient) Login(username, password string) (*LoginResult, error) {
	if username == "" || password == "" {
		return nil, fmt.Errorf("用户名和密码不能为空")
	}

	bodyData, _ := json.Marshal(map[string]string{
		"username": username,
		"password": password,
	})

	url := c.baseURL + "/api/auth/login"
	req, err := http.NewRequest("POST", url, strings.NewReader(string(bodyData)))
	if err != nil {
		return nil, fmt.Errorf("创建登录请求失败: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("商城登录请求失败: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return nil, fmt.Errorf("读取登录响应失败: %w", err)
	}

	var result apiResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("解析登录响应失败: %w", err)
	}
	if !result.Success {
		return nil, fmt.Errorf("商城登录失败: %s", result.Message)
	}

	var data LoginResult
	if err := json.Unmarshal(result.Data, &data); err != nil {
		return nil, fmt.Errorf("解析登录数据失败: %w", err)
	}
	if data.Token == "" {
		return nil, fmt.Errorf("商城登录失败: 响应缺少 token")
	}

	c.logger.Infof("[Marketplace] Login success: user=%s", data.Username)
	return &data, nil
}

// ErrStoreRefreshRejected refresh_token 已失效（服务端明确拒绝续期）：
// 调用方据此清除本地登录态；网络故障等瞬时错误不携带该标记，不应误登出。
var ErrStoreRefreshRejected = errors.New("refresh token rejected")

// ErrStoreUnauthorized 商城接口返回 401（access token 无效/被吊销）。
// 与 ErrStoreRefreshRejected 不同：此时 token 本身不可用，但 refresh_token 可能仍然有效，
// 上层应先强制续期一次再重试，而不是直接让用户重新登录。
var ErrStoreUnauthorized = errors.New("store unauthorized (HTTP 401)")

// Refresh 用 refresh_token 换取新的 token 对（POST /api/auth/refresh）
// 服务端轮转：旧 refresh_token 立即作废，响应携带全新 token/refresh_token。
func (c *MarketplaceClient) Refresh(refreshToken string) (*LoginResult, error) {
	if refreshToken == "" {
		return nil, fmt.Errorf("refresh_token 不能为空")
	}

	bodyData, _ := json.Marshal(map[string]string{
		"refresh_token": refreshToken,
	})

	url := c.baseURL + "/api/auth/refresh"
	req, err := http.NewRequest("POST", url, strings.NewReader(string(bodyData)))
	if err != nil {
		return nil, fmt.Errorf("创建续期请求失败: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("商城续期请求失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		// refresh_token 无效/过期/触发重放检测：服务端明确拒绝，应清除本地登录态
		return nil, fmt.Errorf("商城续期失败: %w", ErrStoreRefreshRejected)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return nil, fmt.Errorf("读取续期响应失败: %w", err)
	}

	var result apiResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("解析续期响应失败: %w", err)
	}
	if !result.Success {
		return nil, fmt.Errorf("商城续期失败: %s", result.Message)
	}

	var data LoginResult
	if err := json.Unmarshal(result.Data, &data); err != nil {
		return nil, fmt.Errorf("解析续期数据失败: %w", err)
	}
	if data.Token == "" {
		return nil, fmt.Errorf("商城续期失败: 响应缺少 token")
	}

	c.logger.Infof("[Marketplace] Token refresh success: user=%s", data.Username)
	return &data, nil
}

// Register 注册商城账号（POST /api/auth/register）
// 注册成功后服务端直接返回 token 对，调用方可立即持久化为登录态。
func (c *MarketplaceClient) Register(username, password, nickname string) (*LoginResult, error) {
	if username == "" || password == "" {
		return nil, fmt.Errorf("用户名和密码不能为空")
	}

	bodyData, _ := json.Marshal(map[string]string{
		"username": username,
		"password": password,
		"nickname": nickname,
	})

	url := c.baseURL + "/api/auth/register"
	req, err := http.NewRequest("POST", url, strings.NewReader(string(bodyData)))
	if err != nil {
		return nil, fmt.Errorf("创建注册请求失败: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("商城注册请求失败: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return nil, fmt.Errorf("读取注册响应失败: %w", err)
	}

	var result apiResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("解析注册响应失败: %w", err)
	}
	if !result.Success {
		return nil, fmt.Errorf("商城注册失败: %s", result.Message)
	}

	var data LoginResult
	if err := json.Unmarshal(result.Data, &data); err != nil {
		return nil, fmt.Errorf("解析注册数据失败: %w", err)
	}
	if data.Token == "" {
		return nil, fmt.Errorf("商城注册失败: 响应缺少 token")
	}

	c.logger.Infof("[Marketplace] Register success: user=%s", data.Username)
	return &data, nil
}

// ==================== 公钥管理 ====================

// FetchPublicKey 从商城获取 Ed25519 公钥
func (c *MarketplaceClient) FetchPublicKey() (string, error) {
	url := c.baseURL + "/api/plugins/public-key"
	c.logger.Infof("[Marketplace] Fetching public key from %s", url)

	resp, err := c.httpClient.Get(url)
	if err != nil {
		return "", fmt.Errorf("获取公钥失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("获取公钥失败: HTTP %d", resp.StatusCode)
	}

	var result apiResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", fmt.Errorf("解析公钥响应失败: %w", err)
	}
	if !result.Success {
		return "", fmt.Errorf("获取公钥失败: %s", result.Message)
	}

	var data publicKeyData
	if err := json.Unmarshal(result.Data, &data); err != nil {
		return "", fmt.Errorf("解析公钥数据失败: %w", err)
	}

	// 缓存公钥到本地
	c.cachePublicKey(data.PublicKey, data.Fingerprint)

	c.logger.Infof("[Marketplace] Public key fetched, fingerprint: %s", data.Fingerprint)
	return data.PublicKey, nil
}

// GetPublicKey 获取公钥（优先从缓存读取）
func (c *MarketplaceClient) GetPublicKey() (string, error) {
	pubKeyPath := filepath.Join(c.cacheDir, "marketplace_public_key.pem")
	if data, err := os.ReadFile(pubKeyPath); err == nil && len(data) > 0 {
		c.logger.Debugf("[Marketplace] Using cached public key")
		return string(data), nil
	}
	return c.FetchPublicKey()
}

// cachePublicKey 缓存公钥到本地
func (c *MarketplaceClient) cachePublicKey(pubKey string, fingerprint string) {
	if err := os.MkdirAll(c.cacheDir, 0755); err != nil {
		c.logger.Warnf("[Marketplace] Failed to create cache dir: %v", err)
		return
	}
	pubKeyPath := filepath.Join(c.cacheDir, "marketplace_public_key.pem")
	if err := os.WriteFile(pubKeyPath, []byte(pubKey), 0644); err != nil {
		c.logger.Warnf("[Marketplace] Failed to cache public key: %v", err)
	}
	fpPath := filepath.Join(c.cacheDir, "marketplace_public_key.fingerprint")
	os.WriteFile(fpPath, []byte(fingerprint), 0644)
}

// ==================== 插件下载 ====================

// DownloadPlugin 从商城下载插件 zip 包
// authToken: 用户的认证令牌（免费插件也需要登录）
// pluginID: 插件ID
// variant: 分发包变体（full/lite；空串等价 full，服务端按全量版返回）
// destDir: 下载目标目录（不会直接解压到 plugins/，而是先下载到此目录）
// onProgress: 下载字节进度回调（可为 nil），供安装进度事件使用
func (c *MarketplaceClient) DownloadPlugin(authToken string, pluginID string, variant string, destDir string, onProgress func(read, total int64)) (*DownloadResult, error) {
	variant = normalizeVariant(variant)
	c.logger.Infof("[Marketplace] Downloading plugin %s (variant=%s)", pluginID, variant)

	// 1. 获取插件详情（按变体取对应版本的元数据）
	pluginInfo, err := c.getPluginInfo(pluginID, variant)
	if err != nil {
		return nil, fmt.Errorf("获取插件信息失败: %w", err)
	}

	// 1.1 P3-9c：下载前先协商插件 SDK 兼容性（商城元数据声明的 min_sdk_version）。
	// 插件要求高于宿主 SDK 时直接拒绝，省掉整包下载带宽；不兼容为可读业务错误，由上层原样透传。
	if err := checkPluginSDKCompatibility(pluginInfo.MinSDKVersion); err != nil {
		return nil, err
	}

	// 2. 下载文件（lite 变体显式携带 variant，服务端按变体选包；full 省略参数走默认）
	url := c.baseURL + "/api/plugins/" + pluginID + "/download"
	if variant != VariantFull {
		url += "?variant=" + neturl.QueryEscape(variant)
	}
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("创建下载请求失败: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+authToken)
	// P3-9c：向商城声明宿主 SDK 能力，供服务端在下载接口做服务端侧协商/拦截
	req.Header.Set("X-Client-SDK-Version", PluginSDKVersion)
	// 下载统计指纹：同一设备 24h 内重复下载只计 1 次（服务端按 X-Device-Id 哈希去重）
	if deviceId := c.deviceFingerprint(); deviceId != "" {
		req.Header.Set("X-Device-Id", deviceId)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("下载请求失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		// 尝试解析错误消息
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, fmt.Errorf("下载失败 (HTTP %d): %s", resp.StatusCode, string(body))
	}

	// 3. 读取响应头中的签名和版本信息
	signature := resp.Header.Get("X-Plugin-Signature")
	version := resp.Header.Get("X-Plugin-Version")
	fileHash := resp.Header.Get("X-Plugin-Hash")

	if signature == "" {
		return nil, fmt.Errorf("响应中缺少 X-Plugin-Signature 签名头")
	}

	c.logger.Infof("[Marketplace] Download headers: version=%s, hash=%s", version, fileHash)

	// 4. 保存 zip 文件到目标目录
	if err := os.MkdirAll(destDir, 0755); err != nil {
		return nil, fmt.Errorf("创建下载目录失败: %w", err)
	}

	zipFileName := fmt.Sprintf("%s-v%s.zip", pluginID, version)
	zipPath := filepath.Join(destDir, zipFileName)

	file, err := os.Create(zipPath)
	if err != nil {
		return nil, fmt.Errorf("创建文件失败: %w", err)
	}

	hasher := sha256.New()
	writer := io.MultiWriter(file, hasher)

	// 下载期间每 5s 输出进度，避免大包长时间无日志
	progress := &downloadProgressReader{r: resp.Body, total: resp.ContentLength, lastLog: time.Now(), logf: c.logger.Infof, onProgress: onProgress}
	written, err := io.Copy(writer, io.LimitReader(progress, maxPluginZipSize+1))
	file.Close()
	if err != nil {
		os.Remove(zipPath)
		return nil, fmt.Errorf("写入文件失败: %w", err)
	}
	// C-3：下载阶段流式限制字节数，防恶意超大包落盘（与解压总上限一致 2GB）
	if written > maxPluginZipSize {
		os.Remove(zipPath)
		return nil, fmt.Errorf("插件包超过大小上限 %d 字节，拒绝保存", int64(maxPluginZipSize))
	}

	actualHash := fmt.Sprintf("%x", hasher.Sum(nil))
	c.logger.Infof("[Marketplace] Downloaded %s, size=%d bytes, sha256=%s", zipFileName, written, actualHash[:16])

	// 5. 校验文件哈希（如果服务端提供了）
	if fileHash != "" && !strings.EqualFold(actualHash, fileHash) {
		os.Remove(zipPath)
		return nil, fmt.Errorf("文件哈希校验失败: 期望 %s, 实际 %s", fileHash[:16], actualHash[:16])
	}

	return &DownloadResult{
		ZipPath:    zipPath,
		PluginInfo: *pluginInfo,
		Version:    version,
		FileHash:   actualHash,
		Signature:  signature,
		Variant:    variant,
	}, nil
}
