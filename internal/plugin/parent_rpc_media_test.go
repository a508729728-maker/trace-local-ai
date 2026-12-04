package plugin

import (
	"testing"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

// TestToMediaFileEntryModTimeSeconds 媒体清单契约的 ModTime 必须为 Unix 秒：
// 索引侧 FileInfo.ModifiedTime 为 Unix 毫秒（scanner/metadata_writer 均 UnixMilli），
// 出口统一 /1000 换算，与增量推送路径（dispatchMediaIngest 的 ModTime().Unix()）一致，
// 否则前端按秒渲染会把毫秒值放大成 58610 年。
func TestToMediaFileEntryModTimeSeconds(t *testing.T) {
	mtime := time.Date(2026, 10, 27, 12, 0, 0, 0, time.Local)
	fi := model.FileInfo{
		Path:         `D:\pics\blog-home.png`,
		Name:         "blog-home.png",
		Size:         204800,
		ModifiedTime: mtime.UnixMilli(),
		Extension:    ".png",
	}

	entry := toMediaFileEntry(fi)

	if entry.ModTime != mtime.Unix() {
		t.Fatalf("ModTime = %d, want Unix seconds %d", entry.ModTime, mtime.Unix())
	}
	if entry.Kind != string(MediaKindImage) {
		t.Fatalf("Kind = %q, want %q", entry.Kind, MediaKindImage)
	}
	if entry.Path != fi.Path || entry.Name != fi.Name || entry.Size != fi.Size || entry.Ext != fi.Extension {
		t.Fatalf("entry fields mismatch: %+v", entry)
	}
}

// TestToMediaFileEntryNonMediaKind Kind 由 MediaKindOf 推导，非媒体扩展名为空
// （GetMediaFiles 调用方已按 kind=="" 拦截，此处仅固化契约行为）。
func TestToMediaFileEntryNonMediaKind(t *testing.T) {
	entry := toMediaFileEntry(model.FileInfo{Extension: ".txt", ModifiedTime: 1_700_000_000_000})
	if entry.Kind != "" {
		t.Fatalf("Kind = %q, want empty for .txt", entry.Kind)
	}
	if entry.ModTime != 1_700_000_000 {
		t.Fatalf("ModTime = %d, want 1700000000", entry.ModTime)
	}
}
