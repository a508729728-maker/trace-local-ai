package extract

// outline.go 结构化目录特征提取（2026-11-07 v2：AI 章节定位增强）。
//
// 设计定位：作为 ai_read_chapter.go「正则第N章」之外的层1——不依赖正文里出现
// 「第N章」字样，而是抓取文档格式自带的目录/结构标签：
//   - PDF  → 页级目录（每页首行 + 页码；真书签 Bookmark 需 pdfcpu 依赖，后续单独评估）
//   - DOCX → word/document.xml 的 Heading1-6 / 标题1-6 样式段落（含 outlineLvl）
//   - PPTX → 每张幻灯片的首个文本（a:t）做条目，幻灯片号即页码
//
// 调用方（service 层）负责把条目锚定回提取正文的字节偏移；本文件只负责读结构。

import (
	"archive/zip"
	"bufio"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/plugin/doctypes"
)

// OutlineEntry 大纲条目：层级 + 标题 + 页码（Page=0 表示无页概念的格式，如 DOCX）。
type OutlineEntry struct {
	Level int
	Title string
	Page  int
}

const (
	// outlineMaxEntries 大纲条目硬上限（与 service 目录渲染上限对齐）。
	outlineMaxEntries = 400
	// outlinePDFMaxPages PDF 页目录最多扫前 N 页（限制提取工作量）。
	outlinePDFMaxPages = 400
	// outlinePDFBudget PDF 页目录提取预算。
	outlinePDFBudget = 15 * time.Second
	// outlinePDFMaxBytes PDF 页目录提取正文字节上限（只需要每页首行）。
	outlinePDFMaxBytes = 4 << 20
	// outlineTitleMaxRunes 条目标题截断长度（页首行/幻灯片标题可能超长）。
	outlineTitleMaxRunes = 60
	// outlineXMLLimit document.xml / slide xml 读取字节上限（防超大 XML 拖垮内存）。
	outlineXMLLimit = 64 << 20
)

// ExtractOutline 提取文档内置大纲（PDF 页目录 / DOCX heading / PPTX 幻灯片标题）。
// 不支持的扩展名返回错误；条目不足时由调用方降级到正则/窗口。
// 支持范围由 doctypes 的 Outline 能力位统一判定，下方 switch 仅负责按类型分派。
func ExtractOutline(ctx context.Context, path, ext string) ([]OutlineEntry, error) {
	ext = strings.ToLower(ext)
	if !doctypes.SupportsOutline(ext) {
		return nil, fmt.Errorf("outline: unsupported ext %s", ext)
	}
	switch ext {
	case ".pdf":
		return pdfPageOutline(ctx, path)
	case ".docx":
		return docxOutline(path)
	case ".pptx":
		return pptxOutline(path)
	default:
		return nil, fmt.Errorf("outline: unsupported ext %s", ext)
	}
}

// ━━━━━━━━━━━━━━━ PDF 页级目录 ━━━━━━━━━━━━━━━

// pdfPageNumberRe 纯页码行（页脚「12」「- 13 -」「第14页」等）。
var pdfPageNumberRe = regexp.MustCompile(`^[\s\-—–·.。0-9０-９ivxlcIVXLC]+$|^第[\s0-9０-９]+页$`)

// pdfPageOutline 逐页提取 PDF，取每页首个有效行作为条目（Level=1，Page=页码）。
// 两遍法：先收集全部首行，再过滤出现频率过高的页眉/页脚（同一行出现在 >15% 页面视为装饰行）。
func pdfPageOutline(ctx context.Context, path string) ([]OutlineEntry, error) {
	type firstLine struct {
		page  int
		title string
	}
	var lines []firstLine
	_, err := ExtractPagesIncremental(ctx, path, PageExtractOptions{
		FromPage:  1,
		ToPage:    outlinePDFMaxPages,
		Budget:    outlinePDFBudget,
		MaxBytes:  outlinePDFMaxBytes,
		PreferCLI: true,
	}, func(chunk PageChunk) error {
		if t := pdfFirstMeaningfulLine(chunk.Text); t != "" {
			lines = append(lines, firstLine{page: chunk.PageNum, title: t})
		}
		return nil
	})
	// 超预算/部分失败时 lines 里已有已提取部分，不视为致命错误
	if err != nil && len(lines) == 0 {
		return nil, err
	}
	if len(lines) == 0 {
		return nil, fmt.Errorf("outline: no pages extracted")
	}
	// 页眉/页脚过滤：同一标题出现次数 > max(3, 15%页数) 视为装饰行
	threshold := len(lines) / 7
	if threshold < 3 {
		threshold = 3
	}
	count := make(map[string]int, len(lines))
	for _, l := range lines {
		count[l.title]++
	}
	entries := make([]OutlineEntry, 0, len(lines))
	for _, l := range lines {
		if count[l.title] > threshold {
			continue
		}
		entries = append(entries, OutlineEntry{Level: 1, Title: l.title, Page: l.page})
		if len(entries) >= outlineMaxEntries {
			break
		}
	}
	if len(entries) < 2 {
		return nil, fmt.Errorf("outline: pdf page directory too sparse (%d)", len(entries))
	}
	return entries, nil
}

// pdfFirstMeaningfulLine 取页面文本首个有效行（跳过空行与纯页码行，截断超长）。
func pdfFirstMeaningfulLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || pdfPageNumberRe.MatchString(t) {
			continue
		}
		r := []rune(t)
		if len(r) > outlineTitleMaxRunes {
			return string(r[:outlineTitleMaxRunes]) + "…"
		}
		return t
	}
	return ""
}

// ━━━━━━━━━━━━━━━ DOCX 标题样式大纲 ━━━━━━━━━━━━━━━

