package plugin

import (
	"fmt"
	"strings"

	pkgerrors "github.com/a508729728-maker/trace-local-ai/internal/errors"
)

// checkPluginSDKCompatibility 插件 SDK 兼容性协商（P3-9c）。
// 以插件声明的 min_sdk_version 与宿主 PluginSDKVersion 比较：
//   - 缺省（空串，旧包未声明）视为兼容放行；
//   - 显式声明高于宿主 SDK 时拒绝，返回可读业务错误（NewUserFacing，经安装链路原样透传，不套技术错误码）。
func checkPluginSDKCompatibility(minSDKVersion string) error {
	minSDK := strings.TrimSpace(minSDKVersion)
	if minSDK == "" {
		return nil
	}
	if compareAPIVersion(minSDK, PluginSDKVersion) > 0 {
		return pkgerrors.NewUserFacing(fmt.Errorf(
			"插件需要宿主插件 SDK %s 及以上版本，当前主程序仅提供 %s，请先升级主程序后再安装/升级该插件",
			minSDK, PluginSDKVersion))
	}
	return nil
}
