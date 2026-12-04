package extract

// page_stream.go PDF 页级流式提取（P0 §3.3）：把「整本一次性解析」下沉为
// 「按页 / 按批产出」，让几百 MB 的标书 PDF 也能在时间与内存预算内渐进产出切片。
//
// 两条通道：
//   - pdftotext（可选）：一次取一批页，按换页符切回页号，速度显著更快；
//   - ledongthuc/pdf（默认）：逐页 GetPlainText，单页畸形只跳过该页。
//
// 预算语义（与 ExtractDocumentPreview 一致）：到点即停，返回已解析部分，
// Complete=false、NextPage 为续跑游标——超预算暂停而不是整文件失败。

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/ledongthuc/pdf"
)

// 切片来源标签（写入 file_chunks.source，检索侧据此区分正文/OCR/字幕/帧）。
const (
	SourceText     = "text"
	SourceOCR      = "ocr"
	SourceASR      = "asr"
	SourceSubtitle = "subtitle"
	SourceFrame    = "frame"
	SourceSlide    = "slide"
)

const (
	// defaultPageBatch 默认每批页数：50 页一片，兼顾 checkpoint 粒度与单批耗时。
	defaultPageBatch = 50
	// defaultPageMaxBytes 未指定正文上限时沿用提取层 16MiB 上限。
	defaultPageMaxBytes = maxExtractedTextBytes
)

// PageChunk 单页正文（PageNum 从 1 起）。
type PageChunk struct {
	PageNum int
	Text    string
}

// PageEmitFunc 单页回调；返回错误即中止提取（调用方用于落 checkpoint / 取消）。
type PageEmitFunc func(chunk PageChunk) error

// PageExtractOptions 页级提取参数。
//
//	FromPage/ToPage 为空时表示全本；StartPage 为续跑游标（含该页）；
//	Budget<=0 表示不限时；MaxBytes<=0 使用 16MiB 默认上限；
//	PreferCLI 允许在 pdftotext 可用时走外部加速通道（失败自动回退纯 Go）。
type PageExtractOptions struct {
	FromPage  int
	ToPage    int
	StartPage int
	PageBatch int
	Budget    time.Duration
	MaxBytes  int64
	PreferCLI bool
}

// PageExtractResult 页级提取结果（成功与超预算部分产出都会返回）。
type PageExtractResult struct {
	// FirstPage 本次实际产出的第一页（无产出时为 0）。
	FirstPage int
	// NextPage 下次续跑应从哪一页开始（Complete=true 时等于末页+1）。
	NextPage int
	// Emitted 本次回调产出的页数（不含空页）。
	Emitted int
	// Bytes 本次产出的正文累计字节。
	Bytes int64
	// Complete 是否把 [StartPage, ToPage] 全部处理完。
	Complete bool
	// UsedCLI 本次是否走了 pdftotext 加速通道。
	UsedCLI bool
}

// ExtractPagesIncremental 页级增量提取 PDF 正文，按页回调 emit。
//
// 续跑：调用方记录 result.NextPage，下次作为 StartPage 传入即可从断点继续；
// 单页无文本（扫描件）不回调但游标照常推进，不会被误判为失败。
func ExtractPagesIncremental(ctx context.Context, path string, opt PageExtractOptions, emit PageEmitFunc) (PageExtractResult, error) {
	var res PageExtractResult
	if !strings.EqualFold(filepath.Ext(path), ".pdf") {
		return res, fmt.Errorf("%w: %s", ErrNotPDF, filepath.Base(path))
	}
	if emit == nil {
		return res, fmt.Errorf("page emit func is nil")
	}

	f, r, err := pdf.Open(path)
	if err != nil {
		return res, fmt.Errorf("open pdf: %w", err)
	}
	defer f.Close()

	total := r.NumPage()
	if total <= 0 {
		return res, ErrDocNoText
	}

	from, to := normalizePageRange(opt, total)
	res.NextPage = from
	if from > to {
		res.Complete = true
		return res, nil
	}

	batch := opt.PageBatch
	if batch <= 0 {
		batch = defaultPageBatch
	}
	maxBytes := opt.MaxBytes
	if maxBytes <= 0 {
		maxBytes = defaultPageMaxBytes
	}
	var deadline time.Time
	if opt.Budget > 0 {
		deadline = time.Now().Add(opt.Budget)
	}

	cursor := from
	for cursor <= to {
		if expired(deadline) {
			return res, nil
		}
		batchEnd := min(cursor+batch-1, to)

		// 加速通道：一次取一批页，失败则本批回退纯 Go 逐页解析。
		if opt.PreferCLI && PDFCLIAvailable() {
			if pages, ok := pagesFromCLI(ctx, path, cursor, batchEnd); ok {
				res.UsedCLI = true
				stop, emitErr := emitPages(pages, maxBytes, emit, &res)
				if emitErr != nil {
					return res, emitErr
				}
				if stop {
					return res, nil
				}
				cursor = batchEnd + 1
				res.NextPage = cursor
				continue
			}
		}

		for page := cursor; page <= batchEnd; page++ {
			if expired(deadline) {
				return res, nil
			}
			text, ok := pagePlainText(r, page)
			if !ok {
				res.NextPage = page + 1
				continue
			}
			stop, emitErr := emitOnePage(PageChunk{PageNum: page, Text: text}, maxBytes, emit, &res)
			if emitErr != nil {
				return res, emitErr
			}
			if stop {
				return res, nil
			}
			res.NextPage = page + 1
		}
		cursor = batchEnd + 1
	}

	res.Complete = true
	res.NextPage = to + 1
	return res, nil
}

