package extract

// 二进制办公文档正文提取（零外部依赖）：
//   - DOCX/XLSX/PPTX：标准库 archive/zip + encoding/xml 解析 OOXML 包
//   - ODT/ODS/ODP：解析 ODF 包内 content.xml
//   - PDF：ledongthuc/pdf 提取页面纯文本；无文本层（扫描件）时抽取内嵌 JPEG 走 OCR
//   - WPS/ET/DPS：先读魔数判容器；zip 型按内部条目复用上述解析，OLE 二进制按老格式解析
//   - DOC/XLS/PPT：CFB 复合文档 + FIB/piece table、BIFF8、PPT 记录树
//   - RTF：控制字解析（跳过字体表/图片/域指令等不可见目标）
//
// 提取结果接入 readEmbeddingText / readEmbeddingChunks，使办公文档正文参与语义嵌入；
// 解析失败返回明确哨兵错误，由调用方打 Warn 并决定是否重试，绝不在提取层静默降级。

import (
	"archive/zip"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// 提取上限：正文按解压后字符量限制（而非原始文件大小），防止大文档被体积闸误杀。
const (
	// maxExtractedTextBytes 单文件解压后正文硬上限（16MiB，约 550 万中文字；chunk 上限仍会二次裁剪）
	maxExtractedTextBytes = 16 << 20
	// maxZipEntryExpandBytes 单 entry 解压上限（与 MaxZipEntryBytes 同源）。
	// P0 起不再用「整包解压总量」闸（几 GB PPTX 会被误杀），改为逐 entry 限流：
	// 超限只跳过该 entry，正文累计仍受 maxExtractedTextBytes 约束。
	maxZipEntryExpandBytes = MaxZipEntryBytes
	// maxArchiveExpandBytes OLE 复合文档（CFB）单流读取上限（防畸形块链无限扩张）。
	maxArchiveExpandBytes = 128 << 20
	// maxOfficeDocRawBytes 办公文档原始体积闸；取值与 MaxOfficeDocRawBytes 同源
	maxOfficeDocRawBytes = MaxOfficeDocRawBytes
)

// officeContainer 办公文档容器类型
type officeContainer int

const (
	containerUnknown officeContainer = iota
	containerZip
	containerOLE
)

// extractDocText 按扩展名提取办公文档正文；不支持的格式返回 error。
func extractDocText(path string) (string, error) {
	return extractDocTextWithOCR(path, nil)
}

// extractDocTextWithOCR 同 extractDocText，但扫描版 PDF 可用注入的 OCR 引擎兜底。
func extractDocTextWithOCR(path string, ocr OCRFunc) (string, error) {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".pdf":
		return extractPdfTextWithOCR(path, ocr)
	case ".doc":
		return extractDocBinary(path)
	case ".xls":
		return extractXlsBinary(path)
	case ".ppt":
		return extractPptBinary(path)
	case ".rtf":
		return extractRtfText(path)
	case ".docx", ".xlsx", ".pptx", ".odt", ".ods", ".odp":
		return extractModernOffice(path, ext, ocr)
	case ".wps", ".et", ".dps":
		return extractLegacyOrZip(path, ocr)
	default:
		return "", fmt.Errorf("unsupported doc format: %s", ext)
	}
}

// extractModernOffice 现代 OOXML/ODF：必须是 zip；OLE 一律按加密文档处理。
//
// 体积约束（P0 §3.3）：zip 容器按 entry 流式读取（媒体目录零解压、单 entry 64MiB 上限），
// 不在入口做整包体积闸——几 GB 的 PPTX 正文通常只有几十 KB；OLE 分支直接返回加密错误，无需解包。
func extractModernOffice(path, ext string, ocr OCRFunc) (string, error) {
	container, err := sniffOfficeContainer(path)
	if err != nil {
		return "", err
	}
	switch container {
	case containerZip:
		return extractZipOfficeText(path, ocr)
	case containerOLE:
		// Office 加密（打开密码）后的 OOXML 就是 OLE 复合容器（EncryptedPackage）
		return "", fmt.Errorf("%w: %s 为 OLE 容器（通常是设置了打开密码）", ErrDocEncrypted, filepath.Base(path))
	default:
		return "", fmt.Errorf("unrecognized container for %s", filepath.Base(path))
	}
}

