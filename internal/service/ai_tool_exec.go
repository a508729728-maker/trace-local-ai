package service

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/a508729728-maker/trace-local-ai/internal/extract"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

// flexInt 兼容大模型把数值参数序列化为字符串或浮点的场景。
// 典型：Schema 声明为 integer，但部分模型仍输出 {"top_k":"8"}；直接 Unmarshal 到 int
// 会报 "cannot unmarshal string into Go struct field ... of type int"，导致工具调用整体失败。
type flexInt int

func (f *flexInt) UnmarshalJSON(data []byte) error {
	s := strings.TrimSpace(string(data))
	if s == "" || s == "null" {
		return nil
	}
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	if s == "" {
		return nil
	}
	if n, err := strconv.Atoi(s); err == nil {
		*f = flexInt(n)
		return nil
	}
	// 兼容 "8.0" / 8.0 这类浮点写法（截断取整）
	fl, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return fmt.Errorf("invalid integer %q", s)
	}
	*f = flexInt(int(fl))
	return nil
}

// isSafeManagedPath 校验 AI 文件工具可操作的路径是否位于用户主目录内（S-02/C-4 修复）：
// - 绝对路径指向主目录之外直接拒绝（防越权写删系统/任意目录）
// - 相对路径基于用户主目录解析
// - 拒绝 .. 路径穿越（Windows 下忽略大小写差异）
func isSafeManagedPath(rawPath string) bool {
	if strings.TrimSpace(rawPath) == "" {
		return false
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return false
	}
	var abs string
	if filepath.IsAbs(rawPath) {
		abs = filepath.Clean(rawPath)
	} else {
		abs = filepath.Join(home, filepath.Clean(rawPath))
	}
	// Windows 下统一小写比较，避免大小写差异绕过
	base, target := home, abs
	if runtime.GOOS == "windows" {
		base = strings.ToLower(base)
		target = strings.ToLower(target)
	}
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

// sensitivePathSegments 敏感路径段黑名单（V3 整改：防 LLM 读取/篡改用户私密文件）
// 逐段精确匹配（不包含匹配，避免误伤普通文件名），命中即拒绝。
var sensitivePathSegments = []string{
	".ssh", ".aws", ".gnupg", ".kube", ".docker",
	"AppData", "Application Data", "Cookies", "Local Settings",
	"Program Files", "Windows", "System32",
}

// maxCreateFileSize create_file 内容大小上限（V3 整改：10MB）
const maxCreateFileSize = 10 * 1024 * 1024

// hitsSensitivePath 检查路径是否命中敏感目录段（大小写不敏感）
func hitsSensitivePath(abs string) bool {
	segs := strings.FieldsFunc(filepath.Clean(abs), func(r rune) bool {
		return r == '/' || r == '\\'
	})
	for _, seg := range segs {
		for _, s := range sensitivePathSegments {
			if strings.EqualFold(seg, s) {
				return true
			}
		}
	}
	return false
}

// evalSymlinksSafe 解析路径符号链接；目标不存在时（如 create_file 的新文件）解析其父目录
func evalSymlinksSafe(abs string) (string, error) {
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved, nil
	}
	resolvedDir, err := filepath.EvalSymlinks(filepath.Dir(abs))
	if err != nil {
		return "", fmt.Errorf("cannot resolve symlinks for %s: %w", abs, err)
	}
	return filepath.Join(resolvedDir, filepath.Base(abs)), nil
}

// resolveSafePath 统一解析并校验 AI 文件工具路径（V3 整改）：
// 返回解析后的绝对路径（实际文件操作必须使用返回值），不可用时返回空串。
// 校验链：① 基础校验（空路径 + 用户主目录内，isSafeManagedPath 含相对路径解析）
// → ② 敏感路径段黑名单（.ssh/.aws/AppData 等）→ ③ EvalSymlinks 二次校验
// （防 home 内 junction/符号链接越界逃逸，解析后真实路径仍需在 home 内且不命中黑名单）。
func resolveSafePath(rawPath string) (string, bool) {
	if !isSafeManagedPath(rawPath) {
		return "", false
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", false
	}
	abs := filepath.Clean(rawPath)
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(home, abs)
	}
	if hitsSensitivePath(abs) {
		return "", false
	}
	resolved, err := evalSymlinksSafe(abs)
	if err != nil {
		return "", false
	}
	if hitsSensitivePath(resolved) {
		return "", false
	}
	if !isSafeManagedPath(resolved) {
		return "", false
	}
	return resolved, true
}