// ExtractPDFPages 收集 [from, to] 页正文（小范围预览/单测用），超出预算返回已解析部分。
func ExtractPDFPages(path string, from, to int, budget time.Duration) ([]PageChunk, bool, error) {
	var out []PageChunk
	res, err := ExtractPagesIncremental(context.Background(), path, PageExtractOptions{
		FromPage: from,
		ToPage:   to,
		Budget:   budget,
	}, func(c PageChunk) error {
		out = append(out, c)
		return nil
	})
	if err != nil {
		return out, res.Complete, err
	}
	return out, res.Complete, nil
}

// normalizePageRange 归一化页码范围：缺省从第 1 页到末页，越界按全本裁剪。
func normalizePageRange(opt PageExtractOptions, total int) (int, int) {
	from := opt.StartPage
	if from <= 0 {
		from = opt.FromPage
	}
	if from <= 0 {
		from = 1
	}
	to := opt.ToPage
	if to <= 0 || to > total {
		to = total
	}
	if from > total {
		from = total + 1
	}
	return from, to
}

// expired 预算是否已耗尽（deadline 为零值表示不限时）。
func expired(deadline time.Time) bool {
	return !deadline.IsZero() && time.Now().After(deadline)
}

// pagesFromCLI 通过 pdftotext 取一批页并按换页符还原页号。
// 页数不符（布局差异/输出异常）时返回 ok=false，由调用方回退纯 Go，避免页号错位。
func pagesFromCLI(ctx context.Context, path string, from, to int) ([]PageChunk, bool) {
	text, err := ExtractPDFRangeCLI(ctx, path, from, to)
	if err != nil {
		return nil, false
	}
	return splitCLIPages(text, from, to-from+1)
}

// splitCLIPages 按换页符（\f）切分 pdftotext 输出并绑定页号。
// pdftotext 常在末页后额外输出一个换页符（尾元素为空），该情况按需裁掉。
func splitCLIPages(text string, firstPage, want int) ([]PageChunk, bool) {
	parts := strings.Split(text, "\f")
	if len(parts) == want+1 && strings.TrimSpace(parts[len(parts)-1]) == "" {
		parts = parts[:want]
	}
	if len(parts) != want {
		return nil, false
	}
	pages := make([]PageChunk, 0, want)
	for i, p := range parts {
		pages = append(pages, PageChunk{PageNum: firstPage + i, Text: p})
	}
	return pages, true
}

// emitPages 回调一批页，返回 stop=true 表示预算已耗尽应停止提取。
func emitPages(pages []PageChunk, maxBytes int64, emit PageEmitFunc, res *PageExtractResult) (bool, error) {
	for _, p := range pages {
		stop, err := emitOnePage(p, maxBytes, emit, res)
		if err != nil {
			return true, err
		}
		res.NextPage = p.PageNum + 1
		if stop {
			return true, nil
		}
	}
	return false, nil
}

// emitOnePage 单页字节预算裁剪与回调，返回 stop=true 表示后续页不再处理。
func emitOnePage(p PageChunk, maxBytes int64, emit PageEmitFunc, res *PageExtractResult) (bool, error) {
	if strings.TrimSpace(p.Text) == "" {
		return false, nil // 空页（扫描件）不产出，但游标由调用方推进
	}

	text := p.Text
	truncated := false
	if res.Bytes >= maxBytes {
		return true, nil
	}
	if remain := maxBytes - res.Bytes; int64(len(text)) > remain {
		text = trimTrailingPartialString(text[:remain])
		truncated = true
	}

	if err := emit(PageChunk{PageNum: p.PageNum, Text: text}); err != nil {
		return true, fmt.Errorf("emit page %d: %w", p.PageNum, err)
	}
	res.Emitted++
	res.Bytes += int64(len(text))
	if res.FirstPage == 0 {
		res.FirstPage = p.PageNum
	}
	return truncated, nil
}

// pagePlainText 取单页纯文本；字体表传 nil，让库内部按页自建缓存
// （自行共享字体表会在 CJK 自定义编码上解出乱码）。
// 单页畸形内容可能 panic，这里兜底为「该页无正文」，不影响整本提取。
func pagePlainText(r *pdf.Reader, index int) (text string, ok bool) {
	defer func() {
		if recover() != nil {
			text, ok = "", false
		}
	}()
	text, err := r.Page(index).GetPlainText(nil)
	if err != nil {
		return "", false
	}
	return text, true
}
