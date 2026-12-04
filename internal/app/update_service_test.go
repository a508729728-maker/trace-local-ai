package app

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/kernel"
)

// SEC-007：更新换装的 PowerShell 必须优先走系统绝对路径，避免 PATH 劫持。
func TestWindowsPowerShellPath_PrefersSystemRoot(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "System32", "WindowsPowerShell", "v1.0")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	exe := filepath.Join(dir, "powershell.exe")
	if err := os.WriteFile(exe, []byte("stub"), 0o644); err != nil {
		t.Fatalf("write stub: %v", err)
	}
	t.Setenv("SystemRoot", root)
	t.Setenv("windir", "")

	if got := windowsPowerShellPath(); got != exe {
		t.Fatalf("windowsPowerShellPath() = %q, want %q", got, exe)
	}
}

func TestWindowsPowerShellPath_FallbackWhenMissing(t *testing.T) {
	t.Setenv("SystemRoot", filepath.Join(t.TempDir(), "not-exist"))
	t.Setenv("windir", "")

	if got := windowsPowerShellPath(); got != "powershell" {
		t.Fatalf("windowsPowerShellPath() = %q, want fallback \"powershell\"", got)
	}
}

// newTestUpdateService 构造测试用 UpdateService：
// kernel 传 nil（GetDataDirectory 对 nil 接收者安全返回 ""），
// 数据目录经 dirOverride 注入临时目录，绝不触碰真实用户数据。
func newTestUpdateService(t *testing.T) *UpdateService {
	t.Helper()
	svc := NewUpdateService(nil, nil)
	svc.dirOverride = t.TempDir()
	// 下载/解压链路测试默认注入放行验签器：验签契约本身由 TestVerifyUpdatePackage 覆盖，
	// 这些用例只关心 zip 校验与解压白名单（SEC-001 改为无签名 fail-closed 后的适配）。
	svc.signatureVerifier = func(string, string) error { return nil }
	return svc
}

// pollState 轮询状态机直至 until 命中或超时
func pollState(t *testing.T, s *UpdateService, until func(UpdateProgress) bool, timeout time.Duration) UpdateProgress {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		st := s.GetUpdateState()
		if until(st) {
			return st
		}
		time.Sleep(30 * time.Millisecond)
	}
	st := s.GetUpdateState()
	t.Fatalf("等待更新状态超时（当前 phase=%s message=%s）", st.Phase, st.Message)
	return st
}

// waitForTerminal 等待流程进入终态（ready 或 error），error 时直接判失败并打印原因
func waitForTerminal(t *testing.T, s *UpdateService, timeout time.Duration) UpdateProgress {
	t.Helper()
	st := pollState(t, s, func(p UpdateProgress) bool {
		return p.Phase == UpdatePhaseReady || p.Phase == UpdatePhaseError
	}, timeout)
	if st.Phase == UpdatePhaseError {
		t.Fatalf("更新流程意外失败: %s", st.Message)
	}
	return st
}

func waitForPhase(t *testing.T, s *UpdateService, phase string, timeout time.Duration) UpdateProgress {
	t.Helper()
	return pollState(t, s, func(p UpdateProgress) bool { return p.Phase == phase }, timeout)
}

// makeZip 生成内存 zip（deflate 压缩）
func makeZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("构造 zip 条目 %s 失败: %v", name, err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatalf("写入 zip 条目 %s 失败: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("关闭 zip 失败: %v", err)
	}
	return buf.Bytes()
}

// makeStoreZip 生成内存 zip（Store 不压缩，内容明文，便于字节级篡改模拟 CRC 损坏）
func makeStoreZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			t.Fatalf("构造 zip 条目 %s 失败: %v", name, err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatalf("写入 zip 条目 %s 失败: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("关闭 zip 失败: %v", err)
	}
	return buf.Bytes()
}

// patchCentralUncompSize 将 zip 中所有 central directory 条目的解压大小改写为指定值
// （模拟 zip 元数据谎报，验证防炸弹上限检查）
func patchCentralUncompSize(t *testing.T, raw []byte, size uint32) {
	t.Helper()
	sig := []byte("PK\x01\x02")
	found := 0
	for i := 0; i+4 <= len(raw); i++ {
		if bytes.Equal(raw[i:i+4], sig) {
			binary.LittleEndian.PutUint32(raw[i+24:i+28], size)
			found++
		}
	}
	if found == 0 {
		t.Fatal("未找到 zip central directory")
	}
}

