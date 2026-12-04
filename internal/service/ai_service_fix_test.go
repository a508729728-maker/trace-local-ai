package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestIsNonDocFile_NonDocDirs 测试非文档目录过滤
// 修复项：RAG 检索噪声问题 - 排除非文档目录
func TestIsNonDocFile_NonDocDirs(t *testing.T) {
	nonDocPaths := []string{
		`C:\Users\test\project\node_modules\lib\index.js`,
		`C:\Users\test\project\.git\config`,
		`C:\go\pkg\mod\cache\download\@v\list`,
		`D:\project\vendor\github.com\test\test.go`,
		`C:\Users\test\.vscode\settings.json`,
		`C:\Users\test\project\__pycache__\test.pyc`,
		`C:\Users\test\project\dist\bundle.js`,
		`C:\Users\test\project\build\output.exe`,
		`C:\Users\test\project\target\release\app`,
	}
	for _, path := range nonDocPaths {
		if !isNonDocFile(path) {
			t.Errorf("isNonDocFile(%q) = false, want true (should be filtered as non-doc dir)", path)
		}
	}
}

// TestIsNonDocFile_NonDocNames 测试明确的非文档文件名过滤
// 修复项：RAG 检索噪声问题 - 排除非文档文件
func TestIsNonDocFile_NonDocNames(t *testing.T) {
	nonDocFiles := []string{
		"LICENSE",
		"LICENSE.md",
		"LICENSE.txt",
		"go.mod",
		"go.sum",
		"package.json",
		"package-lock.json",
		"Cargo.toml",
		"Cargo.lock",
		"Makefile",
		"Dockerfile",
		".gitignore",
		".gitattributes",
		".editorconfig",
		"tags.txt",
		"tags",
		"README.md",
	}
	for _, file := range nonDocFiles {
		if !isNonDocFile(file) {
			t.Errorf("isNonDocFile(%q) = false, want true (should be filtered as non-doc file)", file)
		}
	}
}

// TestIsNonDocFile_NonDocExtensions 测试非文档扩展名过滤
// 修复项：RAG 检索噪声问题 - 排除纯源码/配置文件
func TestIsNonDocFile_NonDocExtensions(t *testing.T) {
	nonDocFiles := []string{
		`C:\test\main.go`,
		`C:\test\app.py`,
		`C:\test\config.json`,
		`C:\test\settings.yaml`,
		`C:\test\app.exe`,
		`C:\test\lib.dll`,
		`C:\test\styles.css`,
		`C:\test\app.ts`,
		`C:\test\index.js`,
		`C:\test\app.rs`,
	}
	for _, file := range nonDocFiles {
		if !isNonDocFile(file) {
			t.Errorf("isNonDocFile(%q) = false, want true (should be filtered as non-doc extension)", file)
		}
	}
}

// TestIsNonDocFile_DocFiles 测试正常文档文件不应被过滤
// 修复项：RAG 检索噪声问题 - 确保正常文档不被误过滤
func TestIsNonDocFile_DocFiles(t *testing.T) {
	docFiles := []string{
		`D:\docs\架构重构方案.md`,
		`D:\docs\周报.txt`,
		`C:\Users\test\Documents\会议纪要.docx`,
		`E:\notes\学习笔记.pdf`,
		`D:\知识库\Go语言入门.md`,
	}
	for _, file := range docFiles {
		if isNonDocFile(file) {
			t.Errorf("isNonDocFile(%q) = true, want false (should NOT be filtered as non-doc)", file)
		}
	}
}

// TestAddSourceLabels_SingleEntry 测试单条搜索结果的来源标注
// 修复项3：来源标注格式修复
func TestAddSourceLabels_SingleEntry(t *testing.T) {
	input := "1. 文件路径：D:\\docs\\test.md\n内容：这是测试内容\n相关度：0.85"
	result := addSourceLabels(input)
	if !strings.Contains(result, "[来源1]") {
		t.Errorf("addSourceLabels() should contain '[来源1]', got: %s", result)
	}
}

// TestAddSourceLabels_MultipleEntries 测试多条搜索结果的来源标注
// 修复项3：来源标注格式修复
func TestAddSourceLabels_MultipleEntries(t *testing.T) {
	input := `1. 文件路径：D:\docs\test1.md
内容：测试内容1
相关度：0.85

2. 文件路径：D:\docs\test2.md
内容：测试内容2
相关度：0.78

3. 文件路径：D:\docs\test3.md
内容：测试内容3
相关度：0.72`
	result := addSourceLabels(input)
	if !strings.Contains(result, "[来源1]") {
		t.Errorf("addSourceLabels() should contain '[来源1]', got: %s", result)
	}
	if !strings.Contains(result, "[来源2]") {
		t.Errorf("addSourceLabels() should contain '[来源2]', got: %s", result)
	}
	if !strings.Contains(result, "[来源3]") {
		t.Errorf("addSourceLabels() should contain '[来源3]', got: %s", result)
	}
}

// TestAddSourceLabels_EmptyInput 测试空输入
// 修复项3：来源标注格式修复
func TestAddSourceLabels_EmptyInput(t *testing.T) {
	result := addSourceLabels("")
	if result != "" {
		t.Errorf("addSourceLabels(\"\") should return empty string, got: %s", result)
	}
}

