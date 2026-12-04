package extract

import (
	"context"
	"errors"
	"testing"
)

// TestSplitCLIPages 锁定 pdftotext 输出的换页符切分与页号绑定：
// 页数必须与请求一致，否则回退纯 Go（避免页号错位写进 file_chunks）。
func TestSplitCLIPages(t *testing.T) {
	pages, ok := splitCLIPages("第一页\f第二页\f", 3, 2)
	if !ok {
		t.Fatal("expected split to succeed")
	}
	if len(pages) != 2 {
		t.Fatalf("pages = %d, want 2", len(pages))
	}
	if pages[0].PageNum != 3 || pages[1].PageNum != 4 {
		t.Fatalf("page numbers = %d,%d, want 3,4", pages[0].PageNum, pages[1].PageNum)
	}
	if pages[0].Text != "第一页" || pages[1].Text != "第二页" {
		t.Fatalf("unexpected page text: %+v", pages)
	}

	if _, ok := splitCLIPages("只有一页", 1, 2); ok {
		t.Fatal("page count mismatch should fall back")
	}
}

// TestExtractPagesIncrementalRejectsNonPDF 非 PDF 走页级接口必须返回哨兵错误。
func TestExtractPagesIncrementalRejectsNonPDF(t *testing.T) {
	_, err := ExtractPagesIncremental(context.Background(), "a.docx", PageExtractOptions{}, func(PageChunk) error {
		return nil
	})
	if !errors.Is(err, ErrNotPDF) {
		t.Fatalf("err = %v, want ErrNotPDF", err)
	}
}

// TestNormalizePageRange 页码范围归一化：越界裁剪、游标优先。
func TestNormalizePageRange(t *testing.T) {
	from, to := normalizePageRange(PageExtractOptions{}, 10)
	if from != 1 || to != 10 {
		t.Fatalf("default range = %d..%d, want 1..10", from, to)
	}

	from, to = normalizePageRange(PageExtractOptions{StartPage: 4, FromPage: 1, ToPage: 999}, 10)
	if from != 4 || to != 10 {
		t.Fatalf("cursor range = %d..%d, want 4..10", from, to)
	}

	from, _ = normalizePageRange(PageExtractOptions{StartPage: 11}, 10)
	if from != 11 {
		t.Fatalf("beyond range from = %d, want 11", from)
	}
}

// TestEmitOnePageBudget 单页字节预算：超出即截断并停止后续页，游标由调用方推进。
func TestEmitOnePageBudget(t *testing.T) {
	var got []PageChunk
	res := PageExtractResult{}
	stop, err := emitOnePage(PageChunk{PageNum: 1, Text: "abcdef"}, 3, func(c PageChunk) error {
		got = append(got, c)
		return nil
	}, &res)
	if err != nil {
		t.Fatalf("emitOnePage: %v", err)
	}
	if !stop {
		t.Fatal("truncated page should stop extraction")
	}
	if len(got) != 1 || got[0].Text != "abc" {
		t.Fatalf("emitted = %+v, want truncated \"abc\"", got)
	}
	if res.Emitted != 1 || res.Bytes != 3 || res.FirstPage != 1 {
		t.Fatalf("result = %+v", res)
	}

	// 已达上限：后续页不再回调
	stop, err = emitOnePage(PageChunk{PageNum: 2, Text: "x"}, 3, func(c PageChunk) error {
		got = append(got, c)
		return nil
	}, &res)
	if err != nil || !stop || len(got) != 1 {
		t.Fatalf("over-budget page: stop=%v err=%v emitted=%d", stop, err, len(got))
	}
}

// TestEmitOnePageEmpty 空页（扫描件）不产出，但不消耗预算。
func TestEmitOnePageEmpty(t *testing.T) {
	res := PageExtractResult{}
	stop, err := emitOnePage(PageChunk{PageNum: 5, Text: "  \n"}, 100, func(PageChunk) error {
		t.Fatal("empty page should not be emitted")
		return nil
	}, &res)
	if err != nil || stop {
		t.Fatalf("empty page: stop=%v err=%v", stop, err)
	}
	if res.Emitted != 0 || res.Bytes != 0 {
		t.Fatalf("result = %+v, want zero", res)
	}
}

// TestEmitOnePagePropagatesError 回调错误必须带页号返回，便于调用方定位 checkpoint。
func TestEmitOnePagePropagatesError(t *testing.T) {
	res := PageExtractResult{}
	boom := errors.New("boom")
	_, err := emitOnePage(PageChunk{PageNum: 7, Text: "x"}, 100, func(PageChunk) error {
		return boom
	}, &res)
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want wrapped boom", err)
	}
}
