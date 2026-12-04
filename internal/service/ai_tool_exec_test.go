package service

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/database"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/repository"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// TestExecuteTool_SearchFiles 测试 search_files 工具（无插件时返回未找到）
func TestExecuteTool_SearchFiles(t *testing.T) {
	s := &AIService{}
	argsJSON, _ := json.Marshal(map[string]string{"query": "test"})
	result := s.executeTool(context.Background(), "search_files", string(argsJSON))

	// 在没有插件管理器时，应返回未找到的提示
	if result == "" {
		t.Error("expected non-empty result for search_files")
	}
}

// TestExecuteTool_ReadFile 测试 read_file 工具
func TestExecuteTool_ReadFile(t *testing.T) {
	s := &AIService{}
	argsJSON, _ := json.Marshal(map[string]string{
		"file_path": "C:\\nonexistent_file.txt",
	})
	result := s.executeTool(context.Background(), "read_file", string(argsJSON))

	if result == "" {
		t.Error("expected non-empty result for read_file")
	}
}

// TestExecuteTool_AskUser 测试 ask_user 工具
func TestExecuteTool_AskUser(t *testing.T) {
	s := &AIService{}
	argsJSON, _ := json.Marshal(map[string]string{
		"question": "请问你要创建什么文件？",
	})
	result := s.executeTool(context.Background(), "ask_user", string(argsJSON))

	expectedPrefix := "ASK_USER:请问你要创建什么文件？"
	if result != expectedPrefix {
		t.Errorf("expected %q, got %q", expectedPrefix, result)
	}
}

// TestExecuteTool_ListDirectory 测试 list_directory 工具
func TestExecuteTool_ListDirectory(t *testing.T) {
	s := &AIService{}
	argsJSON, _ := json.Marshal(map[string]string{
		"dir_path": "C:\\nonexistent_dir_12345",
	})
	result := s.executeTool(context.Background(), "list_directory", string(argsJSON))

	if result == "" {
		t.Error("expected non-empty result for list_directory")
	}
}

// TestExecuteTool_Unknown 测试未知工具
func TestExecuteTool_Unknown(t *testing.T) {
	s := &AIService{}
	result := s.executeTool(context.Background(), "unknown_tool", "{}")

	if result == "" {
		t.Error("expected non-empty result for unknown tool")
	}
}

// TestExecuteTool_InvalidJSON 测试无效 JSON 参数
func TestExecuteTool_InvalidJSON(t *testing.T) {
	s := &AIService{}
	result := s.executeTool(context.Background(), "search_files", "not valid json")

	if result == "" {
		t.Error("expected error message for invalid json")
	}
}

// TestExecuteTool_SkillPrefix 测试 skill_ 前缀动态技能
func TestExecuteTool_SkillPrefix(t *testing.T) {
	s := &AIService{}
	result := s.executeTool(context.Background(), "skill_test_skill", "{}")

	// 无插件管理器时应返回错误
	if result == "" {
		t.Error("expected non-empty result for skill tool")
	}
}

// ---------- 文件路径安全：符号链接 / junction（§6.1 必补单元测试） ----------

