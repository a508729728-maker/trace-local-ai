package plugin

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"os"
	"strconv"
	"strings"
)

// marketplace.go P3-8 拆分: 辅助查询与更新/列表/许可证接口
// ==================== 辅助方法 ====================

// getPluginInfo 从商城获取插件详情
// variant: 分发包变体（full/lite）；full 省略查询参数，由服务端按默认（全量版）返回
func (c *MarketplaceClient) getPluginInfo(pluginID string, variant string) (*MarketplacePluginInfo, error) {
	url := c.baseURL + "/api/plugins/" + pluginID
	if v := normalizeVariant(variant); v != VariantFull {
		url += "?variant=" + neturl.QueryEscape(v)
	}
	resp, err := c.httpClient.Get(url)
	if err != nil {
		return nil, fmt.Errorf("获取插件信息失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("获取插件信息失败: HTTP %d", resp.StatusCode)
	}

	var result apiResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("解析插件信息失败: %w", err)
	}
	if !result.Success {
		return nil, fmt.Errorf("获取插件信息失败: %s", result.Message)
	}

	var info MarketplacePluginInfo
	if err := json.Unmarshal(result.Data, &info); err != nil {
		return nil, fmt.Errorf("解析插件数据失败: %w", err)
	}

	return &info, nil
}

// CleanupDownload 清理下载的临时 zip 文件
func (c *MarketplaceClient) CleanupDownload(zipPath string) {
	if err := os.Remove(zipPath); err != nil {
		c.logger.Warnf("[Marketplace] Failed to cleanup %s: %v", zipPath, err)
	}
}

// ==================== 更新检查 ====================

// CheckUpdateResult 单个插件更新检查结果
type CheckUpdateResult struct {
	PluginID         string `json:"pluginId"`
	InstalledVersion string `json:"installedVersion"`
	LatestVersion    string `json:"latestVersion"`
	FileSize         int64  `json:"fileSize"`
	FileHash         string `json:"fileHash"`
	ReleaseNotes     string `json:"releaseNotes"`
	HasUpdate        bool   `json:"hasUpdate"`
}

// CheckUpdatesResponse 商城更新检查响应
type CheckUpdatesResponse struct {
	Updates     []CheckUpdateResult `json:"updates"`
	UpdateCount int                 `json:"updateCount"`
	CheckedAt   string              `json:"checkedAt"`
}

// CheckUpdates 向商城查询已安装插件是否有新版本
// installed: 已安装插件列表，格式 [{id, version}, ...]
// 同时承担安装量统计上报：请求携带 X-Device-Id 指纹（与下载接口同口径），
// 服务端按「插件+日期+设备」去重累计安装量；缺失时服务端降级按来源 IP 去重。
func (c *MarketplaceClient) CheckUpdates(installed []struct{ ID, Version string }) (*CheckUpdatesResponse, error) {
	c.logger.Infof("[Marketplace] Checking updates for %d plugins", len(installed))

	// 构建查询参数
	installedJSON, _ := json.Marshal(installed)
	url := fmt.Sprintf("%s/api/plugins/check?installed=%s", c.baseURL, installedJSON)

	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("创建更新检查请求失败: %w", err)
	}
	// 安装量统计指纹：同一设备每天重复 check 只计 1 次（服务端按 X-Device-Id 哈希去重）
	if deviceId := c.deviceFingerprint(); deviceId != "" {
		req.Header.Set("X-Device-Id", deviceId)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("更新检查请求失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, fmt.Errorf("更新检查失败 (HTTP %d): %s", resp.StatusCode, string(body))
	}

	var result apiResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("解析更新检查响应失败: %w", err)
	}
	if !result.Success {
		return nil, fmt.Errorf("更新检查失败: %s", result.Message)
	}

	var data CheckUpdatesResponse
	if err := json.Unmarshal(result.Data, &data); err != nil {
		return nil, fmt.Errorf("解析更新数据失败: %w", err)
	}

	return &data, nil
}

// ==================== 插件列表 ====================

// CloudPluginInfo 云端商城插件信息（列表页）
// FlexibleFloat 兼容 JSON 数字与字符串的浮点类型。
// web 端商城未配置 mysql2 decimalNumbers，DECIMAL 列（current_price/original_price）以字符串返回，
// 直接 Unmarshal 到 float64 会整体失败导致目录为空，故自定义类型兼容两种形态。
type FlexibleFloat float64

// UnmarshalJSON 兼容 "29.90" 字符串与 29.9 数字两种 JSON 形态
func (f *FlexibleFloat) UnmarshalJSON(data []byte) error {
	s := strings.Trim(string(data), `"`)
	if s == "" || s == "null" {
		return nil
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return err
	}
	*f = FlexibleFloat(v)
	return nil
}