// resolveIndexedReadPath read_file 专属授权通道②：主程序索引已收录的文件。
// 授权语义：用户将文件/目录加入主程序索引即视为授权检索——与搜索链路
// searchLocalFiles/searchFiles 内 readFileContent 预览的既有放行口径一致
// （能被搜到的文件允许读全文），修复"检索能命中、读全文被拒"的授权边界不一致。
// 校验链：clean 绝对化 → 敏感路径段黑名单 → 索引收录（GetMany 过滤幽灵/墓碑）
// → EvalSymlinks 真实路径二次黑名单（防 junction 逃逸到敏感目录）。
// 仅放行只读；create/delete/list 等写操作仍仅限用户主目录，不经过本通道。
func (s *AIService) resolveIndexedReadPath(rawPath string) (string, bool) {
	if strings.TrimSpace(rawPath) == "" {
		return "", false
	}
	abs := filepath.Clean(rawPath)
	if !filepath.IsAbs(abs) {
		return "", false // 索引记录均为绝对路径，相对路径不适用本通道
	}
	if hitsSensitivePath(abs) {
		return "", false
	}
	if s.searchService == nil || !s.searchService.IsIndexedFile(abs) {
		return "", false
	}
	resolved, err := evalSymlinksSafe(abs)
	if err != nil {
		return "", false
	}
	if hitsSensitivePath(resolved) {
		return "", false
	}
	return resolved, true
}

// validateChatMessages 校验对话消息：拒绝空消息（2-13 空指令真实报错）
func validateChatMessages(messages []model.ChatMessage) error {
	if len(messages) == 0 {
		return fmt.Errorf("对话消息不能为空")
	}
	if strings.TrimSpace(messages[len(messages)-1].Content) == "" {
		return fmt.Errorf("发送内容不能为空，请输入要询问的问题")
	}
	return nil
}

// isToolFailureResult 判断工具执行结果是否为失败（2-13）
// executeTool 统一返回字符串，失败时以明确前缀开头，据此识别并推送状态事件
func isToolFailureResult(result string) bool {
	if strings.TrimSpace(result) == "" {
		return true
	}
	failPrefixes := []string{
		"参数解析失败",
		"未找到与",
		"读取文件失败",
		"创建文件失败",
		"删除文件失败",
		"读取目录失败",
		"技能执行失败",
		"技能执行超时",
		"技能执行响应解析失败",
		"调用技能",
		"未知工具",
		"错误：",
	}
	for _, p := range failPrefixes {
		if strings.HasPrefix(result, p) {
			return true
		}
	}
	return false
}

// executeTool 执行 LLM 请求的工具调用，返回结果字符串（无状态回调版本，测试/内部复用）
func (s *AIService) executeTool(ctx context.Context, name, argsJSON string) string {
	return s.executeToolWithStatus(ctx, name, argsJSON, nil)
}

