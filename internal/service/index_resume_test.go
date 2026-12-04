package service

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/database"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/repository"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// TestResumeStart 续扫起点计算：命中断点从其父目录开始，未命中/空断点保持原根
func TestResumeStart(t *testing.T) {
	// 空断点：原样返回
	if got := resumeStart(nil, `C:\`); got != `C:\` {
		t.Errorf("empty resume: want C:\\ got %q", got)
	}

	resume := map[string]string{"D:": `D:\data\a\b.txt`}

	// 未命中的盘：原样返回
	if got := resumeStart(resume, `C:\`); got != `C:\` {
		t.Errorf("missed drive: want C:\\ got %q", got)
	}

	// 命中断点：从断点文件父目录续扫
	if got := resumeStart(resume, `D:\`); got != `D:\data\a` {
		t.Errorf("hit drive: want D:\\data\\a got %q", got)
	}

	// 断点值为空串：按未命中处理
	resume["C:"] = ""
	if got := resumeStart(resume, `C:\`); got != `C:\` {
		t.Errorf("empty path entry: want C:\\ got %q", got)
	}
}

// TestCheckpointRoundTrip 断点保存/读取/清除往返（含跨盘共存与同盘覆盖推进）
func TestCheckpointRoundTrip(t *testing.T) {
	db, err := database.NewDB(filepath.Join(t.TempDir(), "cp-db"))
	if err != nil {
		t.Fatalf("NewDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	is := &IndexService{
		config: NewConfigService(repository.NewConfigRepo(db)),
		logger: utils.NewLogger(),
	}

	is.saveCheckpoint(`C:\a\b\c.txt`, 100)
	is.saveCheckpoint(`D:\x\y.txt`, 120)
	is.saveCheckpoint(`C:\a\b\d.txt`, 130) // 同盘覆盖推进

	cp := is.loadCheckpoints()
	if cp["C:"] != `C:\a\b\d.txt` {
		t.Errorf("C: checkpoint = %q, want %q", cp["C:"], `C:\a\b\d.txt`)
	}
	if cp["D:"] != `D:\x\y.txt` {
		t.Errorf("D: checkpoint = %q, want %q", cp["D:"], `D:\x\y.txt`)
	}
	if len(cp) != 2 {
		t.Errorf("checkpoint drives = %d, want 2", len(cp))
	}

	// 清除后应为 nil（AutoRebuildIndex 按 len>0 判断无断点，走全量扫描）
	is.clearCheckpoint()
	if is.loadCheckpoints() != nil {
		t.Error("checkpoint should be nil after clear")
	}
}

// mustScanTempDir 创建策略扫描用的 fixture 目录。不能用 t.TempDir()——Windows 下它
// 位于 %TEMP%（C:\Users\...\AppData\Local\Temp），命中 strategy.go 排除表的 \AppData\
// 段，WalkDir 会 SkipDir 滤掉全部 fixture 导致 0 记录。故落在包源码目录下
// （工作区盘、无排除段命中），与 ai_tool_exec_test.go 的 mustTempDirInHome 同款选址策略。
func mustScanTempDir(t *testing.T) string {
	t.Helper()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	root, err := os.MkdirTemp(cwd, "cptest-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	return root
}

// TestOnFlushedCheckpointAligned 验证 OnFlushed 回调与落盘边界对齐：
// 回调收到的路径必须已在数据库中（断点=已确认落盘的文件，这是续扫零遗漏的前提）
func TestOnFlushedCheckpointAligned(t *testing.T) {
	db, err := database.NewDB(filepath.Join(t.TempDir(), "flush-db"))
	if err != nil {
		t.Fatalf("NewDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	repo := repository.NewIndexRepo(db)
	strategy := NewRecursiveIndexStrategy(repo, utils.NewLogger())

	root := mustScanTempDir(t)
	// 30 个文件（不足 batch 500，走盘尾刷路径触发 OnFlushed）
	for i := 0; i < 30; i++ {
		name := filepath.Join(root, fmt.Sprintf("f%02d.txt", i))
		if err := os.WriteFile(name, []byte("x"), 0o644); err != nil {
			t.Fatalf("write fixture: %v", err)
		}
	}

	var lastFlushed string
	_, err = strategy.ExecuteStream(context.Background(), "drive", root,
		func(model.FileIndexRecord) error { return nil }, nil,
		StreamOptions{OnFlushed: func(lastPath string) { lastFlushed = lastPath }})
	if err != nil {
		t.Fatalf("ExecuteStream: %v", err)
	}
	if lastFlushed == "" {
		t.Fatal("OnFlushed was never called")
	}

	// 回调路径必须已落盘可查
	if _, err := repo.Get(lastFlushed); err != nil {
		t.Errorf("flushed path %q not found in db: %v", lastFlushed, err)
	}
}

// TestResumeScanStartsFromCheckpoint 断点续扫起点生效：
// 第二次扫描的记录必须全部落在断点父目录之内（父目录之前已入库区不再重扫）
func TestResumeScanStartsFromCheckpoint(t *testing.T) {
	db, err := database.NewDB(filepath.Join(t.TempDir(), "resume-db"))
	if err != nil {
		t.Fatalf("NewDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	repo := repository.NewIndexRepo(db)
	strategy := NewRecursiveIndexStrategy(repo, utils.NewLogger())

	root := mustScanTempDir(t)
	// 子目录 a、b（WalkDir 字典序 a 先于 b）：第一次全量扫描的尾刷批末路径
	// 必然是 b 目录内最后一个文件（WalkDir 序最后处理），用它作为断点
	if err := os.MkdirAll(filepath.Join(root, "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"a", "b"} {
		for i := 0; i < 3; i++ {
			name := filepath.Join(root, dir, fmt.Sprintf("f%d.txt", i))
			if err := os.WriteFile(name, []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}

	var lastFlushed string
	_, err = strategy.ExecuteStream(context.Background(), "drive", root,
		func(model.FileIndexRecord) error { return nil }, nil,
		StreamOptions{OnFlushed: func(lastPath string) { lastFlushed = lastPath }})
	if err != nil {
		t.Fatalf("first scan: %v", err)
	}
	if lastFlushed == "" {
		t.Fatal("OnFlushed was never called")
	}

	// 以首扫尾刷批末路径为断点，构造盘级 Resume map，验证续扫起点
	resume := map[string]string{strings.ToUpper(filepath.VolumeName(root)): lastFlushed}
	wantStart := filepath.Dir(lastFlushed)
	if wantStart == root {
		t.Fatalf("checkpoint %q should be inside a subdirectory of %q", lastFlushed, root)
	}

	var seen []string
	_, err = strategy.ExecuteStream(context.Background(), "drive", root,
		func(rec model.FileIndexRecord) error {
			seen = append(seen, rec.Path)
			return nil
		}, nil, StreamOptions{ResumeDrives: resume})
	if err != nil {
		t.Fatalf("resume scan: %v", err)
	}

	if len(seen) == 0 {
		t.Fatal("resume scan indexed nothing")
	}
	for _, p := range seen {
		if !strings.HasPrefix(p, wantStart) {
			t.Errorf("resumed record %q outside checkpoint dir %q (checkpoint=%q)", p, wantStart, lastFlushed)
		}
	}
}
