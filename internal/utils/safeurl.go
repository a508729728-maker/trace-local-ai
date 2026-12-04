package utils

import (
	"fmt"
	"net/url"
	"strings"
)

// NormalizeHTTPURL 归一化并校验可交给系统浏览器打开的网址（SEC-008）。
// 仅允许 http/https 且必须携带主机名；裸域名自动补 https://。
// 用于阻断 file://、javascript:、自定义协议等可触发本机程序或脚本执行的入口。
func NormalizeHTTPURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("网址为空")
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", fmt.Errorf("非法网址: %w", err)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
	default:
		return "", fmt.Errorf("不支持的协议: %s", u.Scheme)
	}
	if u.Host == "" {
		return "", fmt.Errorf("网址缺少主机名")
	}
	// 拒绝 userinfo 形态：mailto:a@b.c 这类非层级协议补全后会伪装成 https://mailto:a@b.c，
	// 正常外链无需携带用户信息，一并阻断钓鱼式写法。
	if u.User != nil {
		return "", fmt.Errorf("网址不允许携带用户信息")
	}
	return u.String(), nil
}