// executeToolWithStatus 执行工具调用，onStatus 用于检索阶段的软截止提示（P6）。
// ctx 用于 trace_id 全链路串接（工具 → 搜索 → 主搜索服务）
func (s *AIService) executeToolWithStatus(ctx context.Context, name, argsJSON string, onStatus func(string)) string {
	switch name {
	case "search_files":
		var args struct {
			Query string `json:"query"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return fmt.Sprintf("参数解析失败: %v", err)
		}
		// 短查询改写：去掉疑问词后再检索（仅影响检索入参，不改变用户可见内容）
		query := retrievalQuery(args.Query)
		if query != args.Query {
			s.logD(ctx, "短查询改写：%q -> %q", args.Query, query)
		}
		return s.searchForTool(ctx, query, onStatus)

	case "search_media":
		var args struct {
			Query     string  `json:"query"`
			MediaType string  `json:"media_type"`
			TopK      flexInt `json:"top_k"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return fmt.Sprintf("参数解析失败: %v", err)
		}
		return s.searchMedia(ctx, args.Query, args.MediaType, int(args.TopK))

	case toolNameUseSkill:
		return s.executeSkillTool(ctx, argsJSON, onStatus)

	case "read_file":
		var args struct {
			FilePath string `json:"file_path"`
			Chapter  string `json:"chapter"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return fmt.Sprintf("参数解析失败: %v", err)
		}
		// V3 整改：统一路径解析（home 内 + 敏感路径黑名单 + EvalSymlinks 二次校验）
		// 双通道放行：通道① home 内文件（resolveSafePath）；通道② 主程序索引已收录的
		// 文件（resolveIndexedReadPath，仅只读）——授权语义为"用户加入索引即授权检索"，
		// 与搜索链路 readFileContent 预览的既有放行口径一致。
		abs, ok := resolveSafePath(args.FilePath)
		if !ok {
			abs, ok = s.resolveIndexedReadPath(args.FilePath)
		}
		if !ok {
			return fmt.Sprintf("读取文件失败: 仅允许读取用户主目录内的文件，或已加入主程序索引的文件（敏感路径除外）: %s。如需读取该文件，请先在主程序中将其所在目录添加到索引", args.FilePath)
		}
		// 办公文档（PDF/DOCX/...）或章节定位模式：走提取层分支，不走原始字节读取
		// （readFileContent 对二进制返回「无法读取文本内容」不算 err，大文档兜底永远到不了；
		//  且章节定位需要全文而非 500KB 窗口——详见 ai_read_chapter.go）
		if extract.IsOfficeDocExt(filepath.Ext(abs)) || strings.TrimSpace(args.Chapter) != "" {
			result := s.readDocumentWithChapter(ctx, abs, args.Chapter, onStatus)
			if strings.HasPrefix(result, "[来源") {
				s.auditToolFileOp("read_file", abs, fmt.Sprintf("%d chars", len(result)), "ok")
			}
			return result
		}
		content, err := readFileContent(abs)
		if err != nil {
			// 大文档兜底（任务一）：read_file 对 >500KB 文件直接拒绝，而 PDF/DOCX 正文
			// 完全可以通过提取层拿到。这里改为返回提取后的正文摘录，避免模型撞上
			// 「文件过大」后再也读不到内容。
			if excerpt, ok := readLargeDocumentExcerpt(ctx, abs, onStatus); ok {
				s.auditToolFileOp("read_file", abs, fmt.Sprintf("%d chars (extracted)", len(excerpt)), "ok")
				// 来源编号接入本轮全局分配：与检索素材共用同一套序号（重复读取复用旧编号）
				mapping := s.submitTurnRefs(ctx, []model.Reference{{SourceFile: abs}}, 0)
				return fmt.Sprintf("[来源%d] 文件 %s 的内容（大文档已按正文提取，仅展示开头部分）：\n%s", mapping[0], abs, excerpt)
			}
			s.auditToolFileOp("read_file", abs, err.Error(), "error")
			return fmt.Sprintf("读取文件失败: %v", err)
		}
		if len(content) > 1500 {
			content = content[:1500] + "\n...(文件较长，已截断显示前1500字符)"
		}
		s.auditToolFileOp("read_file", abs, fmt.Sprintf("%d chars", len(content)), "ok")
		// G3: 加来源标注（read_file 来源固定为单文件，编号接入本轮全局分配；重复读取复用旧编号）
		mapping := s.submitTurnRefs(ctx, []model.Reference{{SourceFile: abs}}, 0)
		return fmt.Sprintf("[来源%d] 文件 %s 的内容：\n%s", mapping[0], abs, content)

	case "create_file":
		var args struct {
			FilePath string `json:"file_path"`
			Content  string `json:"content"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return fmt.Sprintf("参数解析失败: %v", err)
		}
		// 严格拦截空 content：空字符串、纯空格、纯换行都视为无效
		if strings.TrimSpace(args.Content) == "" {
			return "错误：文件内容不能为空。请提供完整的文件内容，或先调用 search_files 查找相关资料，或调用 ask_user 询问用户具体内容。"
		}
		// V3 整改：统一路径解析（home 内 + 敏感路径黑名单 + EvalSymlinks 二次校验）
		abs, ok := resolveSafePath(args.FilePath)
		if !ok {
			return fmt.Sprintf("创建文件失败: 路径不在安全目录内或属于敏感路径（仅允许在用户主目录下操作）: %s", args.FilePath)
		}
		// V3 整改：内容大小上限（10MB）
		if len([]byte(args.Content)) > maxCreateFileSize {
			return fmt.Sprintf("创建文件失败: 内容超过 %d 字节上限", maxCreateFileSize)
		}
		// V3 整改：拒绝覆盖已存在文件
		if _, err := os.Stat(abs); err == nil {
			return fmt.Sprintf("创建文件失败: 文件已存在，拒绝覆盖: %s", abs)
		} else if !os.IsNotExist(err) {
			return fmt.Sprintf("创建文件失败: %v", err)
		}
		// 直接创建文件（已过安全路径校验）
		if err := os.WriteFile(abs, []byte(args.Content), 0644); err != nil {
			s.auditToolFileOp("create_file", abs, err.Error(), "error")
			return fmt.Sprintf("创建文件失败: %v", err)
		}
		// BIZ-010：创建即「从无到有」，old 记为 absent，new 记录内容摘要
		s.auditToolFileChange("create_file", abs, "absent", snapshotBytes([]byte(args.Content)), "本地创建", "ok")
		return fmt.Sprintf("文件创建成功：%s", abs)

	case "delete_file":
		var args struct {
			FilePath string `json:"file_path"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return fmt.Sprintf("参数解析失败: %v", err)
		}
		// V3 整改：统一路径解析（含敏感目录保护，防误删 .ssh/.aws/AppData 等）
		abs, ok := resolveSafePath(args.FilePath)
		if !ok {
			return fmt.Sprintf("删除文件失败: 路径不在安全目录内或属于敏感路径（仅允许在用户主目录下操作）: %s", args.FilePath)
		}
		// BIZ-010：删除前取摘要，删除类变更可回溯「删掉的是什么」
		oldSnapshot := snapshotPath(abs)
		if err := os.Remove(abs); err != nil {
			s.auditToolFileChange("delete_file", abs, oldSnapshot, "", err.Error(), "error")
			return fmt.Sprintf("删除文件失败: %v", err)
		}
		s.auditToolFileChange("delete_file", abs, oldSnapshot, "deleted", "本地删除", "ok")
		return fmt.Sprintf("文件删除成功：%s", abs)

	case "list_directory":
		var args struct {
			DirPath string `json:"dir_path"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return fmt.Sprintf("参数解析失败: %v", err)
		}
		// V3 整改：统一路径解析（home 内 + 敏感路径黑名单 + EvalSymlinks 二次校验）
		abs, ok := resolveSafePath(args.DirPath)
		if !ok {
			return fmt.Sprintf("列目录失败: 路径不在安全目录内或属于敏感路径（仅允许在用户主目录下操作）: %s", args.DirPath)
		}
		entries, err := os.ReadDir(abs)
		if err != nil {
			return fmt.Sprintf("读取目录失败: %v", err)
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("目录 %s 的内容：\n", abs))
		for i, e := range entries {
			if i >= 50 {
				sb.WriteString("...（共更多项目，仅显示前50项）")
				break
			}
			if e.IsDir() {
				sb.WriteString(fmt.Sprintf("  [目录] %s\n", e.Name()))
			} else {
				info, _ := e.Info()
				size := ""
				if info != nil {
					size = fmt.Sprintf(" (%d字节)", info.Size())
				}
				sb.WriteString(fmt.Sprintf("  %s%s\n", e.Name(), size))
			}
		}
		return sb.String()

	case "ask_user":
		// G2: 信息不足时，LLM 主动向用户提问
		var args struct {
			Question string `json:"question"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return fmt.Sprintf("ASK_USER:参数解析失败: %v", err)
		}
		// 返回特殊标记，由上层 chatViaPluginHTTP 检测并终止循环
		return "ASK_USER:" + args.Question

	default:
		return fmt.Sprintf("未知工具: %s", name)
	}
}
