package extract

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// TestIsOfficeDocExtExactSet 锁定「可提取正文」白名单的精确集合。
//
// 该集合的唯一来源是 internal/plugin/doctypes 的 Extract 能力位（embedrules 的
// 可索引白名单同样引用它），因此不再需要两处人工同步。
func TestIsOfficeDocExtExactSet(t *testing.T) {
	want := []string{
		".pdf", ".doc", ".docx", ".rtf",
		".xls", ".xlsx", ".ppt", ".pptx",
		".wps", ".et", ".dps",
		".odt", ".ods", ".odp",
	}
	if len(want) != 14 {
		t.Fatalf("白名单条目数变动（%d），必须同步 embedrules 与 CHANGELOG 技术债记录", len(want))
	}
	for _, ext := range want {
		if !IsOfficeDocExt(ext) {
			t.Errorf("IsOfficeDocExt(%q) = false, want true", ext)
		}
		if !IsOfficeDocExt(strings.ToUpper(ext)) {
			t.Errorf("IsOfficeDocExt(%q) = false, want true（扩展名判定应大小写无关）", strings.ToUpper(ext))
		}
	}

	notOffice := []string{
		"", ".txt", ".md", ".csv", ".json", ".epub", ".mobi", ".zip",
		".docm", ".xlsm", ".pptm", "pdf",
	}
	for _, ext := range notOffice {
		if IsOfficeDocExt(ext) {
			t.Errorf("IsOfficeDocExt(%q) = true, want false", ext)
		}
	}
}

// TestExtractStatusFromError 锁定错误到 extract_status 的映射，以及 filename_only 判定口径。
func TestExtractStatusFromError(t *testing.T) {
	if got := ExtractStatusFromError(nil); got != ExtractStatusOK {
		t.Errorf("nil → %q, want %q", got, ExtractStatusOK)
	}
	if got := ExtractStatusFromError(ErrDocFilenameOnly); got != ExtractStatusFilenameOnly {
		t.Errorf("ErrDocFilenameOnly → %q, want %q", got, ExtractStatusFilenameOnly)
	}
	// 包装后仍应识别（errors.Is 链路）
	if got := ExtractStatusFromError(fmt.Errorf("parse: %w", ErrDocNoText)); got != ExtractStatusFilenameOnly {
		t.Errorf("wrapped ErrDocNoText → %q, want %q", got, ExtractStatusFilenameOnly)
	}
	if got := ExtractStatusFromError(ErrDocEncrypted); got != ExtractStatusEncrypted {
		t.Errorf("ErrDocEncrypted → %q, want %q", got, ExtractStatusEncrypted)
	}
	if got := ExtractStatusFromError(ErrDocTooLarge); got != ExtractStatusParseFailed {
		t.Errorf("ErrDocTooLarge → %q, want %q", got, ExtractStatusParseFailed)
	}
	if got := ExtractStatusFromError(errors.New("boom")); got != ExtractStatusParseFailed {
		t.Errorf("unknown error → %q, want %q", got, ExtractStatusParseFailed)
	}

	for _, err := range []error{ErrDocFilenameOnly, ErrDocNoText, fmt.Errorf("w: %w", ErrDocNoText)} {
		if !IsFilenameOnlyError(err) {
			t.Errorf("IsFilenameOnlyError(%v) = false, want true", err)
		}
	}
	for _, err := range []error{nil, ErrDocEncrypted, ErrDocTooLarge, errors.New("boom")} {
		if IsFilenameOnlyError(err) {
			t.Errorf("IsFilenameOnlyError(%v) = true, want false", err)
		}
	}
}