// serveBytes 起一个返回指定字节流的本地 HTTP 服务。
// 同时下发匹配的 SHA256 与占位签名头，满足 SEC-001「hash/签名缺一不可」的前置校验；
// 验签由 newTestUpdateService 注入的放行闭包处理。
func serveBytes(t *testing.T, raw []byte, status int) *httptest.Server {
	t.Helper()
	sum := sha256.Sum256(raw)
	hash := hex.EncodeToString(sum[:])
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Software-Hash", hash)
		w.Header().Set("X-Software-Signature", "AAEE")
		w.WriteHeader(status)
		_, _ = w.Write(raw)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// ===== 全链路：下载 → 校验 → 白名单解压 → ready =====

func TestDownloadUpdateHappyPath(t *testing.T) {
	svc := newTestUpdateService(t)
	raw := makeZip(t, map[string]string{
		"hechugui-xunji.exe":    "NEW-EXE-BINARY-CONTENT",
		"onnxruntime.dll":       "FAKE-DLL",
		"themes/nova/theme.css": ".nova{color:red}",
		"data/private.db":       "SECRET",
		"logs/app.log":          "LOG",
	})
	srv := serveBytes(t, raw, http.StatusOK)
	svc.baseURL = srv.URL

	if err := svc.DownloadUpdate(srv.URL); err != nil {
		t.Fatalf("DownloadUpdate 返回错误: %v", err)
	}
	waitForTerminal(t, svc, 15*time.Second)

	// 白名单文件已解压且内容正确
	staging := svc.stagingDir()
	assertFileContent(t, filepath.Join(staging, "hechugui-xunji.exe"), "NEW-EXE-BINARY-CONTENT")
	assertFileContent(t, filepath.Join(staging, "onnxruntime.dll"), "FAKE-DLL")
	assertFileContent(t, filepath.Join(staging, "themes", "nova", "theme.css"), ".nova{color:red}")

	// 非白名单（用户数据）绝不落入暂存区
	assertNotExists(t, filepath.Join(staging, "data", "private.db"))
	assertNotExists(t, filepath.Join(staging, "logs", "app.log"))

	// 安装包保留，等待用户确认安装
	assertFileExists(t, svc.zipPath())
}

func TestDownloadUpdateInnerRootPrefix(t *testing.T) {
	svc := newTestUpdateService(t)
	// 更新包内层单一目录 portable/：解压后应落到暂存区根
	raw := makeZip(t, map[string]string{
		"portable/hechugui-xunji.exe": "INNER-EXE",
		"portable/onnxruntime.dll":    "INNER-DLL",
	})
	srv := serveBytes(t, raw, http.StatusOK)
	svc.baseURL = srv.URL

	if err := svc.DownloadUpdate(srv.URL); err != nil {
		t.Fatalf("DownloadUpdate 返回错误: %v", err)
	}
	waitForTerminal(t, svc, 15*time.Second)

	staging := svc.stagingDir()
	assertFileContent(t, filepath.Join(staging, "hechugui-xunji.exe"), "INNER-EXE")
	assertFileContent(t, filepath.Join(staging, "onnxruntime.dll"), "INNER-DLL")
	assertNotExists(t, filepath.Join(staging, "portable"))
}

// TestDownloadUpdateAcceptsBackslashEntries 回归真实事故：
// Windows 打包脚本产出的 zip 嵌套路径为反斜杠（marketplace\key.pem），
// 旧实现按「含反斜杠即异常路径」中止安装，导致用户自动更新失败。
func TestDownloadUpdateAcceptsBackslashEntries(t *testing.T) {
	svc := newTestUpdateService(t)
	raw := makeZip(t, map[string]string{
		"hechugui-xunji.exe":                              "EXE",
		"themes\\nova\\theme.css":                         ".nova{color:red}",
		"marketplace\\marketplace_public_key.pem":         "KEY",
		"marketplace\\marketplace_public_key.fingerprint": "FP",
	})
	srv := serveBytes(t, raw, http.StatusOK)
	svc.baseURL = srv.URL

	if err := svc.DownloadUpdate(srv.URL); err != nil {
		t.Fatalf("DownloadUpdate 返回错误: %v", err)
	}
	waitForTerminal(t, svc, 15*time.Second)

	staging := svc.stagingDir()
	assertFileContent(t, filepath.Join(staging, "hechugui-xunji.exe"), "EXE")
	assertFileContent(t, filepath.Join(staging, "themes", "nova", "theme.css"), ".nova{color:red}")
	// 反斜杠经归一化后仍是白名单外内容，应被跳过而非解压
	assertNotExists(t, filepath.Join(staging, "marketplace"))
}

// ===== 拒绝场景：坏包 → error 阶段 + 坏包清理 =====

func TestDownloadUpdateRejectsBadZip(t *testing.T) {
	svc := newTestUpdateService(t)
	srv := serveBytes(t, []byte("this is not a zip file"), http.StatusOK)
	svc.baseURL = srv.URL

	if err := svc.DownloadUpdate(srv.URL); err != nil {
		t.Fatalf("DownloadUpdate 返回错误: %v", err)
	}
	st := waitForPhase(t, svc, UpdatePhaseError, 15*time.Second)
	if !strings.Contains(st.Message, "更新应用失败") {
		t.Fatalf("期望提示更新应用失败，实际: %s", st.Message)
	}
	assertNotExists(t, svc.zipPath()) // 坏包应被清理
}

func TestDownloadUpdateRejectsMissingMain(t *testing.T) {
	svc := newTestUpdateService(t)
	raw := makeZip(t, map[string]string{"onnxruntime.dll": "only-dll"})
	srv := serveBytes(t, raw, http.StatusOK)
	svc.baseURL = srv.URL

	if err := svc.DownloadUpdate(srv.URL); err != nil {
		t.Fatalf("DownloadUpdate 返回错误: %v", err)
	}
	st := waitForPhase(t, svc, UpdatePhaseError, 15*time.Second)
	if !strings.Contains(st.Message, "更新应用失败") {
		t.Fatalf("期望提示更新应用失败，实际: %s", st.Message)
	}
}

func TestDownloadUpdateRejectsPathTraversal(t *testing.T) {
	svc := newTestUpdateService(t)
	// 反斜杠绝对/相对路径 与 子目录中的 .. 段，均须被拒绝
	raw := makeZip(t, map[string]string{
		"hechugui-xunji.exe":  "ok",
		"..\\evil.exe":        "evil",
		"sub/../../evil2.exe": "evil2",
	})
	srv := serveBytes(t, raw, http.StatusOK)
	svc.baseURL = srv.URL

	if err := svc.DownloadUpdate(srv.URL); err != nil {
		t.Fatalf("DownloadUpdate 返回错误: %v", err)
	}
	st := waitForPhase(t, svc, UpdatePhaseError, 15*time.Second)
	if !strings.Contains(st.Message, "更新应用失败") {
		t.Fatalf("期望提示更新应用失败，实际: %s", st.Message)
	}
}

func TestDownloadUpdateRejectsCorruptCRC(t *testing.T) {
	svc := newTestUpdateService(t)
	// Store 模式内容明文：篡改最后一个字节，使数据与 central directory 记录的 CRC 不符
	raw := makeStoreZip(t, map[string]string{"hechugui-xunji.exe": "HELLO-UPDATE-EXE"})
	content := "HELLO-UPDATE-EXE"
	i := bytes.Index(raw, []byte(content))
	if i < 0 {
		t.Fatal("未在 zip 中定位到明文内容")
	}
	raw[i+len(content)-1] ^= 0xFF
	srv := serveBytes(t, raw, http.StatusOK)
	svc.baseURL = srv.URL

	if err := svc.DownloadUpdate(srv.URL); err != nil {
		t.Fatalf("DownloadUpdate 返回错误: %v", err)
	}
	st := waitForPhase(t, svc, UpdatePhaseError, 15*time.Second)
	if !strings.Contains(st.Message, "更新包校验失败") {
		t.Fatalf("期望提示更新包校验失败，实际: %s", st.Message)
	}
}

func TestDownloadUpdateRejectsOversize(t *testing.T) {
	svc := newTestUpdateService(t)
	raw := makeZip(t, map[string]string{
		"hechugui-xunji.exe": "x",
		"onnxruntime.dll":    "y",
	})
	// 两条目各谎报约 4GB → 累计超 4GB 防线
	patchCentralUncompSize(t, raw, 0xFFFFFFF0)
	srv := serveBytes(t, raw, http.StatusOK)
	svc.baseURL = srv.URL

	if err := svc.DownloadUpdate(srv.URL); err != nil {
		t.Fatalf("DownloadUpdate 返回错误: %v", err)
	}
	st := waitForPhase(t, svc, UpdatePhaseError, 15*time.Second)
	if !strings.Contains(st.Message, "更新应用失败") {
		t.Fatalf("期望提示更新应用失败，实际: %s", st.Message)
	}
}

func TestDownloadUpdateServerStatusError(t *testing.T) {
	svc := newTestUpdateService(t)
	srv := serveBytes(t, []byte("error"), http.StatusInternalServerError)
	svc.baseURL = srv.URL

	if err := svc.DownloadUpdate(srv.URL); err != nil {
		t.Fatalf("DownloadUpdate 返回错误: %v", err)
	}
	st := waitForPhase(t, svc, UpdatePhaseError, 15*time.Second)
	if !strings.Contains(st.Message, "下载失败") {
		t.Fatalf("期望提示下载失败，实际: %s", st.Message)
	}
}

func TestDownloadUpdateEmptyURL(t *testing.T) {
	svc := newTestUpdateService(t)
	if err := svc.DownloadUpdate(""); err == nil {
		t.Fatal("空下载地址应返回错误")
	}
	if got := svc.GetUpdateState().Phase; got != UpdatePhaseIdle {
		t.Fatalf("空地址不应改变状态机，当前: %s", got)
	}
}

// D-SEC-001：更新源白名单——scheme/host 与更新源不一致的下载地址一律拒绝且不改变状态机
func TestDownloadUpdateRejectsForeignURL(t *testing.T) {
	svc := newTestUpdateService(t)
	for _, u := range []string{
		"https://evil.example.com/x.zip",    // 非更新源主机
		"http://chajian.hechugui.top/x.zip", // 生产更新源的 http 明文变体（base 为 https）
		"file:///C:/Windows/notepad.exe",    // 非 http(s) scheme
	} {
		if err := svc.DownloadUpdate(u); err == nil {
			t.Fatalf("非法下载地址 %q 应被拒绝", u)
		}
	}
	if got := svc.GetUpdateState().Phase; got != UpdatePhaseIdle {
		t.Fatalf("非法地址不应改变状态机，当前: %s", got)
	}
}

// ===== 取消下载 =====

func TestCancelDownloadAndRejection(t *testing.T) {
	svc := newTestUpdateService(t)
	gate := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "4096")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(bytes.Repeat([]byte("A"), 1024))
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		<-gate // 挂住响应，等待测试取消
		_, _ = w.Write(bytes.Repeat([]byte("B"), 3072))
	}))
	t.Cleanup(func() { close(gate); srv.Close() })
	svc.baseURL = srv.URL

	if err := svc.DownloadUpdate(srv.URL); err != nil {
		t.Fatalf("DownloadUpdate 返回错误: %v", err)
	}
	waitForPhase(t, svc, UpdatePhaseDownloading, 5*time.Second)

	// 下载进行中不允许重复发起
	if err := svc.DownloadUpdate(srv.URL); err == nil {
		t.Fatal("下载进行中重复下载应被拒绝")
	}

	if err := svc.CancelDownload(); err != nil {
		t.Fatalf("CancelDownload 返回错误: %v", err)
	}
	// 取消后应回到空闲
	waitForPhase(t, svc, UpdatePhaseIdle, 10*time.Second)

	// 空闲态无下载可取消
	if err := svc.CancelDownload(); err == nil {
		t.Fatal("空闲态取消下载应返回错误")
	}
}

