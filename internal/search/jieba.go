// Package search jieba 中文分词器（基于 gse 纯 Go 分词引擎）
// 用于 FTS5 索引和搜索的中文词语级分词，替代 unicode61 单字 token 的局限
package search

import (
	"strings"
	"sync"
	"unicode"

	"github.com/go-ego/gse"
)

var (
	jiebaOnce sync.Once
	jiebaSeg  gse.Segmenter
)

// initJieba 懒加载初始化 jieba 分词器（使用 gse 内置词典）
func initJieba() {
	jiebaOnce.Do(func() {
		// gse 内置词典已包含常用中文词汇，无需额外加载文件
		var err error
		jiebaSeg, err = gse.New()
		if err != nil {
			// 词典加载失败时，gse 返回的 Segmenter 仍可降级使用
			// 此时分词效果可能不理想，但不会 panic
			return
		}
	})
}

// TokenizeChinese 对中文文本进行 jieba 分词，返回空格分隔的分词结果
// 例: "项目报告分析" → "项目 报告 分析"
// 非中文字符保持原样（英文/数字按空格自然分隔）
func TokenizeChinese(text string) string {
	initJieba()

	if text == "" {
		return ""
	}

	// 使用 gse 精确模式分词（HMM 关闭，避免过度拆分）
	words := jiebaSeg.Cut(text, false)

	var result strings.Builder
	for _, w := range words {
		trimmed := strings.TrimSpace(w)
		if trimmed == "" {
			continue
		}
		// 过滤纯标点符号（保留数字/英文/中文）
		if isAllPunct(trimmed) {
			continue
		}
		if result.Len() > 0 {
			result.WriteByte(' ')
		}
		result.WriteString(trimmed)
	}
	return result.String()
}

// TokenizeToSlice 分词并返回字符串切片（用于构建 FTS5 查询）
func TokenizeToSlice(text string) []string {
	result := TokenizeChinese(text)
	if result == "" {
		return nil
	}
	return strings.Fields(result)
}

// isAllPunct 判断字符串是否全部由标点符号组成
func isAllPunct(s string) bool {
	for _, r := range s {
		if !unicode.IsPunct(r) && !unicode.IsSymbol(r) && !unicode.IsSpace(r) {
			return false
		}
	}
	return true
}
