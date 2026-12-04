// updateverify 自更新端到端演练工具（验证/回归用，非产品功能）。
//
// 一个 exe 扮演两个角色，闭环验证「下载 → 校验解压 → 确认安装 → 后台换装 → 重启」：
//   - 旧版角色：hechugui-xunji.exe old
//     在内存构造更新 zip（自身 exe + themes 白名单标记 + data 应排除文件），
//     经本地 HTTP 供 UpdateService 下载，走完整状态机到 ready；
//     确认安装后随 ApplyUpdate 退出，由换装脚本覆盖自身并 start 新版；
//   - 新版角色：hechugui-xunji.exe（无参数，被换装脚本 start 拉起）
//     写出 update-verify-success.flag 标记后退出，供演练断言「重启成功」。
//
// 演练布局（CWD 固定为 exe 所在目录，updates 相对路径落在演练目录内）：
//
//	install/hechugui-xunji.exe   本工具副本（旧版角色）
//	install/updates/...          下载/暂存/换装脚本（演练后应被清理）
//	install/themes/verify-theme.txt          白名单目录应被复制
//	install/data/should-not-copy.txt         非白名单内容绝不落盘
package main

import (
	"archive/zip"
	"bytes"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/app"
	"github.com/a508729728-maker/trace-local-ai/internal/kernel"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "old" {
		runOldRole()
		return
	}
	// 新版角色：写成功标记后退出
	exe, err := os.Executable()
	must(err)
	must(os.WriteFile(filepath.Join(filepath.Dir(exe), "update-verify-success.flag"),
		[]byte("restarted at "+time.Now().Format(time.RFC3339)), 0o644))
	fmt.Println("[verify] new-version process started, flag written")
}

type quitter struct{}

func (quitter) QuitApp() { os.Exit(0) }

func runOldRole() {
	// CWD 固定为 exe 所在目录：UpdateService 的 updates 相对路径落在演练目录内
	exe, err := os.Executable()
	must(err)
	must(os.Chdir(filepath.Dir(exe)))
	self, err := os.ReadFile(exe)
	must(err)

	// 内存构造更新包：主程序（自身）+ 白名单 themes + 应被排除的 data
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	addEntry := func(name string, content []byte) {
		w, err := zw.Create(name)
		must(err)
		_, err = w.Write(content)
		must(err)
	}
	addEntry("hechugui-xunji.exe", self)
	addEntry("themes/verify-theme.txt", []byte("update-verify theme marker"))
	addEntry("data/should-not-copy.txt", []byte("must never reach install dir"))
	must(zw.Close())

	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/zip")
			_, _ = w.Write(buf.Bytes())
		}),
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	must(err)
	go func() { _ = srv.Serve(ln) }()
	url := fmt.Sprintf("http://127.0.0.1:%d/update.zip", ln.Addr().(*net.TCPAddr).Port)
	fmt.Printf("[verify] local update server: %s\n", url)

	svc := app.NewUpdateService(kernel.NewKernel(), nil)
	svc.SetQuitTarget(quitter{})
	if err := svc.DownloadUpdate(url); err != nil {
		fail("DownloadUpdate: %v", err)
	}

	for i := 0; ; i++ {
		st := svc.GetUpdateState()
		fmt.Printf("[verify] phase=%s percent=%.0f msg=%s\n", st.Phase, st.Percent, st.Message)
		switch st.Phase {
		case app.UpdatePhaseReady:
			if err := svc.ApplyUpdate(); err != nil {
				fail("ApplyUpdate: %v", err)
			}
			fmt.Println("[verify] install confirmed, exiting for background swap...")
			time.Sleep(5 * time.Second) // ApplyUpdate 800ms 后经 quit 钩子退出，此处仅兜底
			fail("quit hook did not fire in 5s")
		case app.UpdatePhaseError:
			fail("update failed: %s", st.Message)
		}
		if i > 300 { // 约 60s
			fail("timeout waiting for ready")
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func must(err error) {
	if err != nil {
		fail("%v", err)
	}
}

func fail(format string, a ...interface{}) {
	fmt.Printf("[verify] FAIL "+format+"\n", a...)
	os.Exit(1)
}