// extractLegacyOrZip WPS 三件套：按前 4 字节魔数判容器。
//   - PK\x03\x04 → zip 型（新版 WPS 兼容 OOXML），走内部条目分派（逐 entry 流式，无整包闸）
//   - D0 CF 11 E0 → OLE 老二进制，按内部流判定实际格式（Word/Excel/PPT），无法识别才仅文件名
func extractLegacyOrZip(path string, ocr OCRFunc) (string, error) {
	container, err := sniffOfficeContainer(path)
	if err != nil {
		return "", err
	}
	switch container {
	case containerZip:
		return extractZipOfficeText(path, ocr)
	case containerOLE:
		// OLE 老二进制需整份载入解析，保留原始体积闸
		if err := checkOfficeRawSize(path); err != nil {
			return "", err
		}
		return extractOleOfficeAuto(path)
	default:
		return "", fmt.Errorf("unrecognized container for %s", filepath.Base(path))
	}
}

// extractOleOfficeAuto 按 OLE 内部流判定老格式并分派解析；未知流返回"仅文件名"标记。
func extractOleOfficeAuto(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return "", err
	}
	c, err := openCFB(f, st.Size())
	f.Close()
	if err != nil {
		return "", fmt.Errorf("ole container: %w", err)
	}
	switch {
	case c.hasStream("WordDocument"):
		return extractDocBinary(path)
	case c.hasStream("Workbook") || c.hasStream("Book"):
		return extractXlsBinary(path)
	case c.hasStream("PowerPoint Document"):
		return extractPptBinary(path)
	default:
		return "", ErrDocFilenameOnly
	}
}

// checkOfficeRawSize 原始体积闸（只挡异常大文件，正常大文档仍可按正文上限截断）
func checkOfficeRawSize(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.Size() > maxOfficeDocRawBytes {
		return fmt.Errorf("%w: %d bytes", ErrDocTooLarge, info.Size())
	}
	return nil
}

// sniffOfficeContainer 读前 8 字节判容器：PK\x03\x04 → zip；D0 CF 11 E0 → OLE。
func sniffOfficeContainer(path string) (officeContainer, error) {
	f, err := os.Open(path)
	if err != nil {
		return containerUnknown, err
	}
	defer f.Close()

	var hdr [8]byte
	n, err := io.ReadFull(f, hdr[:])
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		return containerUnknown, fmt.Errorf("read magic: %w", err)
	}
	switch {
	case n >= 4 && hdr[0] == 'P' && hdr[1] == 'K' && hdr[2] == 0x03 && hdr[3] == 0x04:
		return containerZip, nil
	case n >= 4 && hdr[0] == 0xD0 && hdr[1] == 0xCF && hdr[2] == 0x11 && hdr[3] == 0xE0:
		return containerOLE, nil
	default:
		return containerUnknown, fmt.Errorf("unknown container magic: % X", hdr[:n])
	}
}

// extractZipOfficeText 打开 zip 后按内部条目自动分派（同一套逻辑兼容 zip 型 WPS/ET/DPS）。
func extractZipOfficeText(path string, ocr OCRFunc) (string, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return "", fmt.Errorf("open office zip: %w", err)
	}
	defer zr.Close()

	var text string
	var textErr error
	switch {
	case entryExists(zr, "xl/workbook.xml") || entryExists(zr, "xl/sharedStrings.xml"):
		text, textErr = extractXlsxText(zr)
	case entryPrefixExists(zr, "ppt/slides/"):
		text, textErr = extractPptxText(zr)
	case entryExists(zr, "word/document.xml"):
		text, textErr = extractDocxTextFromZip(zr)
	case entryExists(zr, "content.xml"):
		text, textErr = extractOdfText(zr)
	default:
		return "", fmt.Errorf("unrecognized OOXML/ODF package: %s", filepath.Base(path))
	}

	// 文档内嵌图片 OCR：表格截图/流程图/扫描插页里的文字追加到正文，
	// 否则"文档里明明有这行字，却搜不到"。正文提取失败但有 OCR 文字时同样放行。
	ocrText := ocrOfficePackageImages(zr, ocr)
	if ocrText == "" {
		return text, textErr
	}
	merged := strings.TrimSpace(strings.TrimSpace(text) + "\n" + ocrText)
	if len(merged) > maxExtractedTextBytes {
		merged = trimTrailingPartialString(merged[:maxExtractedTextBytes])
	}
	return merged, nil
}

// extractDocxText 解析 .docx：解包 zip 后读取 word/document.xml。
func extractDocxText(path string) (string, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return "", fmt.Errorf("open docx zip: %w", err)
	}
	defer zr.Close()
	return extractDocxTextFromZip(zr)
}