// CloudPluginInfo 云端商城插件信息（对应 GET /api/plugins 列表项）
type CloudPluginInfo struct {
	ID            int           `json:"id"`
	Name          string        `json:"name"`
	Description   string        `json:"description"`
	Author        string        `json:"author"`
	CategoryName  string        `json:"category_name"`
	Icon          string        `json:"icon"`
	CoverURL      string        `json:"cover_url"`
	PriceType     string        `json:"price_type"`
	CurrentPrice  FlexibleFloat `json:"current_price"`
	OriginalPrice FlexibleFloat `json:"original_price"`
	LatestVersion string        `json:"latestVersion"`
	InstallCount  int           `json:"install_count"`
	IsBuiltin     int           `json:"is_builtin"`
	IsTop         int           `json:"is_top"`
	IsOfficial    int           `json:"is_official"`
	IsRecommend   int           `json:"is_recommend"`
	IsHot         int           `json:"is_hot"`
	Status        string        `json:"status"`
	// ===== 分发包变体（同一插件的全量版/轻量版在列表中各占一行） =====
	Variant     string `json:"variant"`      // full | lite（缺省=full）
	VariantName string `json:"variant_name"` // 变体展示名（服务端可下发「全量版」「轻量版」）
	FileSize    int64  `json:"file_size"`    // 该变体安装包字节数
}

type cloudListData struct {
	List  []CloudPluginInfo `json:"list"`
	Total int               `json:"total"`
}

// FetchPluginList 从云端商城获取插件列表
func (c *MarketplaceClient) FetchPluginList() ([]CloudPluginInfo, error) {
	c.logger.Infof("[Marketplace] Fetching plugin list")

	resp, err := c.httpClient.Get(c.baseURL + "/api/plugins?pageSize=50")
	if err != nil {
		return nil, fmt.Errorf("获取插件列表失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("获取插件列表失败: HTTP %d", resp.StatusCode)
	}

	var result apiResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("解析插件列表响应失败: %w", err)
	}
	if !result.Success {
		return nil, fmt.Errorf("获取插件列表失败: %s", result.Message)
	}

	var data cloudListData
	if err := json.Unmarshal(result.Data, &data); err != nil {
		return nil, fmt.Errorf("解析插件列表数据失败: %w", err)
	}

	return data.List, nil
}

// ==================== 许可证校验 ====================

// LicenseStatus 许可证状态
type LicenseStatus struct {
	PluginID   string `json:"pluginId"`
	Status     string `json:"status"` // valid | expired | revoked | not_purchased | unknown
	Message    string `json:"message"`
	PurchaseAt string `json:"purchaseAt,omitempty"`
	ExpireAt   string `json:"expireAt,omitempty"`
	RevokedAt  string `json:"revokedAt,omitempty"`
}

// VerifyLicenseResponse 许可证校验响应
type VerifyLicenseResponse struct {
	Results      []LicenseStatus `json:"results"`
	TotalPlugins int             `json:"totalPlugins"`
	ValidCount   int             `json:"validCount"`
	InvalidCount int             `json:"invalidCount"`
	VerifiedAt   string          `json:"verifiedAt"`
}

// VerifyLicense 校验用户的插件许可证状态
// authToken: 用户认证令牌
// plugins: 需校验的插件列表 [{pluginId, installedVersion}, ...]
func (c *MarketplaceClient) VerifyLicense(authToken string, plugins []struct{ PluginID string }) (*VerifyLicenseResponse, error) {
	c.logger.Infof("[Marketplace] Verifying license for %d plugins", len(plugins))

	bodyData, _ := json.Marshal(map[string]interface{}{
		"plugins": plugins,
	})

	url := c.baseURL + "/api/license/verify"
	req, err := http.NewRequest("POST", url, io.NopCloser(strings.NewReader(string(bodyData))))
	if err != nil {
		return nil, fmt.Errorf("创建许可证校验请求失败: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+authToken)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("许可证校验请求失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		if resp.StatusCode == http.StatusUnauthorized {
			return nil, fmt.Errorf("许可证校验失败 (HTTP 401): %s: %w", string(body), ErrStoreUnauthorized)
		}
		return nil, fmt.Errorf("许可证校验失败 (HTTP %d): %s", resp.StatusCode, string(body))
	}

	var result apiResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("解析许可证校验响应失败: %w", err)
	}
	if !result.Success {
		return nil, fmt.Errorf("许可证校验失败: %s", result.Message)
	}

	var data VerifyLicenseResponse
	if err := json.Unmarshal(result.Data, &data); err != nil {
		return nil, fmt.Errorf("解析许可证数据失败: %w", err)
	}

	return &data, nil
}
