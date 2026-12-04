package contentcheck

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// writeTemp 在临时目录写入内容并返回文件路径。
func writeTemp(t *testing.T, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatalf("write temp file %s: %v", p, err)
	}
	return p
}

func TestIsTextExt(t *testing.T) {
	cases := map[string]bool{
		".txt": true, ".md": true, ".go": true, ".json": true,
		".TXT": true, "md": true, // 大小写与无点前缀都要容错
		".pdf": false, ".docx": false, ".png": false, ".exe": false, "": false,
	}
	for ext, want := range cases {
		if got := IsTextExt(ext); got != want {
			t.Errorf("IsTextExt(%q) = %v, want %v", ext, got, want)
		}
	}
}

// TestCheck_ReasonCoversAllRejects 拒绝原因必须可区分（日志/统计依赖）
func TestCheck_ReasonCoversAllRejects(t *testing.T) {
	cases := []struct {
		name  string
		ext   string
		size  int64
		samp  []byte
		err   error
		want  Reason
		ok    bool
	}{
		{"读取失败", ".pdf", 100, nil, os.ErrPermission, ReasonReadError, false},
		{"0 字节", ".txt", 0, nil, nil, ReasonEmptyFile, false},
		{"无样本", ".txt", 10, nil, nil, ReasonNoContent, false},
		{"PDF 魔数不符", ".pdf", 10, []byte{0x00, 0x01}, nil, ReasonMagicMismatch, false},
		{"DOCX 魔数不符", ".docx", 10, []byte("plain text"), nil, ReasonMagicMismatch, false},
		{"WPS 魔数不符", ".wps", 10, []byte{0x00, 0x01}, nil, ReasonMagicMismatch, false},
		{"文本族含二进制", ".md", 10, []byte("a\x00b"), nil, ReasonBinary, false},
		{"真实 PDF", ".pdf", 10, []byte("%PDF-1.7\n"), nil, ReasonOK, true},
		{"真实 DOCX", ".docx", 10, []byte{'P', 'K', 0x03, 0x04, 'x'}, nil, ReasonOK, true},
		{"未知扩展名放行", ".png", 10, []byte{0x89, 'P', 'N', 'G'}, nil, ReasonUnverified, true},
	}
	for _, c := range cases {
		got := Check(c.ext, c.size, c.samp, c.err)
		if got.OK != c.ok || got.Reason != c.want {
			t.Errorf("%s: Check() = {OK:%v Reason:%q}, want {OK:%v Reason:%q}",
				c.name, got.OK, got.Reason, c.ok, c.want)
		}
	}
}

// TestCheck_ConfidenceOrdered 可信度：魔数族 > 文本族 > 未知扩展名
func TestCheck_ConfidenceOrdered(t *testing.T) {
	pdf := Check(".pdf", 10, []byte("%PDF-1.7\n"), nil)
	text := Check(".md", 10, []byte("# hello\n"), nil)
	unknown := Check(".png", 10, []byte{0x89, 'P'}, nil)
	if !(pdf.Confidence > text.Confidence && text.Confidence > unknown.Confidence) {
		t.Errorf("confidence should be ordered magic>text>unknown, got %.2f/%.2f/%.2f",
			pdf.Confidence, text.Confidence, unknown.Confidence)
	}
}

// TestCheck_PDFMagicWindow PDF 允许前 1KB 存在垃圾字节，但魔数不得晚于 1KB
func TestCheck_PDFMagicWindow(t *testing.T) {
	padded := append(bytes.Repeat([]byte("x"), 100), []byte("%PDF-1.4\n")...)
	if !Check(".pdf", int64(len(padded)), padded, nil).OK {
		t.Error("PDF with leading padding within 1KB should pass")
	}
	tooLate := append(bytes.Repeat([]byte("x"), 2000), []byte("%PDF-1.4\n")...)
	if Check(".pdf", int64(len(tooLate)), tooLate, nil).OK {
		t.Error("PDF magic beyond 1KB window should be rejected")
	}
}

// TestCheckFile 适配器：真实文件的一次 Stat + 头部读取
func TestCheckFile(t *testing.T) {
	if res := CheckFile(writeTemp(t, "a.pdf", []byte("%PDF-1.7\n"))); !res.OK {
		t.Errorf("real PDF should pass, got %q", res.Reason)
	}
	if res := CheckFile(writeTemp(t, "b.pdf", []byte{0x00, 0x01, 0x9F, 0x8B})); res.OK {
		t.Error("binary file disguised as PDF should be rejected")
	}
	if res := CheckFile(writeTemp(t, "c.rtf", []byte("  \r\n{\\rtf1\\ansi hi}"))); !res.OK {
		t.Error("RTF with leading whitespace should pass")
	}
	if res := CheckFile(writeTemp(t, "d.txt", append([]byte{0xFF, 0xFE}, []byte("h\x00i\x00")...))); !res.OK {
		t.Error("UTF-16LE BOM text should pass")
	}
	if res := CheckFile(filepath.Join(t.TempDir(), "missing.txt")); res.OK || res.Reason != ReasonReadError {
		t.Errorf("missing file should be read_error, got %q", res.Reason)
	}
	if res := CheckFile(t.TempDir()); res.OK || res.Reason != ReasonReadError {
		t.Errorf("directory should be read_error, got %q", res.Reason)
	}
	if res := CheckFile(writeTemp(t, "empty.txt", nil)); res.OK || res.Reason != ReasonEmptyFile {
		t.Errorf("0B file should be empty_file, got %q", res.Reason)
	}
}

// TestCheckFileWithLimit 样本上限可指定（供更大样本的调用方复用同一判定）
func TestCheckFileWithLimit(t *testing.T) {
	p := writeTemp(t, "big.md", bytes.Repeat([]byte("a"), 8192))
	if res := CheckFileWithLimit(p, 8192); !res.OK {
		t.Errorf("larger sample should still pass, got %q", res.Reason)
	}
	if res := CheckFileWithLimit(p, 0); !res.OK {
		t.Errorf("non-positive limit should fall back to default, got %q", res.Reason)
	}
}

// TestCheck_UnknownExtNotKilled 未知扩展名不得误杀（图片/压缩包/音视频）
func TestCheck_UnknownExtNotKilled(t *testing.T) {
	for _, ext := range []string{".png", ".zip", ".mp4", ".7z", ""} {
		if res := Check(ext, 1024, []byte{0x00, 0x01, 0x02}, nil); !res.OK {
			t.Errorf("%q should pass through, got %q", ext, res.Reason)
		}
	}
}