// extractDocxTextFromZip 收集 <w:t> 文本（段落 <w:p> 处换行）。
func extractDocxTextFromZip(zr *zip.ReadCloser) (string, error) {
	lim := &textLimiter{}
	rc, err := openZipEntry(zr, "word/document.xml", lim)
	if err != nil {
		return "", err
	}
	defer rc.Close()

	dec := xml.NewDecoder(rc)
	inText := false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("parse document.xml: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "t":
				inText = true
			case "p":
				lim.write("\n")
			}
		case xml.EndElement:
			if t.Name.Local == "t" {
				inText = false
			}
		case xml.CharData:
			if inText {
				lim.write(string(t))
			}
		}
		if lim.full() {
			break
		}
	}
	if strings.TrimSpace(lim.buf.String()) == "" {
		return "", ErrDocNoText
	}
	return lim.buf.String(), nil
}

// extractXlsxText：sharedStrings.xml 建字符串表，再按 sheet 数字序收集单元格文本。
func extractXlsxText(zr *zip.ReadCloser) (string, error) {
	lim := &textLimiter{}
	shared, err := readXlsxSharedStrings(zr, lim)
	if err != nil {
		return "", err
	}

	var sheets []string
	for _, f := range zr.File {
		if strings.HasPrefix(f.Name, "xl/worksheets/") && strings.HasSuffix(f.Name, ".xml") {
			sheets = append(sheets, f.Name)
		}
	}
	if len(sheets) == 0 {
		return "", fmt.Errorf("no worksheet found in xlsx")
	}
	sort.Slice(sheets, func(i, j int) bool { return entryRank(sheets[i]) < entryRank(sheets[j]) })

	for _, name := range sheets {
		if err := collectXlsxSheet(zr, name, shared, lim); err != nil {
			// 单个 sheet 超过单 entry 上限只跳过它（大报表常见），其余 sheet 继续。
			if errors.Is(err, ErrZipEntryTooLarge) {
				continue
			}
			return "", err
		}
		lim.write("\n")
		if lim.full() {
			break
		}
	}
	if strings.TrimSpace(lim.buf.String()) == "" {
		return "", ErrDocNoText
	}
	return lim.buf.String(), nil
}

// readXlsxSharedStrings 解析 xl/sharedStrings.xml：<si> 内全部 <t> 拼接为一条共享字符串。
func readXlsxSharedStrings(zr *zip.ReadCloser, lim *textLimiter) ([]string, error) {
	if !entryExists(zr, "xl/sharedStrings.xml") {
		return nil, nil
	}
	rc, err := openZipEntry(zr, "xl/sharedStrings.xml", lim)
	if err != nil {
		return nil, err
	}
	defer rc.Close()

	var out []string
	var cur strings.Builder
	inT := false
	inSI := false
	dec := xml.NewDecoder(rc)
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("parse sharedStrings.xml: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "si":
				inSI = true
				cur.Reset()
			case "t":
				if inSI {
					inT = true
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inT = false
			case "si":
				out = append(out, cur.String())
				inSI = false
			}
		case xml.CharData:
			if inT {
				cur.Write(t)
			}
		}
	}
	return out, nil
}

// collectXlsxSheet 解析单个 worksheet：<c t="s"> 按下标取共享串，inlineStr 取 <is><t>，其余取 <v>。
func collectXlsxSheet(zr *zip.ReadCloser, name string, shared []string, lim *textLimiter) error {
	rc, err := openZipEntry(zr, name, lim)
	if err != nil {
		return err
	}
	defer rc.Close()

	dec := xml.NewDecoder(rc)
	var val, inline strings.Builder
	cellType := ""
	inV, inT := false, false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("parse %s: %w", name, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "c":
				cellType = attrLocal(t, "t")
				val.Reset()
				inline.Reset()
			case "v":
				inV = true
			case "t":
				if cellType == "inlineStr" {
					inT = true
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "v":
				inV = false
			case "t":
				inT = false
			case "c":
				if text := xlsxCellText(cellType, val.String(), inline.String(), shared); text != "" {
					lim.write(text)
					lim.write("\t")
				}
			case "row":
				lim.write("\n")
			}
		case xml.CharData:
			if inV {
				val.Write(t)
			}
			if inT {
				inline.Write(t)
			}
		}
		if lim.full() {
			break
		}
	}
	return nil
}

