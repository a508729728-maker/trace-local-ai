package plugin

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// 回归背景：主程序崩溃/强杀时，常驻剪贴板等应用插件的窗口进程会存活（孤儿）；
// 主程序重启后 LaunchAppPlugin 因 running 是内存态必为 false，旧逻辑直接删 mgmt.port
// 并重新拉起 → 双实例并存（内存翻倍 + 两进程共写同一 runtime_cache/history.db，
// SQLite 锁竞争导致历史不落库）。修复：拉起前按端口文件探活，存活则接管不重复 spawn。

func writeMgmtPortFile(t *testing.T, dir string, port int, token string) {
	t.Helper()
	portFile := filepath.Join(dir, "runtime_cache", mgmtPortFileName)
	if err := os.MkdirAll(filepath.Dir(portFile), 0755); err != nil {
		t.Fatalf("mkdir runtime_cache: %v", err)
	}
	content := `{"port":` + strconv.Itoa(port) + `,"token":"` + token + `"}`
	if err := os.WriteFile(portFile, []byte(content), 0644); err != nil {
		t.Fatalf("write mgmt.port: %v", err)
	}
}

// 孤儿存活：端口文件 + /health 探测通过 → 接管（running 置位、端点填充、cmd 保持 nil）
func TestAdoptOrphanAppInstance_HealthAlive(t *testing.T) {
	token := "tok-adopt-1"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Auth-Token") != token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	_, portStr, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatalf("split addr: %v", err)
	}
	portNum, _ := strconv.Atoi(portStr)

	dir := t.TempDir()
	writeMgmtPortFile(t, dir, portNum, token)
	app := &AppPlugin{dir: dir, info: &PluginInfo{ID: "5", InternalID: "clipboard"}}
	m := &Manager{}

	if !m.adoptOrphanAppInstance(app) {
		t.Fatal("expect adoption to succeed for healthy orphan instance")
	}
	app.mu.Lock()
	running, cmdNil, gotPort, gotToken := app.running, app.cmd == nil, app.mgmtPort, app.mgmtToken
	app.mu.Unlock()
	if !running {
		t.Error("running should be true after adoption")
	}
	if !cmdNil {
		t.Error("cmd should stay nil for adopted (out-of-session) process")
	}
	if gotPort != portNum || gotToken != token {
		t.Errorf("mgmt endpoint not filled: port=%d token=%q", gotPort, gotToken)
	}
}

// 崩溃残留：端口文件存在但进程已死（端口无监听）→ 不接管，走正常拉起
func TestAdoptOrphanAppInstance_DeadPort(t *testing.T) {
	// 先占一个空闲端口再立即释放：端口大概率仍无监听，模拟崩溃残留
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	portNum := ln.Addr().(*net.TCPAddr).Port
	ln.Close()

	dir := t.TempDir()
	writeMgmtPortFile(t, dir, portNum, "tok-dead")
	app := &AppPlugin{dir: dir, info: &PluginInfo{ID: "5", InternalID: "clipboard"}}
	m := &Manager{}

	if m.adoptOrphanAppInstance(app) {
		t.Fatal("expect adoption to fail for dead port")
	}
	app.mu.Lock()
	running := app.running
	app.mu.Unlock()
	if running {
		t.Error("running must stay false when probe fails")
	}
}

// 无端口文件（首次启动 / 文件已清理）→ 不接管
func TestAdoptOrphanAppInstance_NoFile(t *testing.T) {
	app := &AppPlugin{dir: t.TempDir(), info: &PluginInfo{ID: "5", InternalID: "clipboard"}}
	m := &Manager{}
	if m.adoptOrphanAppInstance(app) {
		t.Fatal("expect adoption to fail when mgmt.port missing")
	}
}
