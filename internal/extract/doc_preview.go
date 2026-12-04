package extract

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// doc_preview.go 有界正文提取：给「检索命中大文档」场景一个可预期的耗时上限。
//
// 背景：ledongthuc/pdf 的 Reader.GetPlainText 会把全部页面一次性解析进内存缓冲区，
// 28MB 的长篇小说（上千页）实测可能远超工具调用可接受的等待时间。
// 旧实现只有「整本提取 / 超时放弃」两种结果，超时后模型拿不到任何正文。
//
// 本文件提供第三种结果：到点即停，返回已经解析出来的开头正文（complete=false）。
// 有正文永远优于零正文——模型至少能基于书头内容作答，而不是撞上「文件过大」。

// ExtractDocumentPreview 在 budget 内尽可能多地提取正文。
//   - PDF：页级流式解析（pdftotext 可用时优先，失败自动回退纯 Go），
//     超时/达到 maxBytes 即停止，返回已提取部分（complete=false）；
//   - 其它办公文档：交给 ExtractDocumentText，超时返回错误（这些格式解析很快，
//     超时说明文件异常，不应把半截内容当正文）。
//
// complete=true 表示整篇正文都已提取；maxBytes<=0 时使用提取层的 16MiB 上限。
func ExtractDocumentPreview(path string, budget time.Duration, maxBytes int64) (string, bool, error) {
	if maxBytes <= 0 {
		maxBytes = maxExtractedTextBytes
	}
	if strings.ToLower(filepath.Ext(path)) == ".pdf" {
		return extractPDFPreview(path, budget, maxBytes)
	}
	return extractWithinBudget(path, budget, maxBytes)
}

// extractWithinBudget 非 PDF 文档：整体提取 + 超时闸。
func extractWithinBudget(path string, budget time.Duration, maxBytes int64) (string, bool, error) {
	type result struct {
		text string
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		text, err := extractDocTextFile(path)
		ch <- result{text: trimToByteLimit(text, maxBytes), err: err}
	}()

	timer := time.NewTimer(budget)
	defer timer.Stop()
	select {
	case r := <-ch:
		return r.text, true, r.err
	case <-timer.C:
		return "", false, fmt.Errorf("document extraction exceeded %s", budget)
	}
}

// extractPDFPreview 页级解析 PDF，带时间与字节双上限；单页失败只跳过该页。
// 不设整本体积闸（P0 §3.3）：页级流式本身就是有界的，几百 MB 标书也应能预览开头正文。
func extractPDFPreview(path string, budget time.Duration, maxBytes int64) (string, bool, error) {
	var sb strings.Builder
	res, err := ExtractPagesIncremental(context.Background(), path, PageExtractOptions{
		Budget:    budget,
		MaxBytes:  maxBytes,
		PreferCLI: true,
	}, func(page PageChunk) error {
		sb.WriteString(page.Text)
		return nil
	})
	if err != nil {
		return "", false, err
	}

	out := trimTrailingPartialString(sb.String())
	if strings.TrimSpace(out) == "" {
		if !res.Complete {
			return "", false, fmt.Errorf("document extraction exceeded %s", budget)
		}
		return "", true, ErrDocNoText
	}
	return out, res.Complete, nil
}

// trimToByteLimit 按字节上限截断（rune 安全）。
func trimToByteLimit(text string, maxBytes int64) string {
	if maxBytes <= 0 || int64(len(text)) <= maxBytes {
		return text
	}
	return trimTrailingPartialString(text[:maxBytes])
}
