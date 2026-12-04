package plugin

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// marketplace.go P3-8 拆分: 健康检查与版本协商
// ==================== 健康检查与版本协商（3-13） ====================

// MinMarketplaceAPIVersion 桌面端要求的商城 API 契约最低版本
// 商城 /api/health 返回的 apiVersion 低于该值时视为不兼容（商城版本过旧）
const MinMarketplaceAPIVersion = "1"

// MarketplaceHealth 商城 /api/health 返回的服务信息
type MarketplaceHealth struct {
	Service    string `json:"service"`
	Version    string `json:"version"`
	APIVersion string `json:"apiVersion"`
	Timestamp  string `json:"timestamp"`
}

// MarketplaceHealthStatus 健康检查 + 版本协商结果
type MarketplaceHealthStatus struct {
	Reachable        bool   `json:"reachable"`        // 服务是否可达
	Service          string `json:"service"`          // 服务标识
	ServerVersion    string `json:"serverVersion"`    // 商城服务版本
	APIVersion       string `json:"apiVersion"`       // 商城 API 契约版本
	Compatible       bool   `json:"compatible"`       // API 版本是否兼容
	ClientAPIVersion string `json:"clientApiVersion"` // 桌面端要求的 API 版本
	Message          string `json:"message"`          // 状态说明
}

// CheckHealth 检查商城服务健康状态（GET /api/health）
// 使用独立短超时客户端，避免占用下载用的 5 分钟长超时连接
func (c *MarketplaceClient) CheckHealth() (*MarketplaceHealth, error) {
	url := c.baseURL + "/api/health"

	hc := &http.Client{Timeout: 10 * time.Second}
	resp, err := hc.Get(url)
	if err != nil {
		return nil, fmt.Errorf("商城健康检查请求失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("商城健康检查失败: HTTP %d", resp.StatusCode)
	}

	var result apiResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("解析健康检查响应失败: %w", err)
	}
	if !result.Success {
		return nil, fmt.Errorf("商城健康检查失败: %s", result.Message)
	}

	var data MarketplaceHealth
	if err := json.Unmarshal(result.Data, &data); err != nil {
		return nil, fmt.Errorf("解析健康数据失败: %w", err)
	}

	return &data, nil
}

// NegotiateVersion 执行 /api/health 版本协商
// 对比商城返回的 apiVersion 与桌面端要求的 MinMarketplaceAPIVersion，
// 服务不可达时不返回错误，而是通过 Reachable=false 表达（调用方可直接展示）。
func (c *MarketplaceClient) NegotiateVersion() *MarketplaceHealthStatus {
	health, err := c.CheckHealth()
	if err != nil {
		c.logger.Warnf("[Marketplace] Health check failed: %v", err)
		return &MarketplaceHealthStatus{
			Reachable:        false,
			ClientAPIVersion: MinMarketplaceAPIVersion,
			Message:          fmt.Sprintf("商城服务不可达: %v", err),
		}
	}

	compatible := compareAPIVersion(health.APIVersion, MinMarketplaceAPIVersion) >= 0
	message := "商城服务正常"
	if !compatible {
		message = fmt.Sprintf("商城 API 版本过旧（%s），桌面端要求 ≥ %s，部分功能可能不可用",
			health.APIVersion, MinMarketplaceAPIVersion)
	}

	c.logger.Infof("[Marketplace] Version negotiation: server=%s api=%s compatible=%v",
		health.Version, health.APIVersion, compatible)

	return &MarketplaceHealthStatus{
		Reachable:        true,
		Service:          health.Service,
		ServerVersion:    health.Version,
		APIVersion:       health.APIVersion,
		Compatible:       compatible,
		ClientAPIVersion: MinMarketplaceAPIVersion,
		Message:          message,
	}
}

// compareAPIVersion 比较两个 x.y.z 风格的 API 版本号
// 返回 >0 表示 a 新于 b，=0 相等，<0 表示 a 旧于 b
func compareAPIVersion(a, b string) int {
	ap := parseVersionParts(a)
	bp := parseVersionParts(b)
	for i := 0; i < 3; i++ {
		if ap[i] != bp[i] {
			if ap[i] > bp[i] {
				return 1
			}
			return -1
		}
	}
	return 0
}

// parseVersionParts 将版本号拆分为三段整数（缺失部分补 0）
func parseVersionParts(v string) [3]int {
	var parts [3]int
	if v == "" {
		return parts
	}
	nums := strings.Split(v, ".")
	for i := 0; i < len(nums) && i < 3; i++ {
		n, err := strconv.Atoi(strings.TrimSpace(nums[i]))
		if err == nil {
			parts[i] = n
		}
	}
	return parts
}