// xlsxCellText 单元格值解析：共享串下标 / 内联字符串 / 原始值（数字、日期序列号等）。
func xlsxCellText(cellType, val, inline string, shared []string) string {
	switch cellType {
	case "s":
		i, err := strconv.Atoi(strings.TrimSpace(val))
		if err != nil || i < 0 || i >= len(shared) {
			return ""
		}
		return shared[i]
	case "inlineStr":
		return inline
	default:
		return strings.TrimSpace(val)
	}
}

// extractPptxText：按 slide 数字序收集 <a:t> 文本，段落 </a:p> 换行。
func extractPptxText(zr *zip.ReadCloser) (string, error) {
	var slides []string
	for _, f := range zr.File {
		if strings.HasPrefix(f.Name, "ppt/slides/slide") && strings.HasSuffix(f.Name, ".xml") {
			slides = append(slides, f.Name)
		}
	}
	if len(slides) == 0 {
		return "", fmt.Errorf("no slide found in pptx")
	}
	sort.Slice(slides, func(i, j int) bool { return entryRank(slides[i]) < entryRank(slides[j]) })

	lim := &textLimiter{}
	for _, name := range slides {
		rc, err := openZipEntry(zr, name, lim)
		if err != nil {
			// 单页幻灯片超过单 entry 上限只跳过该页，不影响整套 PPT。
			if errors.Is(err, ErrZipEntryTooLarge) {
				lim.write("\n")
				continue
			}
			return "", err
		}
		dec := xml.NewDecoder(rc)
		inText := false
		for {
			tok, err := dec.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				rc.Close()
				return "", fmt.Errorf("parse %s: %w", name, err)
			}
			switch t := tok.(type) {
			case xml.StartElement:
				if t.Name.Local == "t" {
					inText = true
				}
			case xml.EndElement:
				switch t.Name.Local {
				case "t":
					inText = false
				case "p":
					lim.write("\n")
				}
			case xml.CharData:
				if inText {
					lim.write(string(t))
				}
			}
			if lim.full() {
				break
			}
		}
		rc.Close()
		lim.write("\n")
		if lim.full() {
			break
		}
	}
	if strings.TrimSpace(lim.buf.String()) == "" {
		return "", ErrDocNoText
	}
	return lim.buf.String(), nil
}

// extractOdfText：解析 content.xml，收集 <text:h>/<text:p> 文本（表格单元格天然内嵌 <text:p>）。
func extractOdfText(zr *zip.ReadCloser) (string, error) {
	lim := &textLimiter{}
	rc, err := openZipEntry(zr, "content.xml", lim)
	if err != nil {
		return "", err
	}
	defer rc.Close()

	dec := xml.NewDecoder(rc)
	inPara := false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("parse content.xml: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "p", "h":
				inPara = true
			case "tab":
				lim.write("\t")
			case "s":
				lim.write(" ")
			case "line-break":
				lim.write("\n")
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "p", "h":
				lim.write("\n")
				inPara = false
			}
		case xml.CharData:
			if inPara {
				lim.write(string(t))
			}
		}
		if lim.full() {
			break
		}
	}
	if strings.TrimSpace(lim.buf.String()) == "" {
		return "", ErrDocNoText
	}
	return lim.buf.String(), nil
}

// extractPdfText 提取 PDF 全部页面纯文本：页级流式（pdftotext 可用时优先），
// 不再调用 Reader.GetPlainText 一次性缓冲整本内容，几百 MB 标书也不会瞬时撑爆内存。
// 内存由页级流式 + maxExtractedTextBytes 正文预算约束，故不设整本体积闸（P0 §3.3）。
func extractPdfText(path string) (string, error) {
	var sb strings.Builder
	if _, err := ExtractPagesIncremental(context.Background(), path, PageExtractOptions{
		MaxBytes:  maxExtractedTextBytes,
		PreferCLI: true,
	}, func(page PageChunk) error {
		sb.WriteString(page.Text)
		return nil
	}); err != nil {
		return "", err
	}
	return trimTrailingPartialString(sb.String()), nil
}

// extractDocTextFile 读取文档正文；失败/为空返回哨兵错误（调用方据此打日志与决定重试）。
func extractDocTextFile(path string) (string, error) {
	return extractDocTextFileWithOCR(path, nil)
}

