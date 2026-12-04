package plugin

import (
	"encoding/json"
	"testing"
)

// 真实 web 端 /api/plugins 返回片段（2026-08-16 抓取）：
// 免费插件 current_price/original_price 为 null，付费插件为字符串（mysql2 DECIMAL 列默认返回字符串）
const realCloudListJSON = `{
  "success": true,
  "data": {
    "list": [
      {
        "id": 4,
        "name": "智能工坊",
        "price_type": "free",
        "original_price": null,
        "current_price": null,
        "is_builtin": 0,
        "install_count": 15,
        "is_top": 1,
        "is_official": 1,
        "is_recommend": 1,
        "is_hot": 1,
        "status": "active",
        "latestVersion": "0.2.1",
        "icon": "/uploads/img-1786460057871-vk4o3p.png",
        "category_name": "AI/检索"
      },
      {
        "id": 5,
        "name": "Qdrant向量数据库",
        "price_type": "paid",
        "original_price": "99.00",
        "current_price": "0.10",
        "is_builtin": 0,
        "install_count": 5,
        "is_top": 0,
        "is_official": 1,
        "is_recommend": 0,
        "is_hot": 0,
        "status": "active",
        "latestVersion": "0.1.1",
        "icon": "/uploads/img-1786625205977-2dylbb.png",
        "category_name": "工具效率"
      }
    ],
    "total": 3,
    "page": 1,
    "pageSize": 50
  }
}`

// TestFlexibleFloatUnmarshal 验证 FlexibleFloat 兼容 null / 字符串 / 数字三种 JSON 形态
func TestFlexibleFloatUnmarshal(t *testing.T) {
	cases := []struct {
		raw  string
		want float64
	}{
		{`"0.10"`, 0.10},
		{`"99.00"`, 99.00},
		{`0`, 0},
		{`1`, 1},
		{`null`, 0},
	}
	for _, c := range cases {
		var f FlexibleFloat
		if err := json.Unmarshal([]byte(c.raw), &f); err != nil {
			t.Fatalf("unmarshal %s error: %v", c.raw, err)
		}
		if float64(f) != c.want {
			t.Fatalf("unmarshal %s = %v, want %v", c.raw, float64(f), c.want)
		}
	}
}

// TestCloudListParsing 用真实 API 响应片段验证整个列表可解析（回归：字符串价格曾导致目录为空）
func TestCloudListParsing(t *testing.T) {
	var resp struct {
		Success bool `json:"success"`
		Data    struct {
			List     []CloudPluginInfo `json:"list"`
			Total    int               `json:"total"`
			Page     int               `json:"page"`
			PageSize int               `json:"pageSize"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(realCloudListJSON), &resp); err != nil {
		t.Fatalf("unmarshal cloud list error: %v", err)
	}
	if !resp.Success {
		t.Fatal("success = false")
	}
	if len(resp.Data.List) != 2 {
		t.Fatalf("list len = %d, want 2", len(resp.Data.List))
	}

	free := resp.Data.List[0]
	if free.PriceType != "free" || float64(free.CurrentPrice) != 0 || free.IsTop != 1 || free.IsRecommend != 1 || free.InstallCount != 15 || free.LatestVersion != "0.2.1" {
		t.Fatalf("free plugin fields mismatch: %+v", free)
	}

	paid := resp.Data.List[1]
	if paid.PriceType != "paid" || float64(paid.CurrentPrice) != 0.10 || float64(paid.OriginalPrice) != 99.00 || paid.IsTop != 0 || paid.IsOfficial != 1 || paid.InstallCount != 5 || paid.LatestVersion != "0.1.1" {
		t.Fatalf("paid plugin fields mismatch: %+v", paid)
	}
}

// TestResolveAssetURL 验证相对资源路径拼接为完整 URL（回归：图片相对路径导致桌面端商城图片不显示）
func TestResolveAssetURL(t *testing.T) {
	cases := []struct {
		base  string
		asset string
		want  string
	}{
		{"https://chajian.hechugui.top", "/uploads/img-1.png", "https://chajian.hechugui.top/uploads/img-1.png"},
		{"https://chajian.hechugui.top/", "/uploads/img-1.png", "https://chajian.hechugui.top/uploads/img-1.png"},
		{"https://chajian.hechugui.top", "uploads/img-1.png", "https://chajian.hechugui.top/uploads/img-1.png"},
		{"https://chajian.hechugui.top", "https://cdn.other.com/a.png", "https://cdn.other.com/a.png"},
		{"https://chajian.hechugui.top", "http://cdn.other.com/a.png", "http://cdn.other.com/a.png"},
		{"https://chajian.hechugui.top", "", ""},
		{"", "/uploads/img-1.png", "/uploads/img-1.png"},
	}
	for _, c := range cases {
		if got := resolveAssetURL(c.base, c.asset); got != c.want {
			t.Fatalf("resolveAssetURL(%q, %q) = %q, want %q", c.base, c.asset, got, c.want)
		}
	}
}
