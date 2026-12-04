package pickup

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// ==================== 笔记媒体资源服务（插件窗口 AssetServer） ====================
// Wails 的 AssetServer 在 embed 资源未命中时回落到此 Handler：
//   - 仅放行 /media/<文件名> 且文件名为单层安全名的请求（防路径穿越）；
//   - 其余路径一律 404，保持默认行为，不影响其它静态资源；
//   - 命中时用 http.ServeFile 提供流式响应（自动 Content-Type，支持 Range，视频可拖动进度）。

// NotesMediaHandler 返回 notes 插件窗口的媒体资源 Handler
func NotesMediaHandler(rt *Runtime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.NotFound(w, r)
			return
		}
		p := strings.TrimPrefix(r.URL.Path, "/")
		if !strings.HasPrefix(p, "media/") {
			http.NotFound(w, r)
			return
		}
		name := strings.TrimPrefix(p, "media/")
		// 媒体名由后端生成（[0-9a-z-.]），只允许单层安全文件名
		if name == "" || strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
			http.NotFound(w, r)
			return
		}
		st := rt.Notes()
		if st == nil {
			http.NotFound(w, r)
			return
		}
		full := filepath.Join(st.MediaDir(), name)
		if info, err := os.Stat(full); err != nil || info.IsDir() {
			http.NotFound(w, r)
			return
		}
		http.ServeFile(w, r, full)
	})
}