// docxHeadingStyleRe Heading1 / heading 1 / 标题1（Word 中英样式名）。
var docxHeadingStyleRe = regexp.MustCompile(`^(?i)heading\s*([1-9])$|^标题\s*([1-9])$`)

// docxOutline 解析 word/document.xml，收集 Heading 样式段落（含 outlineLvl 兜底）。
// 流式解析：段落文本全量收集后按样式决定是否成条目（pStyle 可能出现在文本之后，不能边收边判）。
func docxOutline(path string) ([]OutlineEntry, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = zr.Close() }()
	var docFile *zip.File
	for _, f := range zr.File {
		if f.Name == "word/document.xml" {
			docFile = f
			break
		}
	}
	if docFile == nil {
		return nil, fmt.Errorf("outline: word/document.xml not found")
	}
	rc, err := docFile.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()

	dec := xml.NewDecoder(bufio.NewReaderSize(io.LimitReader(rc, outlineXMLLimit), 64<<10))
	var entries []OutlineEntry
	inP := false
	level := 0
	var texts strings.Builder
	flush := func() {
		if inP && level > 0 {
			title := strings.TrimSpace(texts.String())
			if title != "" {
				r := []rune(title)
				if len(r) > outlineTitleMaxRunes {
					title = string(r[:outlineTitleMaxRunes]) + "…"
				}
				entries = append(entries, OutlineEntry{Level: level, Title: title})
			}
		}
		inP, level = false, 0
		texts.Reset()
	}
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			if len(entries) >= 2 {
				break // XML 尾部损坏但已拿到可用条目，降级使用
			}
			return nil, fmt.Errorf("outline: parse document.xml: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "p":
				flush()
				inP = true
			case "pStyle":
				if inP {
					level = headingLevelFromStyle(attrLocal(t, "val"))
				}
			case "outlineLvl":
				if inP && level == 0 {
					if v, e := strconv.Atoi(attrLocal(t, "val")); e == nil && v >= 0 && v < 9 {
						level = v + 1 // outlineLvl 0 基
					}
				}
			}
		case xml.CharData:
			if inP {
				texts.Write(t)
			}
		case xml.EndElement:
			if t.Name.Local == "p" {
				flush()
			}
		}
		if len(entries) >= outlineMaxEntries {
			break
		}
	}
	if len(entries) < 2 {
		return nil, fmt.Errorf("outline: docx headings too sparse (%d)", len(entries))
	}
	return entries, nil
}

// headingLevelFromStyle 样式名 → 标题级别（Heading1/heading 1/标题1 → 1..9），非标题返回 0。
func headingLevelFromStyle(val string) int {
	m := docxHeadingStyleRe.FindStringSubmatch(strings.TrimSpace(val))
	if len(m) < 3 {
		return 0
	}
	if m[1] != "" {
		if n, e := strconv.Atoi(m[1]); e == nil {
			return n
		}
	}
	if m[2] != "" {
		if n, e := strconv.Atoi(m[2]); e == nil {
			return n
		}
	}
	return 0
}

// ━━━━━━━━━━━━━━━ PPTX 幻灯片目录 ━━━━━━━━━━━━━━━

// pptxSlideNameRe ppt/slides/slideN.xml → N（幻灯片页码）。
var pptxSlideNameRe = regexp.MustCompile(`^ppt/slides/slide([0-9]+)\.xml$`)

// pptxOutline 每张幻灯片取首个 a:t 文本做条目（Level=1，Page=幻灯片号）。
func pptxOutline(path string) ([]OutlineEntry, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = zr.Close() }()
	type slideFile struct {
		num  int
		file *zip.File
	}
	var slides []slideFile
	for _, f := range zr.File {
		if m := pptxSlideNameRe.FindStringSubmatch(f.Name); len(m) >= 2 {
			n, e := strconv.Atoi(m[1])
			if e == nil {
				slides = append(slides, slideFile{num: n, file: f})
			}
		}
	}
	if len(slides) < 2 {
		return nil, fmt.Errorf("outline: pptx slides too sparse (%d)", len(slides))
	}
	sort.Slice(slides, func(i, j int) bool { return slides[i].num < slides[j].num })
	entries := make([]OutlineEntry, 0, len(slides))
	for _, sf := range slides {
		title := ""
		if rc, e := sf.file.Open(); e == nil {
			title = pptxFirstText(rc, outlineXMLLimit)
			_ = rc.Close()
		}
		if title == "" {
			title = fmt.Sprintf("第 %d 页（无标题文本）", sf.num)
		}
		r := []rune(title)
		if len(r) > outlineTitleMaxRunes {
			title = string(r[:outlineTitleMaxRunes]) + "…"
		}
		entries = append(entries, OutlineEntry{Level: 1, Title: title, Page: sf.num})
		if len(entries) >= outlineMaxEntries {
			break
		}
	}
	return entries, nil
}

// pptxFirstText 流式取 XML 内首个非空 <a:t>/<w:t> 文本。
func pptxFirstText(rc io.Reader, limit int64) string {
	dec := xml.NewDecoder(bufio.NewReaderSize(io.LimitReader(rc, limit), 64<<10))
	capturing := false
	var sb strings.Builder
	for {
		tok, err := dec.Token()
		if err != nil {
			return strings.TrimSpace(sb.String())
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "t" {
				capturing = true
				sb.Reset()
			}
		case xml.CharData:
			if capturing {
				sb.Write(t)
			}
		case xml.EndElement:
			if t.Name.Local == "t" && capturing {
				if s := strings.TrimSpace(sb.String()); s != "" {
					return s
				}
				capturing = false
			}
		}
	}
}
