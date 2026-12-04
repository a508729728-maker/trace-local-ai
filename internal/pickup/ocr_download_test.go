package pickup

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// TestDownloadModelNoDeadlock 回归：DownloadModel 全程持有 o.mu，曾在下载成功后误调
// closeSessions（内部再次 o.mu.Lock()），因 sync.Mutex 不可重入而自锁死锁 ——
// 表现为前端 OCR 栏永远停在"下载中"，且 o.mu 被永久占用导致「提取文字」一并卡死。
// 本用例用本地 HTTP 服务模拟下载成功，断言 DownloadModel 能在限定时间内返回且锁已释放。
func TestDownloadModelNoDeadlock(t *testing.T) {
	dir := t.TempDir()
	rt := &Runtime{PluginDir: dir, Logger: utils.NewLoggerWithDir(filepath.Join(dir, "logs"))}
	t.Cleanup(func() { rt.Logger.Close() })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("dummy-model-bytes"))
	}))
	defer srv.Close()

	orig := ocrDownloadMirrors
	ocrDownloadMirrors = map[string][][]string{
		ocrEngineMobile: {
			{
				srv.URL + "/det.onnx",
				srv.URL + "/rec.onnx",
				srv.URL + "/ppocr_keys_v1.txt",
			},
		},
	}
	t.Cleanup(func() { ocrDownloadMirrors = orig })

	o := NewOCRService(rt)
	done := make(chan error, 1)
	go func() { done <- o.DownloadModel() }()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("DownloadModel 返回错误: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("DownloadModel 超过 5s 未返回：疑为持锁自锁死锁")
	}

	// 下载结束后 o.mu 必须已释放（若仍死锁，此处会二次超时）
	locked := make(chan struct{})
	go func() { o.mu.Lock(); o.mu.Unlock(); close(locked) }()
	select {
	case <-locked:
	case <-time.After(2 * time.Second):
		t.Fatal("o.mu 未释放：锁被永久占用")
	}
}
