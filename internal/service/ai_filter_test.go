package service

import (
	"testing"
)

// TestIsNonDocFile 测试非文档文件过滤
func TestIsNonDocFile(t *testing.T) {
	tests := []struct {
		name     string
		filePath string
		want     bool
	}{
		{"go source file", "C:\\project\\main.go", true},
		{"python source", "/home/user/script.py", true},
		{"javascript file", "src/app.js", true},
		{"typescript file", "src/App.tsx", true},
		{"json config", "config.json", true},
		{"yaml config", "docker-compose.yml", true},
		{"exe file", "program.exe", true},
		{"dll file", "lib.dll", true},
		{"go.mod", "go.mod", true},
		{"package.json", "package.json", true},
		{"makefile", "Makefile", true},
		{"dockerfile", "Dockerfile", true},
		{"gitignore", ".gitignore", true},
		{"license file", "LICENSE", true},
		{"readme", "README.md", true},
		{"tags", "tags.txt", true},
		{"rust file", "src/lib.rs", true},
		{"css file", "style.css", true},
		{"lock file", "yarn.lock", true},

		// 压缩包/镜像：FTS 能按文件名搜到，但内容不可读，绝不能进 RAG 素材
		{"rar archive", "D:\\资料\\素材包.rar", true},
		{"zip archive", "备份.zip", true},
		{"7z archive", "项目.7z", true},
		{"tar archive", "logs.tar", true},
		{"gz archive", "dump.gz", true},
		{"iso image", "系统镜像.iso", true},

		// 图片/音视频：纯文本检索不应被媒体文件污染
		{"jpg image", "D:\\照片\\IMG_0001.jpg", true},
		{"png image", "截图.png", true},
		{"heic image", "IMG_0002.HEIC", true},
		{"mp4 video", "视频.mp4", true},
		{"mov video", "clip.mov", true},
		{"mp3 audio", "录音.mp3", true},
		{"flac audio", "无损.flac", true},

		// node_modules 目录
		{"in node_modules", "node_modules\\lodash\\index.js", true},
		{"in .git", ".git\\objects\\abc", true},
		{"in vendor", "vendor\\lib\\file.py", true},
		{"in __pycache__", "__pycache__\\module.pyc", true},
		{"in dist", "dist\\bundle.js", true},
		{"in build", "build\\output.exe", true},
		{"in target", "target\\debug\\app", true},
		{"in .vscode", ".vscode\\settings.json", true},
		{"in .idea", ".idea\\workspace.xml", true},

		// 文档文件（不应过滤）
		{"txt file", "D:\\文档\\记录.txt", false},
		{"md document", "方案设计.md", false},
		{"pdf file", "报告.pdf", false},
		{"word doc", "文档.docx", false},
		{"excel file", "数据.xlsx", false},
		{"ppt file", "演示.pptx", false},
		{"csv file", "数据.csv", false},
		{"log file", "app.log", false},
		{"html file", "index.html", false},
		{"no extension file", "README", false},

		// 边界情况
		{"empty path", "", false},
		{"root file", "D:\\test.txt", false},
		{"unix path doc", "/home/user/document.md", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := isNonDocFile(tt.filePath)
			if got != tt.want {
				t.Errorf("isNonDocFile(%q) = %v, want %v", tt.filePath, got, tt.want)
			}
		})
	}
}

// TestIsChitchat 测试闲聊判断
func TestIsChitchat(t *testing.T) {
	tests := []struct {
		name  string
		query string
		want  bool
	}{
		// 短闲聊
		{"short greeting", "你好", true},
		{"short chat", "谢谢", true},
		{"single char", "嗯", true},
		{"english hi", "hi", true},
		{"emoji only", "😂", true},

		// 短查询但包含检索关键词 → 非闲聊
		{"short file query", "找文件", false},
		{"short search", "搜索", false},
		{"short read", "读", false},
		{"short write", "写", false},
		{"short look", "看", false},
		{"short doc", "文档", false},
		{"short dir", "目录", false},
		{"short where", "在哪", false},
		{"short kb", "知识库", false},
		{"short report", "报告", false},
		{"short change", "改", false},

		// 长查询（>=5 字符）→ 非闲聊
		{"long query", "帮我查找最新的项目文档", false},
		{"exact 5 chars", "今天天气", false},

		// 4 字符非检索 → 闲聊
		{"borderline chat", "真的吗", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := isChitchat(tt.query)
			if got != tt.want {
				t.Errorf("isChitchat(%q) = %v, want %v", tt.query, got, tt.want)
			}
		})
	}
}

// TestMatchesSourceLine 测试来源行匹配
func TestMatchesSourceLine(t *testing.T) {
	tests := []struct {
		line string
		want bool
	}{
		{"1. D:\\文件.txt", true},
		{"2. /home/user/doc.md", true},
		{"9. README.md", true},
		{"0. not a match", false}, // 0 开头不匹配
		{"12. 12 char", false},    // [0] 必须是 1-9
		{"chunk 1 from doc", true},
		{"Chunk: content", true},
		{"相关度: 85%", true},
		{"score: 0.95", true},
		{"普通文本行", false},
		{"no pattern", false},
		{"", false},
	}

	for _, tt := range tests {
		t.Run(tt.line, func(t *testing.T) {
			got := matchesSourceLine(tt.line)
			if got != tt.want {
				t.Errorf("matchesSourceLine(%q) = %v, want %v", tt.line, got, tt.want)
			}
		})
	}
}

// TestAddSourceLabels 测试来源标注
func TestAddSourceLabels(t *testing.T) {
	tests := []struct {
		name   string
		input  string
		expect string
	}{
		{
			name:   "empty",
			input:  "",
			expect: "",
		},
		{
			name:   "single entry",
			input:  "1. D:\\文件.txt (相关度: 85%)\n这是文件内容预览",
			expect: "[来源1] 1. D:\\文件.txt (相关度: 85%)\n这是文件内容预览",
		},
		{
			name: "multiple entries",
			input: "1. /path/file1.txt (相关度: 90%)\ncontent1\n" +
				"2. /path/file2.md (相关度: 80%)\ncontent2\n",
			expect: "[来源1] 1. /path/file1.txt (相关度: 90%)\ncontent1\n\n" +
				"[来源2] 2. /path/file2.md (相关度: 80%)\ncontent2",
		},
		{
			name: "with chunk entries",
			input: "[来源1] D:\\doc.md, 行1-5\n这是chunk内容\n\n" +
				"[来源2] D:\\doc.md, 行10-15\n更多内容",
			expect: "[来源1] [来源1] D:\\doc.md, 行1-5\n这是chunk内容\n\n" +
				"[来源2] [来源2] D:\\doc.md, 行10-15\n更多内容",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := addSourceLabels(tt.input)
			if got != tt.expect {
				t.Errorf("addSourceLabels mismatch:\ngot:\n%q\nwant:\n%q", got, tt.expect)
			}
		})
	}
}

// TestJoinFileContents 测试文件内容拼接
func TestJoinFileContents(t *testing.T) {
	tests := []struct {
		name     string
		contents []string
		expect   string
	}{
		{"empty", []string{}, ""},
		{"single", []string{"file1 content"}, "file1 content"},
		{"multiple", []string{"a", "b", "c"}, "a\nb\nc"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := joinFileContents(tt.contents)
			if got != tt.expect {
				t.Errorf("joinFileContents(%v) = %q, want %q", tt.contents, got, tt.expect)
			}
		})
	}
}
