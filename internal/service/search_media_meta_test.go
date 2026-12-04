package service

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

// search_media_meta_test.go get_media_meta 钩子消费端测试。
// plugin.Manager 无公开 hook 管理器访问器，service 层无法注册假钩子；
// 故仅覆盖纯合并函数 mergeMediaMeta 与 pluginManager 为 nil 的静默路径。

// TestMergeMediaMeta 合并逻辑：thumb 真实存在才采纳，缺失/目录/空路径跳过
func TestMergeMediaMeta(t *testing.T) {
	dir := t.TempDir()
	thumbOK := filepath.Join(dir, "ok.thumb.jpg")
	if err := os.WriteFile(thumbOK, []byte{0xFF, 0xD8}, 0o644); err != nil {
		t.Fatalf("write thumb: %v", err)
	}
	thumbDir := filepath.Join(dir, "dir.thumb.jpg")
	if err := os.Mkdir(thumbDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	raw, err := json.Marshal(map[string]interface{}{
		"items": []map[string]interface{}{
			// a：完整元数据 + 真实缩略图 → 全量采纳
			{"path": `D:\pics\a.jpg`, "width": 1920, "height": 1080, "taken_at": 1735689600, "thumb_path": thumbOK, "media_type": "image"},
			// b：thumb 文件不存在 → 整条跳过（维持原图预览）
			{"path": `D:\pics\b.jpg`, "width": 100, "height": 100, "thumb_path": filepath.Join(dir, "missing.thumb.jpg")},
			// c：thumb 是目录 → 跳过
			{"path": `D:\pics\c.jpg`, "thumb_path": thumbDir},
			// d：thumb 为空 → 跳过
			{"path": `D:\pics\d.jpg`, "width": 10, "height": 10, "thumb_path": ""},
			// f：thumb 有效但尺寸/拍摄时间为零值 → 仅采纳 thumb，零值不覆盖
			{"path": `D:\pics\f.jpg`, "thumb_path": thumbOK},
			// e：卡片已有 thumb（不在响应内也防御）→ 不覆盖
		},
	})
	if err != nil {
		t.Fatalf("marshal resp: %v", err)
	}

	cards := []model.MediaCard{
		{Path: `D:\pics\a.jpg`},
		{Path: `D:\pics\b.jpg`},
		{Path: `D:\pics\c.jpg`},
		{Path: `D:\pics\d.jpg`},
		{Path: `D:\pics\f.jpg`},
		{Path: `D:\pics\g.jpg`, ThumbPath: "preset"},
	}
	// e：路径在响应中但卡片已有 thumb → 保持原值
	rawBytes := raw
	var respWrap struct {
		Items []map[string]interface{} `json:"items"`
	}
	_ = json.Unmarshal(rawBytes, &respWrap)
	respWrap.Items = append(respWrap.Items, map[string]interface{}{
		"path": `D:\pics\g.jpg`, "thumb_path": thumbOK, "width": 5, "height": 5,
	})
	rawWithE, _ := json.Marshal(respWrap)

	mergeMediaMeta(cards, rawWithE)

	if cards[0].ThumbPath != thumbOK || cards[0].Width != 1920 || cards[0].Height != 1080 || cards[0].TakenAt != 1735689600 {
		t.Fatalf("a.jpg should be fully merged: %+v", cards[0])
	}
	if cards[1].ThumbPath != "" || cards[1].Width != 0 {
		t.Fatalf("b.jpg thumb missing on disk should be skipped: %+v", cards[1])
	}
	if cards[2].ThumbPath != "" {
		t.Fatalf("c.jpg thumb is dir should be skipped: %+v", cards[2])
	}
	if cards[3].ThumbPath != "" || cards[3].Width != 0 {
		t.Fatalf("d.jpg empty thumb should be skipped: %+v", cards[3])
	}
	if cards[4].ThumbPath != thumbOK || cards[4].Width != 0 || cards[4].TakenAt != 0 {
		t.Fatalf("f.jpg should adopt thumb only, keep zero dims: %+v", cards[4])
	}
	if cards[5].ThumbPath != "preset" {
		t.Fatalf("g.jpg preset thumb should not be overwritten: %+v", cards[5])
	}
}

// TestMergeMediaMetaSilentSkip 坏 JSON / error 响应 / 未知路径均静默跳过
func TestMergeMediaMetaSilentSkip(t *testing.T) {
	cards := []model.MediaCard{{Path: `D:\pics\a.jpg`}}

	mergeMediaMeta(cards, []byte("not json"))
	if cards[0].ThumbPath != "" {
		t.Fatalf("bad json should be ignored: %+v", cards[0])
	}
	mergeMediaMeta(cards, []byte(`{"error":"plugin not started"}`))
	if cards[0].ThumbPath != "" {
		t.Fatalf("error response should be ignored: %+v", cards[0])
	}
	mergeMediaMeta(cards, []byte(`{"items":[{"path":"D:\\other.jpg","thumb_path":"x"}]}`))
	if cards[0].ThumbPath != "" {
		t.Fatalf("unknown path should be ignored: %+v", cards[0])
	}
}

// TestEnrichMediaCardsNilManager pluginManager 未初始化时静默跳过
func TestEnrichMediaCardsNilManager(t *testing.T) {
	s := &SearchService{}
	cards := []model.MediaCard{{Path: `D:\pics\a.jpg`}}
	s.enrichMediaCards(cards)
	if cards[0].ThumbPath != "" || cards[0].Width != 0 {
		t.Fatalf("nil manager should be silent no-op: %+v", cards[0])
	}
}

// TestEnrichMediaCardsNoTargets 卡片已有缩略图时不发起钩子（无 panic 即通过）
func TestEnrichMediaCardsNoTargets(t *testing.T) {
	s := &SearchService{}
	cards := []model.MediaCard{{Path: `D:\pics\a.jpg`, ThumbPath: "already"}}
	s.enrichMediaCards(cards) // targets 为空，不应触发任何 RPC
	if cards[0].ThumbPath != "already" {
		t.Fatalf("card should be untouched: %+v", cards[0])
	}
}