// TestExecuteTool_CreateFile_EmptyContent 测试 create_file 工具空内容拦截
func TestExecuteTool_CreateFile_EmptyContent(t *testing.T) {
	s := &AIService{}
	// 空字符串
	result := s.executeTool(context.Background(), "create_file", `{"file_path":"D:\\test.txt","content":""}`)
	if !strings.Contains(result, "错误") || !strings.Contains(result, "不能为空") {
		t.Errorf("create_file with empty content should return error, got: %s", result)
	}
	// 纯空格
	result = s.executeTool(context.Background(), "create_file", `{"file_path":"D:\\test.txt","content":"   "}`)
	if !strings.Contains(result, "错误") || !strings.Contains(result, "不能为空") {
		t.Errorf("create_file with whitespace-only content should return error, got: %s", result)
	}
	// 纯换行
	result = s.executeTool(context.Background(), "create_file", `{"file_path":"D:\\test.txt","content":"\n\n\n"}`)
	if !strings.Contains(result, "错误") || !strings.Contains(result, "不能为空") {
		t.Errorf("create_file with newline-only content should return error, got: %s", result)
	}
}

// newSafeTestDir 在用户主目录下创建测试临时目录。
// V3 整改后系统 Temp（os.TempDir）位于 AppData 敏感路径内，AI 文件工具不再允许操作，
// 因此测试临时目录需放在主目录下的普通位置（如 .hechugui_ai_tool_test）。
func newSafeTestDir(t *testing.T, prefix string) string {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Fatalf("cannot get user home dir: %v", err)
	}
	dir := filepath.Join(home, prefix)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatalf("failed to create test dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// TestExecuteTool_CreateFile_Local 测试 create_file 直接本地执行（act 优先路径已删除）
func TestExecuteTool_CreateFile_Local(t *testing.T) {
	s := &AIService{}

	tmpDir := newSafeTestDir(t, ".hechugui_create_file_test")
	targetPath := filepath.Join(tmpDir, "test.txt")
	content := "这是测试内容"
	argsJSON := `{"file_path":"` + strings.ReplaceAll(targetPath, "\\", "\\\\") + `","content":"` + content + `"}`

	result := s.executeTool(context.Background(), "create_file", argsJSON)
	if !strings.Contains(result, "文件创建成功") {
		t.Errorf("create_file should return success message, got: %s", result)
	}

	// 验证文件确实被创建了
	data, err := os.ReadFile(targetPath)
	if err != nil {
		t.Errorf("File should be created locally, but read failed: %v", err)
	}
	if string(data) != content {
		t.Errorf("File content mismatch, got: %s, want: %s", string(data), content)
	}
}

// TestExecuteTool_DeleteFile_Local 测试 delete_file 直接本地执行（act 优先路径已删除）
func TestExecuteTool_DeleteFile_Local(t *testing.T) {
	s := &AIService{}

	tmpDir := newSafeTestDir(t, ".hechugui_delete_file_test")
	targetPath := filepath.Join(tmpDir, "to-delete.txt")
	if err := os.WriteFile(targetPath, []byte("test"), 0644); err != nil {
		t.Fatalf("Failed to create test file: %v", err)
	}

	argsJSON := `{"file_path":"` + strings.ReplaceAll(targetPath, "\\", "\\\\") + `"}`

	result := s.executeTool(context.Background(), "delete_file", argsJSON)
	if !strings.Contains(result, "文件删除成功") {
		t.Errorf("delete_file should return success message, got: %s", result)
	}

	// 验证文件确实被删除了
	if _, err := os.Stat(targetPath); !os.IsNotExist(err) {
		t.Errorf("File should be deleted locally, but still exists")
	}
}

// TestExecuteTool_SearchFiles_NoResults 测试 search_files 无结果时的结构化信号
// P0 门控管线：无命中不再返回长解释，避免模型把「检索失败原因」转述给用户
func TestExecuteTool_SearchFiles_NoResults(t *testing.T) {
	s := &AIService{} // 无 pluginManager 和 searchService，searchKnowledgeBase 和 searchFiles 都返回空

	result := s.executeTool(context.Background(), "search_files", `{"query":"不存在的关键词xyz"}`)
	if !strings.Contains(result, "[NO_LOCAL_MATCH]") {
		t.Errorf("search_files with no results should return structured no-match signal, got: %s", result)
	}
	if strings.Contains(result, "可能的原因") {
		t.Errorf("search_files no-match result should not list possible reasons, got: %s", result)
	}
}

// TestExecuteTool_UnknownTool 测试未知工具名
func TestExecuteTool_UnknownTool(t *testing.T) {
	s := &AIService{}
	result := s.executeTool(context.Background(), "unknown_tool", `{}`)
	if !strings.Contains(result, "未知工具") {
		t.Errorf("executeTool with unknown tool should return 'unknown tool' message, got: %s", result)
	}
}

// TestFCUnsupportedError 测试 FC 不兼容错误类型
// 修复项：模型 Function Calling 不兼容 - 放弃兜底逻辑
func TestFCUnsupportedError(t *testing.T) {
	innerErr := &mockError{msg: "model does not support function calling"}
	fcErr := &FCUnsupportedError{innerErr: innerErr}

	if !IsFCUnsupportedError(fcErr) {
		t.Error("IsFCUnsupportedError should return true for FCUnsupportedError")
	}
	if fcErr.Error() != "model does not support function calling" {
		t.Errorf("FCUnsupportedError.Error() = %q, want %q", fcErr.Error(), "model does not support function calling")
	}
	if fcErr.Unwrap() != innerErr {
		t.Error("FCUnsupportedError.Unwrap() should return inner error")
	}

	// 普通错误不应被识别为 FCUnsupportedError
	normalErr := &mockError{msg: "network error"}
	if IsFCUnsupportedError(normalErr) {
		t.Error("IsFCUnsupportedError should return false for normal error")
	}
}

// mockError 模拟错误类型用于测试
type mockError struct {
	msg string
}

func (e *mockError) Error() string {
	return e.msg
}
