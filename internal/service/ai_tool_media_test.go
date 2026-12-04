package service

import (
	"strings"
	"testing"
)

// TestSearchMediaGuardRails 校验 search_media 工具的参数校验与检索服务缺失降级。
// v0.9.8 起不再依赖全息媒体库插件：检索统一走主程序 SearchService.SearchMedia。
func TestSearchMediaGuardRails(t *testing.T) {
	s := &AIService{}

	// 空描述 → 提示补全
	if got := s.searchMedia(nil, "  ", "image", 8); !strings.Contains(got, "缺少搜索描述") {
		t.Errorf("empty query: got %q", got)
	}

	// 检索服务未接线 → 明确降级提示（不 panic，不依赖插件）
	if got := s.searchMedia(nil, "海边日落", "image", 8); !strings.Contains(got, "检索服务未就绪") {
		t.Errorf("nil searchService: got %q", got)
	}

	// 非法媒体类型回落 image（仍走未接线分支，验证不 panic）
	if got := s.searchMedia(nil, "海边日落", "bogus", 0); !strings.Contains(got, "检索服务未就绪") {
		t.Errorf("invalid media type: got %q", got)
	}
}