// ===== ApplyUpdate 守卫（不真实启动换装脚本，真实换装由端到端演练覆盖） =====

func TestApplyUpdateGuards(t *testing.T) {
	svc := newTestUpdateService(t)

	// 非 ready 阶段拒绝安装（出口按 ErrUpdateApplyFail 码翻译为通用话术）
	if err := svc.ApplyUpdate(); err == nil || !strings.Contains(err.Error(), "更新应用失败") {
		t.Fatalf("idle 阶段 ApplyUpdate 应被拒绝，实际: %v", err)
	}

	// ready 但暂存区缺少主程序 → 拒绝
	svc.setState(UpdateProgress{Phase: UpdatePhaseReady})
	if err := svc.ApplyUpdate(); err == nil || !strings.Contains(err.Error(), "暂存区缺少更新主程序") {
		t.Fatalf("暂存区缺主程序 ApplyUpdate 应被拒绝，实际: %v", err)
	}
}

// ===== bat 换装脚本生成 =====

func TestBuildCopyScript(t *testing.T) {
	svc := newTestUpdateService(t)
	staging := svc.stagingDir()
	target := t.TempDir()
	writeFile(t, filepath.Join(staging, "hechugui-xunji.exe"), "exe")
	writeFile(t, filepath.Join(staging, "onnxruntime.dll"), "dll")
	writeFile(t, filepath.Join(staging, "themes", "nova", "a.css"), "css")
	writeFile(t, filepath.Join(staging, "data", "private.db"), "secret")

	lines, err := buildCopyScript(staging, target)
	if err != nil {
		t.Fatalf("buildCopyScript 失败: %v", err)
	}
	if len(lines) != 6 { // 3 个白名单文件 × (mkdir + copy)
		t.Fatalf("期望 6 行脚本（排除非白名单文件），实际 %d 行: %v", len(lines), lines)
	}
	joined := strings.Join(lines, "\n")
	for _, want := range []string{
		filepath.Join(staging, "hechugui-xunji.exe"),
		filepath.Join(staging, "onnxruntime.dll"),
		filepath.Join(staging, "themes", "nova", "a.css"),
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("脚本缺少文件 %s\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "private.db") {
		t.Fatalf("非白名单文件不应出现在安装脚本中\n%s", joined)
	}
	for _, line := range lines {
		if !strings.Contains(line, "mkdir") && !strings.Contains(line, "copy /Y") {
			t.Fatalf("脚本行格式异常: %q", line)
		}
	}
}

func TestWriteApplyScript(t *testing.T) {
	svc := newTestUpdateService(t)
	staging := svc.stagingDir()
	target := t.TempDir()
	writeFile(t, filepath.Join(staging, "hechugui-xunji.exe"), "exe")
	lines, err := buildCopyScript(staging, target)
	if err != nil {
		t.Fatalf("buildCopyScript 失败: %v", err)
	}
	if err := svc.writeApplyScript("hechugui-xunji.exe", target, lines); err != nil {
		t.Fatalf("writeApplyScript 失败: %v", err)
	}

	bat := readFile(t, svc.batPath())
	checks := map[string]string{
		"HOSTPID 注入": fmt.Sprintf(`set "HOSTPID=%d"`, os.Getpid()),
		"等待退出双重过滤":   `tasklist /FI "PID eq %HOSTPID%" /FI "IMAGENAME eq %SELFNAME%"`,
		"copy 命令":    fmt.Sprintf(`copy /Y "%s" "%s" >nul`, filepath.Join(staging, "hechugui-xunji.exe"), filepath.Join(target, "hechugui-xunji.exe")),
		"清理暂存区":      fmt.Sprintf(`rd /s /q "%s"`, staging),
		"清理安装包":      fmt.Sprintf(`del /f /q "%s" >nul 2>&1`, svc.zipPath()),
		"拉起新版本":      fmt.Sprintf(`start "" "%s"`, filepath.Join(target, "hechugui-xunji.exe")),
		"自删脚本（最后一行）": fmt.Sprintf(`del /f /q "%s"`, svc.batPath()),
	}
	for name, want := range checks {
		if !strings.Contains(bat, want) {
			t.Fatalf("bat 缺少 %s:\n%s", name, bat)
		}
	}
	// 自删必须是最后一行
	lastLine := strings.TrimRight(bat, "\r\n")
	lastLine = lastLine[strings.LastIndexByte(lastLine, '\n')+1:]
	if lastLine != checks["自删脚本（最后一行）"] {
		t.Fatalf("bat 最后一行应为自删命令，实际: %q", lastLine)
	}
	// 全文 CRLF（脚本需在 cmd 下稳定执行）
	if strings.Contains(strings.ReplaceAll(bat, "\r\n", ""), "\n") {
		t.Fatal("bat 存在未配对 CR 的裸 LF 换行")
	}
}

// ===== 纯函数表驱动 =====

func TestDetectRootPrefix(t *testing.T) {
	cases := []struct {
		name  string
		files []string
		want  string
	}{
		{"根下直接有文件", []string{"a.exe", "b.dll"}, ""},
		{"单一内层目录", []string{"dir/a.exe", "dir/b.dll"}, "dir/"},
		{"多个顶层目录", []string{"dir/a.exe", "other/b.dll"}, ""},
		{"根文件与目录混合", []string{"a.exe", "dir/b.dll"}, ""},
		{"空包", nil, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			raw := makeZip(t, toMap(c.files))
			zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
			if err != nil {
				t.Fatalf("读取 zip 失败: %v", err)
			}
			if got := detectRootPrefix(zr.File); got != c.want {
				t.Fatalf("detectRootPrefix = %q, want %q", got, c.want)
			}
		})
	}
}

