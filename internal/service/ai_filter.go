package service

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// isChitchat 判断查询是否为闲聊（短查询且不含检索关键词）
// 闲聊问题无需执行检索，直接交给 LLM 回答
func isChitchat(query string) bool {
	runeCount := utf8.RuneCountInString(query)
	if runeCount > 3 {
		return false
	}

	// 检索关键词：包含这些词的短查询仍需检索
	retrievalKeywords := []string{
		"文件", "文档", "在哪", "查找", "搜索",
		"资料", "报告", "目录", "文件夹", "知识库",
		"找", "看", "读", "写", "改",
	}
	lowerQuery := strings.ToLower(query)
	for _, kw := range retrievalKeywords {
		if strings.Contains(lowerQuery, kw) {
			return false
		}
	}

	return true
}

// isNonDocFile 判断文件是否为非文档文件（应被过滤）
func isNonDocFile(filePath string) bool {
	fileName := filePath
	if idx := strings.LastIndexAny(filePath, "/\\"); idx >= 0 {
		fileName = filePath[idx+1:]
	}

	// 过滤非文档目录（路径中包含这些关键词的文件直接排除）
	// 注意：将反斜杠统一转为正斜杠，避免 Windows 路径无法匹配正斜杠形式的目录关键词
	nonDocDirs := []string{
		"node_modules", ".git", "pkg/mod", "go/pkg",
		"vendor", ".vscode", ".idea", "__pycache__",
		".cache", "dist", "build", "target",
	}
	// 统一使用正斜杠进行匹配，兼容 Windows 反斜杠路径
	normalizedPath := strings.ReplaceAll(strings.ToLower(filePath), "\\", "/")
	for _, dir := range nonDocDirs {
		if strings.Contains(normalizedPath, dir) {
			return true
		}
	}

	// 过滤明确的非文档文件名
	nonDocNames := map[string]bool{
		"license": true, "license.md": true, "license.txt": true,
		"go.mod": true, "go.sum": true, "package.json": true, "package-lock.json": true,
		"cargo.toml": true, "cargo.lock": true, "makefile": true, "dockerfile": true,
		".gitignore": true, ".gitattributes": true, ".editorconfig": true,
		"tags.txt": true, "tags": true, "readme.md": true,
	}
	if nonDocNames[strings.ToLower(fileName)] {
		return true
	}

	// 过滤纯源码/配置文件扩展名
	ext := ""
	if dotIdx := strings.LastIndex(fileName, "."); dotIdx >= 0 {
		ext = strings.ToLower(fileName[dotIdx:])
	}
	nonDocExts := map[string]bool{
		".go": true, ".mod": true, ".sum": true,
		".ts": true, ".js": true, ".tsx": true, ".jsx": true,
		".py": true, ".java": true, ".c": true, ".cpp": true, ".h": true, ".hpp": true,
		".rs": true, ".rb": true, ".php": true, ".swift": true, ".kt": true,
		".proto": true, ".json": true, ".yaml": true, ".yml": true, ".xml": true, ".toml": true,
		".lock": true, ".css": true, ".scss": true, ".less": true,
		".dll": true, ".so": true, ".dylib": true, ".exe": true,
		// 压缩包/镜像：FTS 按文件名索引它们（文件管理器需要能搜到），
		// 但 AI 无法读取内容，作为 RAG 素材只会让模型拿文件名硬编故事。
		".rar": true, ".zip": true, ".7z": true, ".tar": true, ".gz": true, ".tgz": true,
		".bz2": true, ".xz": true, ".zst": true, ".cab": true, ".iso": true,
		".jar": true, ".war": true, ".apk": true, ".ipa": true, ".dmg": true,
		// 图片/音视频：纯文本检索场景下不进入模型上下文（以文搜图/找素材走 search_media）。
		".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".bmp": true,
		".webp": true, ".tif": true, ".tiff": true, ".heic": true, ".heif": true,
		".svg": true, ".ico": true, ".psd": true, ".raw": true, ".cr2": true, ".nef": true,
		".mp4": true, ".mkv": true, ".avi": true, ".mov": true, ".wmv": true, ".flv": true,
		".webm": true, ".m4v": true, ".rmvb": true, ".mpg": true, ".mpeg": true,
		".mp3": true, ".wav": true, ".flac": true, ".aac": true, ".m4a": true,
		".ogg": true, ".wma": true, ".ape": true, ".opus": true,
	}
	return nonDocExts[ext]
}

// addSourceLabels 为搜索结果添加 [来源N] 序号标注（G3）
// 输入是 searchFiles/searchKnowledgeBase 的返回文本，按搜索结果条目分割加序号
func addSourceLabels(result string) string {
	lines := strings.Split(result, "\n")
	var out []string
	idx := 0
	var currentEntry []string

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			// 空行作为条目分隔符，刷新当前累积条目
			if len(currentEntry) > 0 {
				idx++
				out = append(out, fmt.Sprintf("[来源%d] %s", idx, strings.Join(currentEntry, "\n")))
				currentEntry = nil
			}
			continue
		}

		if matchesSourceLine(trimmed) {
			if len(currentEntry) > 0 {
				idx++
				out = append(out, fmt.Sprintf("[来源%d] %s", idx, strings.Join(currentEntry, "\n")))
				currentEntry = nil
			}
		}
		currentEntry = append(currentEntry, line)
	}

	if len(currentEntry) > 0 {
		idx++
		out = append(out, fmt.Sprintf("[来源%d] %s", idx, strings.Join(currentEntry, "\n")))
	}

	return strings.Join(out, "\n\n")
}

// matchesSourceLine 判断是否是搜索结果条目开头（如 "1. 文件路径" 或 "chunk 1:"）
func matchesSourceLine(line string) bool {
	if len(line) >= 3 && line[0] >= '1' && line[0] <= '9' && line[1] == '.' {
		return true
	}
	// chunk 仅匹配行首 "chunk " 或 "Chunk " 前缀，避免误匹配内容中的 "chunk" 字面
	lowerLine := strings.ToLower(line)
	if strings.HasPrefix(lowerLine, "chunk") {
		return true
	}
	if strings.Contains(line, "相关度") || strings.Contains(line, "score") {
		return true
	}
	return false
}