// mustTempDirInHome 将 USERPROFILE/HOME 重定向到测试临时目录（os.UserHomeDir 的基准），
// 并在该 home 内创建工作目录返回 (home, dir)。
// fakeHome 的选址约束：① 不能用 t.TempDir()——Windows 下其位于 %TEMP%（AppData 内），
// home 本身就命中敏感段黑名单，所有用例会被误拒；② 不能写真实用户主目录根——沙箱/CI
// 通常禁止在 C:\Users\<user> 下落盘。故在包源码目录（工作区内、无敏感段）下落盘，
// 既保留"home 内路径解析 + 链接逃逸"的测试语义，又不污染真实环境。
func mustTempDirInHome(t *testing.T) (string, string) {
	t.Helper()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	fakeHome, err := os.MkdirTemp(cwd, "hechugui-home-test-*")
	if err != nil {
		t.Fatalf("MkdirTemp fake home: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(fakeHome) })
	t.Setenv("USERPROFILE", fakeHome) // Windows：os.UserHomeDir 读 USERPROFILE
	t.Setenv("HOME", fakeHome)        // 类 Unix：os.UserHomeDir 读 HOME
	dir, err := os.MkdirTemp(fakeHome, "hechugui-path-test-*")
	if err != nil {
		t.Fatalf("MkdirTemp in home: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return fakeHome, dir
}

// createDirLink 创建目录链接：优先符号链接；Windows 无符号链接权限（非管理员且未开
// 开发者模式）时降级为 junction（mklink /J 无需特权）。EvalSymlinks 对两者都会解析
// reparse point，逃逸校验行为一致，故合并处理；均失败则跳过用例。
func createDirLink(t *testing.T, link, target string) {
	t.Helper()
	if err := os.Symlink(target, link); err == nil {
		return
	}
	// Windows/Go 已知怪癖：os.Symlink 实际创建成功却返回 ERROR_ALREADY_EXISTS
	// （reparse point 已建立，内部二次校验误报"已存在"）。链接真实存在即视为成功，
	// 避免符号链接可用却误降级/跳过。
	if fi, statErr := os.Lstat(link); statErr == nil && fi.Mode()&os.ModeSymlink != 0 {
		return
	}
	if runtime.GOOS == "windows" {
		// 多参数传递：Go 会对含空格参数自动加引号；若将整条命令拼成单字符串，
		// 内层引号会被 Go 转义成 \"，cmd 无法识别（报"语法不正确"）
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err == nil {
			return
		} else {
			t.Skipf("cannot create dir symlink or junction: %s", strings.TrimSpace(string(out)))
		}
	}
	t.Skip("dir symlink not supported on this platform")
}

// eqPath 跨平台路径比较（Windows 忽略大小写差异，与 isSafeManagedPath 口径一致）
func eqPath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// TestResolveSafePath_Basics 覆盖基础正反例：home 内允许、home 外拒绝、空路径拒绝
func TestResolveSafePath_Basics(t *testing.T) {
	home, dir := mustTempDirInHome(t)

	// home 内真实文件（相对路径形式）→ 允许，且返回非空解析路径
	file := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(file, []byte("hello"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	rel, err := filepath.Rel(home, file)
	if err != nil {
		t.Fatalf("Rel: %v", err)
	}
	if got, ok := resolveSafePath(rel); !ok || got == "" {
		t.Errorf("home-inside relative path %q should be allowed, got %q ok=%v", rel, got, ok)
	}

	// home 外真实目录（home 父目录必然存在）→ 拒绝
	if got, ok := resolveSafePath(filepath.Dir(home)); ok || got != "" {
		t.Errorf("path outside home should be rejected, got %q ok=%v", got, ok)
	}

	// 空路径 → 拒绝
	if got, ok := resolveSafePath("   "); ok || got != "" {
		t.Errorf("empty path should be rejected, got %q ok=%v", got, ok)
	}
}

// TestResolveSafePath_DotDotEscape 拒绝 .. 路径穿越
func TestResolveSafePath_DotDotEscape(t *testing.T) {
	_, dir := mustTempDirInHome(t)
	// home/hechugui-path-test-x/../../victim.txt Clean 后落在 home 外
	escape := filepath.Join(dir, "..", "..", "victim.txt")
	if got, ok := resolveSafePath(escape); ok || got != "" {
		t.Errorf("dotdot escape should be rejected, got %q ok=%v", got, ok)
	}
}

// TestResolveSafePath_SensitiveSegments 敏感段黑名单：命中即拒绝（含大小写绕过尝试），
// 且逐段精确匹配不误伤普通文件名
func TestResolveSafePath_SensitiveSegments(t *testing.T) {
	for _, p := range []string{
		"AppData/Roaming/secret.txt",
		"appdata/roaming/secret.txt", // 小写绕过尝试
		"projects/.ssh/id_rsa",       // 精确段匹配
	} {
		if got, ok := resolveSafePath(p); ok || got != "" {
			t.Errorf("sensitive path %q should be rejected, got %q ok=%v", p, got, ok)
		}
	}

	// hitsSensitivePath 纯函数级：文件名含敏感词但路径段不精确相等时不得误伤
	if hitsSensitivePath(filepath.Join("notes", "system32.dll.bak")) {
		t.Error("ordinary filename containing sensitive word should NOT hit blacklist")
	}
}

// TestResolveSafePath_SymlinkInsideHome_Allowed home 内目录链接指向 home 内目标 →
// 允许，且必须解析为真实目标路径（调用方拿到的是 resolved，而非链接路径）
func TestResolveSafePath_SymlinkInsideHome_Allowed(t *testing.T) {
	_, dir := mustTempDirInHome(t)
	inside := filepath.Join(dir, "inside")
	if err := os.MkdirAll(inside, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	targetFile := filepath.Join(inside, "data.txt")
	if err := os.WriteFile(targetFile, []byte("ok"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	createDirLink(t, filepath.Join(dir, "ln-inside"), inside)
	got, ok := resolveSafePath(filepath.Join(dir, "ln-inside", "data.txt"))
	if !ok {
		t.Fatalf("in-home symlink should be allowed, got %q", got)
	}
	if !eqPath(got, targetFile) {
		t.Errorf("should resolve to real target %q, got %q", targetFile, got)
	}
}

// TestResolveSafePath_SymlinkEscapeOutsideHome_Rejected home 内链接指向 home 外 →
// 拒绝（链接下文件无需真实存在：evalSymlinksSafe 回退解析父目录即已逃逸）
func TestResolveSafePath_SymlinkEscapeOutsideHome_Rejected(t *testing.T) {
	home, dir := mustTempDirInHome(t)
	createDirLink(t, filepath.Join(dir, "ln-escape"), filepath.Dir(home))

	if got, ok := resolveSafePath(filepath.Join(dir, "ln-escape", "outside.txt")); ok || got != "" {
		t.Errorf("symlink escape outside home must be rejected, got %q ok=%v", got, ok)
	}
}

// TestResolveSafePath_SymlinkToSensitiveDir_Rejected home 内链接指向敏感目录
// （AppData）且链接下目标真实存在 → 解析后命中黑名单，拒绝
func TestResolveSafePath_SymlinkToSensitiveDir_Rejected(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("AppData is a Windows-specific sensitive segment")
	}
	home, dir := mustTempDirInHome(t)
	appData := filepath.Join(home, "AppData")
	// 重定向的 home 内自建 AppData/Roaming 结构，保证用例在任何机器可真实跑通
	if err := os.MkdirAll(filepath.Join(appData, "Roaming"), 0o755); err != nil {
		t.Fatalf("MkdirAll AppData/Roaming: %v", err)
	}
	// 在 AppData/Roaming 下放真实探测文件，确保 EvalSymlinks 全链路成功、
	// 真正走到"解析后命中黑名单"分支而非"无法解析"分支
	probe := filepath.Join(appData, "Roaming", "hechugui-path-probe.txt")
	if err := os.WriteFile(probe, []byte("probe"), 0o644); err != nil {
		t.Fatalf("WriteFile probe: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(probe) })

	createDirLink(t, filepath.Join(dir, "ln-appdata"), appData)
	if got, ok := resolveSafePath(filepath.Join(dir, "ln-appdata", "Roaming", "hechugui-path-probe.txt")); ok || got != "" {
		t.Errorf("symlink to sensitive dir must be rejected, got %q ok=%v", got, ok)
	}
}

// TestResolveSafePath_NewFileParentFallback_Allowed create_file 场景：新文件不存在但
// 父目录存在 → evalSymlinksSafe 回退父目录解析，应允许
func TestResolveSafePath_NewFileParentFallback_Allowed(t *testing.T) {
	_, dir := mustTempDirInHome(t)
	newFile := filepath.Join(dir, "new.txt")
	got, ok := resolveSafePath(newFile)
	if !ok {
		t.Fatalf("create-new-file in existing dir should be allowed, got %q", got)
	}
	if !eqPath(got, newFile) {
		t.Errorf("resolved path %q should match input %q", got, newFile)
	}
}

// TestResolveSafePath_MissingParent_Rejected 父目录不存在 → 无法解析，拒绝
// （防止 create_file 在无效挂载点/拼写错误的目录下静默创建）
func TestResolveSafePath_MissingParent_Rejected(t *testing.T) {
	_, dir := mustTempDirInHome(t)
	if got, ok := resolveSafePath(filepath.Join(dir, "no-such-dir", "new.txt")); ok || got != "" {
		t.Errorf("path with missing parent dir should be rejected, got %q ok=%v", got, ok)
	}
}

// ---------- read_file 索引授权通道②（resolveIndexedReadPath） ----------

// mustIndexedService 构造带真实 Pebble 索引的 AIService（同包直构结构体，
// 绕过 NewSearchService 对 config/logger 的强依赖），并将 paths 登记进索引。
// 返回 (service, IndexRepo)——后者供墓碑用例走生产同款 MarkDeleted 流程。
func mustIndexedService(t *testing.T, paths ...string) (*AIService, *repository.IndexRepo) {
	t.Helper()
	db, err := database.NewDB(filepath.Join(t.TempDir(), "hechugui-test-db"))
	if err != nil {
		t.Fatalf("NewDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	idx := repository.NewIndexRepo(db)
	if len(paths) > 0 {
		records := make([]model.FileIndexRecord, 0, len(paths))
		for _, p := range paths {
			records = append(records, model.FileIndexRecord{
				Path:     p,
				Name:     filepath.Base(p),
				Drive:    utils.GetDriveLetter(p),
				FileType: "file",
			})
		}
		if err := idx.BatchInsert(records); err != nil {
			t.Fatalf("BatchInsert: %v", err)
		}
	}
	return &AIService{searchService: &SearchService{repo: repository.NewSearchRepo(db)}}, idx
}

// mustDirOutsideHome 在 fake home 之外（包源码目录）创建目录并返回路径。
// 选址约束与 mustTempDirInHome 一致：避开 AppData 等敏感段，且确保不在 home 内，
// 使通道① resolveSafePath 必然拒绝、用例真实走到通道②。
func mustDirOutsideHome(t *testing.T) string {
	t.Helper()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	dir, err := os.MkdirTemp(cwd, "hechugui-idx-test-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// TestResolveIndexedReadPath_IndexedOutsideHome_Allowed 索引已收录的 home 外文件 →
// 通道②放行，且端到端 executeTool("read_file") 能读回全文
// （回归用户反馈场景：检索能命中、读全文不再被拒）
func TestResolveIndexedReadPath_IndexedOutsideHome_Allowed(t *testing.T) {
	mustTempDirInHome(t) // 仅重定向 home；indexed 文件故意放在 home 外
	dir := mustDirOutsideHome(t)
	file := filepath.Join(dir, "indexed.txt")
	if err := os.WriteFile(file, []byte("indexed content"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	s, _ := mustIndexedService(t, file)

	// 前置确认：通道① 拒绝该路径，保证用例真实走通道②
	if got, ok := resolveSafePath(file); ok {
		t.Fatalf("precondition failed: %q should be rejected by channel-1, got %q", file, got)
	}

	got, ok := s.resolveIndexedReadPath(file)
	if !ok || !eqPath(got, file) {
		t.Fatalf("indexed file should be allowed, got %q ok=%v", got, ok)
	}

	// 端到端：read_file 读回全文
	argsJSON, _ := json.Marshal(map[string]string{"file_path": file})
	result := s.executeTool(context.Background(), "read_file", string(argsJSON))
	if !strings.Contains(result, "indexed content") {
		t.Errorf("read_file should return indexed file content, got %q", result)
	}
}

// TestResolveIndexedReadPath_NotIndexed_Rejected 未收录的 home 外文件 → 双通道均拒，
// 报错文案含授权范围说明与"添加到索引"出路提示
func TestResolveIndexedReadPath_NotIndexed_Rejected(t *testing.T) {
	mustTempDirInHome(t)
	dir := mustDirOutsideHome(t)
	file := filepath.Join(dir, "not-indexed.txt")
	if err := os.WriteFile(file, []byte("secret"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	s, _ := mustIndexedService(t) // 空索引
	if _, ok := s.resolveIndexedReadPath(file); ok {
		t.Error("non-indexed file must be rejected")
	}

	argsJSON, _ := json.Marshal(map[string]string{"file_path": file})
	result := s.executeTool(context.Background(), "read_file", string(argsJSON))
	for _, want := range []string{"读取文件失败", "已加入主程序索引", "添加到索引"} {
		if !strings.Contains(result, want) {
			t.Errorf("error message should contain %q, got %q", want, result)
		}
	}
}

// TestResolveIndexedReadPath_Tombstone_Rejected 墓碑记录不授权：
// 走生产同款 MarkDeleted 流程后，GetMany 过滤墓碑 → 通道②拒绝
func TestResolveIndexedReadPath_Tombstone_Rejected(t *testing.T) {
	mustTempDirInHome(t)
	dir := mustDirOutsideHome(t)
	file := filepath.Join(dir, "tombstone.txt")
	if err := os.WriteFile(file, []byte("gone"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	s, idx := mustIndexedService(t, file)
	if err := idx.MarkDeleted(file); err != nil {
		t.Fatalf("MarkDeleted: %v", err)
	}
	if _, ok := s.resolveIndexedReadPath(file); ok {
		t.Error("tombstoned index record must not authorize read")
	}
}

// TestResolveIndexedReadPath_Guards 敏感段 / 相对路径 / searchService 为 nil 时拒绝
func TestResolveIndexedReadPath_Guards(t *testing.T) {
	home, _ := mustTempDirInHome(t)

	// 敏感段即使已收录也拒绝（黑名单优先于索引授权）
	sensitive := filepath.Join(home, "AppData", "Roaming", "leaked.txt")
	if err := os.MkdirAll(filepath.Dir(sensitive), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	s, _ := mustIndexedService(t, sensitive)
	if _, ok := s.resolveIndexedReadPath(sensitive); ok {
		t.Error("indexed sensitive path must be rejected")
	}

	// 相对路径不适用通道②（索引记录均为绝对路径）
	if _, ok := s.resolveIndexedReadPath(filepath.Join("relative", "file.txt")); ok {
		t.Error("relative path must be rejected")
	}

	// searchService 为 nil（未初始化降级搜索）→ 拒绝而非 panic
	bare := &AIService{}
	if _, ok := bare.resolveIndexedReadPath(`C:\some\file.txt`); ok {
		t.Error("nil searchService must be rejected")
	}
}