func toMap(files []string) map[string]string {
	m := map[string]string{}
	for _, f := range files {
		m[f] = "x"
	}
	return m
}

func TestCheckZipEntryName(t *testing.T) {
	// 反斜杠分隔是 Windows PowerShell Compress-Archive 的合法产物，归一化后应放行
	valid := []string{"hechugui-xunji.exe", "onnxruntime.dll", "themes/nova/theme.css", "a/b/c/d.dll", "a\\b.exe", "marketplace\\marketplace_public_key.pem"}
	for _, name := range valid {
		if err := checkZipEntryName(name); err != nil {
			t.Errorf("合法路径 %q 被误拒: %v", name, err)
		}
	}
	invalid := []string{"", "/abs.exe", "C:x.exe", "a/../b.exe", "..", "x/y/../../z.exe", "..\\evil.exe", "D:\\evil.exe"}
	for _, name := range invalid {
		if err := checkZipEntryName(name); err == nil {
			t.Errorf("危险路径 %q 未被拒绝", name)
		}
	}
}

func TestNormalizeZipEntryName(t *testing.T) {
	cases := map[string]string{
		"a\\b.exe":                "a/b.exe",
		"themes\\nova\\theme.css": "themes/nova/theme.css",
		"marketplace\\key.pem":    "marketplace/key.pem",
		"a/b.exe":                 "a/b.exe",
		".\\a.exe":                "a.exe",
		"./sub/a.exe":             "sub/a.exe",
		"hechugui-xunji.exe":      "hechugui-xunji.exe",
	}
	for in, want := range cases {
		if got := normalizeZipEntryName(in); got != want {
			t.Errorf("normalizeZipEntryName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestUpdateWhitelisted(t *testing.T) {
	allowed := []string{"hechugui-xunji.exe", "onnxruntime.dll", "themes/nova/theme.css", "Themes/NOVA/Theme.CSS", "PLUGIN.DLL", "a/b/c.dll"}
	for _, name := range allowed {
		if !updateWhitelisted(name) {
			t.Errorf("白名单路径 %q 应放行", name)
		}
	}
	blocked := []string{"data/private.db", "logs/app.log", "plugins/xxx/manifest.json", "resources/app.asar", "config.yaml", "themes", "readme.exe.bak", "malware.exe.exe.txt"}
	for _, name := range blocked {
		if updateWhitelisted(name) {
			t.Errorf("非白名单路径 %q 不应放行", name)
		}
	}
}

func TestNormalizeVersionAndMax64(t *testing.T) {
	cases := map[string]string{
		" v0.5.18 ": "0.5.18",
		"V1.2.3":    "1.2.3",
		"0.5.18":    "0.5.18",
		"":          "",
	}
	for in, want := range cases {
		if got := normalizeVersion(in); got != want {
			t.Errorf("normalizeVersion(%q) = %q, want %q", in, got, want)
		}
	}
	if max64(1, 2) != 2 || max64(2, 1) != 2 || max64(-1, -2) != -1 {
		t.Error("max64 结果错误")
	}
}

// ===== 检查更新：网络失败静默降级 =====

func TestCheckForUpdateFailsGracefully(t *testing.T) {
	svc := newTestUpdateService(t)
	svc.baseURL = serveBytes(t, []byte("boom"), http.StatusInternalServerError).URL

	res := svc.CheckForUpdate()
	if res.HasUpdate {
		t.Fatal("服务器异常时不应报告有更新")
	}
	if res.ErrorMessage == "" {
		t.Fatal("服务器异常时 ErrorMessage 应非空（前端静默降级依赖它）")
	}
	if res.CurrentVersion != kernel.AppVersion {
		t.Fatalf("CurrentVersion 应为内置版本号，实际: %s", res.CurrentVersion)
	}
}

// ===== 小工具 =====

func assertFileContent(t *testing.T, path, want string) {
	t.Helper()
	if got := readFile(t, path); got != want {
		t.Fatalf("文件 %s 内容不符: got %q want %q", path, got, want)
	}
}

func assertFileExists(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("文件应存在: %s (%v)", path, err)
	}
}

func assertNotExists(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("文件不应存在: %s", path)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取 %s 失败: %v", path, err)
	}
	return string(data)
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("创建目录失败: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("写入 %s 失败: %v", path, err)
	}
}
