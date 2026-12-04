package app

import (
	"encoding/base64"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
)

// ==================== 本地媒体流式通道（主窗口 AssetServer 回落） ====================
//
// 背景：Wails Windows 版页面 origin 固定为 http://wails.localhost/，Chromium 会阻止
// http 页面加载 file:// 资源，因此插件 UI（如全息媒体库）无法用磁盘路径直接预览图片、
// 音视频。本 Handler 作为 AssetServer 在 embed 资源未命中时的回落，用 http.ServeFile
// 流式提供本地媒体文件：自动 Content-Type、原生支持 Range（视频可拖动进度）、
// 全程流式不把整文件读进内存。
//
// 安全边界：
//   - 只放行 /localmedia/<base64url(绝对路径)>；
//   - 解码后必须是绝对路径，且扩展名在媒体白名单内，且为已存在的普通文件；
//   - 路径必须通过 authorize 归属校验（SEC-004：仅应用数据目录 / 监听目录 / 已索引文件），
//     避免渲染层被注入后把该通道当成任意媒体文件读取原语；
//   - 其余请求一律 404，不影响其它静态资源与 SPA 路由。
//
// 说明：该通道仅在 WebView2 内部按同源请求命中，不额外监听端口、不对外暴露。

const localMediaPrefix = "/localmedia/"

// LocalMediaHandler 返回主窗口的本地媒体流式 Handler。
// authorize 为路径归属判定（nil 表示不校验，仅用于单测/独立场景）。
func LocalMediaHandler(authorize func(string) bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.NotFound(w, r)
			return
		}
		if !strings.HasPrefix(r.URL.Path, localMediaPrefix) {
			http.NotFound(w, r)
			return
		}
		token := strings.TrimPrefix(r.URL.Path, localMediaPrefix)
		if token == "" || strings.ContainsAny(token, `/\`) {
			http.NotFound(w, r)
			return
		}
		raw, err := base64.RawURLEncoding.DecodeString(token)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		path := string(raw)
		if !filepath.IsAbs(path) || !plugin.IsMediaExt(filepath.Ext(path)) {
			http.NotFound(w, r)
			return
		}
		if authorize != nil && !authorize(path) {
			http.NotFound(w, r)
			return
		}
		info, err := os.Stat(path)
		if err != nil || info.IsDir() {
			http.NotFound(w, r)
			return
		}
		http.ServeFile(w, r, path)
	})
}