// extractDocTextFileWithOCR 同 extractDocTextFile，额外允许扫描版 PDF 走 OCR。
func extractDocTextFileWithOCR(path string, ocr OCRFunc) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if info.IsDir() || info.Size() == 0 {
		return "", ErrDocNoText
	}
	content, err := extractDocTextWithOCR(path, ocr)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(content) == "" {
		return "", ErrDocNoText
	}
	return content, nil
}

// textLimiter 正文量上限：正文满后停止写入（截断，不报错）。
// 单 entry 解压量由 countingReader 独立限流，二者职责分离。
type textLimiter struct {
	buf strings.Builder
}

func (l *textLimiter) write(s string) {
	if s == "" || l.full() {
		return
	}
	remain := maxExtractedTextBytes - l.buf.Len()
	if len(s) > remain {
		l.buf.WriteString(trimTrailingPartialString(s[:remain]))
		return
	}
	l.buf.WriteString(s)
}

// full 视为已满的阈值留 3 字节余量：截断点回退不完整 UTF-8 尾部后可能略低于硬上限，
// 不预留余量会导致解析循环继续读完整包（截断已生效但白耗 CPU）。
func (l *textLimiter) full() bool {
	return l.buf.Len() >= maxExtractedTextBytes-3
}

// countingReader 统计单 entry 解压后字节数，超 MaxZipEntryBytes 即中断读取。
type countingReader struct {
	r        io.Reader
	expanded int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.expanded += int64(n)
	if c.expanded > maxZipEntryExpandBytes {
		return n, fmt.Errorf("%w: entry decompressed content exceeds %d MB", ErrZipEntryTooLarge, maxZipEntryExpandBytes>>20)
	}
	return n, err
}

// limitedReadCloser 包装 io.Reader + 原 Close
type limitedReadCloser struct {
	io.Reader
	io.Closer
}

// openZipEntry 打开 zip 内指定条目并套上单 entry 解压限流。
// 头部声明体积已超上限时直接返回 ErrZipEntryTooLarge，调用方可跳过该 entry。
func openZipEntry(zr *zip.ReadCloser, name string, lim *textLimiter) (io.ReadCloser, error) {
	for _, f := range zr.File {
		if f.Name != name {
			continue
		}
		if f.UncompressedSize64 > MaxZipEntryBytes {
			return nil, fmt.Errorf("%w: %s (%d bytes)", ErrZipEntryTooLarge, name, f.UncompressedSize64)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("open %s: %w", name, err)
		}
		return &limitedReadCloser{Reader: &countingReader{r: rc}, Closer: rc}, nil
	}
	return nil, fmt.Errorf("%s not found in package", name)
}

func entryExists(zr *zip.ReadCloser, name string) bool {
	for _, f := range zr.File {
		if f.Name == name {
			return true
		}
	}
	return false
}

func entryPrefixExists(zr *zip.ReadCloser, prefix string) bool {
	for _, f := range zr.File {
		if strings.HasPrefix(f.Name, prefix) {
			return true
		}
	}
	return false
}

// entryRank 从 sheet12.xml / slide3.xml 提取编号用于自然排序。
func entryRank(name string) int {
	base := strings.TrimSuffix(filepath.Base(name), filepath.Ext(name))
	i := len(base) - 1
	for i >= 0 && base[i] >= '0' && base[i] <= '9' {
		i--
	}
	n, _ := strconv.Atoi(base[i+1:])
	return n
}

// attrLocal 读取 StartElement 属性（忽略命名空间前缀）。
func attrLocal(se xml.StartElement, name string) string {
	for _, a := range se.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

// trimTrailingPartialString 回退尾部不完整的 UTF-8 字节（截断点可能落在多字节字符中间）。
func trimTrailingPartialString(s string) string {
	if s == "" {
		return s
	}
	return string(TrimTrailingPartialRune([]byte(s)))
}

// TrimTrailingPartialRune 回退尾部不完整的 UTF-8 字节（最多 3 字节）：
// 修复窗口边界截断多字节字符导致的整份内容误判为非法 UTF-8（详见历史 8KB 边界修复）。
// 提取层与 embed 的文本读取路径共用这一实现，不要在调用方复制逻辑。
func TrimTrailingPartialRune(data []byte) []byte {
	trimmed := data
	for len(trimmed) > 0 {
		r, size := utf8.DecodeLastRune(trimmed)
		if r != utf8.RuneError || size > 1 {
			break
		}
		trimmed = trimmed[:len(trimmed)-1]
	}
	return trimmed
}
