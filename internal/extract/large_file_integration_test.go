package extract

// 大文件验收夹具集成测试（P0 §4）。
//
// 默认 skip：夹具体量大（默认 500MB PDF / 2GB PPTX，写盘与解析都重），
// 用 P0_LARGE=1 显式开启；可用 P0_LARGE_PDF_MB / P0_LARGE_PPTX_MB 调整体量（CI 冒烟可调小）。
//
// 覆盖的验收指标：
//   - 500MB PDF：前 50 页 30s 内可解析、全本页级流式完成、峰值 RSS < 1.5GB、续跑游标生效；
//   - 2GB PPTX（ppt/media 塞大文件）：只索引正文、media/ 零解压、耗时 ≤ 2 分钟、峰值 RSS < 1.5GB。

import (
	"archive/zip"
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// maxLargeFilePeakRSS 验收峰值内存上限（P0 §4：< 1.5GB）。
const maxLargeFilePeakRSS = 1536 << 20

// requireP0Large 大文件集成测试门控（沿用仓库 P0_STAGE2=1 的显式开关惯例）。
func requireP0Large(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("skip large-file integration test in -short mode")
	}
	if os.Getenv("P0_LARGE") != "1" {
		t.Skip("set P0_LARGE=1 to run large-file integration tests")
	}
}

// envSizeMB 读取体量覆盖值（MB），未设置时用默认值。
func envSizeMB(key string, def int) int64 {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return int64(n)
		}
	}
	return int64(def)
}

// TestLargePDFPageStreaming 500MB PDF：页级流式提取不被整本体积闸挡住（P0 §3.3/§4）。
func TestLargePDFPageStreaming(t *testing.T) {
	requireP0Large(t)

	const pages = 200
	dir := t.TempDir()
	path := filepath.Join(dir, "large.pdf")
	padBytes := envSizeMB("P0_LARGE_PDF_MB", 500) << 20
	size := buildLargePDF(t, path, pages, padBytes)
	if size <= padBytes {
		t.Fatalf("fixture too small: %d <= %d", size, padBytes)
	}
	t.Logf("fixture: %s (%d MB, %d pages)", filepath.Base(path), size>>20, pages)

	// 验收①：前 50 页 30s 内可解析（页级流式首段可用）
	start := time.Now()
	pages50, complete, err := ExtractPDFPages(path, 1, 50, 30*time.Second)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("ExtractPDFPages(first 50): %v", err)
	}
	if !complete || len(pages50) != 50 {
		t.Fatalf("first 50 pages: complete=%v got=%d, want 50", complete, len(pages50))
	}
	if elapsed > 30*time.Second {
		t.Errorf("first 50 pages took %s, want < 30s", elapsed)
	}
	t.Logf("first 50 pages: %s", elapsed)
	for i, p := range pages50 {
		if p.PageNum != i+1 {
			t.Fatalf("page[%d].PageNum = %d, want %d", i, p.PageNum, i+1)
		}
		if !strings.Contains(p.Text, fmt.Sprintf("Page %d", i+1)) {
			t.Fatalf("page %d text missing marker: %q", i+1, p.Text)
		}
	}

	// 验收②：全本页级流式完成，页号连续，内存不随文件体积增长
	peakBefore := peakWorkingSetBytes()
	fullStart := time.Now()
	var emitted int
	res, err := ExtractPagesIncremental(context.Background(), path, PageExtractOptions{PageBatch: 50}, func(c PageChunk) error {
		emitted++
		if c.PageNum <= 0 {
			t.Errorf("emitted page without page number: %+v", c)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("ExtractPagesIncremental(full): %v", err)
	}
	if !res.Complete || emitted != pages || res.NextPage != pages+1 {
		t.Fatalf("full run: complete=%v emitted=%d next=%d, want %d/%d", res.Complete, emitted, res.NextPage, pages, pages+1)
	}
	t.Logf("full %d pages: %s", pages, time.Since(fullStart))
	assertPeakRSS(t, peakBefore)

	// 验收③：续跑游标（checkpoint）从指定页继续，不重复解析前文
	var resumed []int
	res2, err := ExtractPagesIncremental(context.Background(), path, PageExtractOptions{StartPage: 51}, func(c PageChunk) error {
		resumed = append(resumed, c.PageNum)
		return nil
	})
	if err != nil {
		t.Fatalf("ExtractPagesIncremental(resume): %v", err)
	}
	if len(resumed) != pages-50 || resumed[0] != 51 || !res2.Complete {
		t.Fatalf("resume from 51: first=%v count=%d complete=%v", resumed[:1], len(resumed), res2.Complete)
	}
}

// TestLargePPTXSkipsMedia 2GB PPTX：只解析 slide 正文，ppt/media 零解压（P0 §3.3/§4）。
func TestLargePPTXSkipsMedia(t *testing.T) {
	requireP0Large(t)

	dir := t.TempDir()
	path := filepath.Join(dir, "large.pptx")
	mediaBytes := envSizeMB("P0_LARGE_PPTX_MB", 2048) << 20
	size := buildLargePPTX(t, path, mediaBytes)
	if size < mediaBytes {
		t.Fatalf("fixture too small: %d < %d", size, mediaBytes)
	}
	t.Logf("fixture: %s (%d MB)", filepath.Base(path), size>>20)

	peakBefore := peakWorkingSetBytes()
	readBefore := processIOReadBytes()
	start := time.Now()
	text, err := ExtractDocumentText(path)
	elapsed := time.Since(start)
	readDelta := processIOReadBytes() - readBefore

	if err != nil {
		t.Fatalf("ExtractDocumentText(pptx): %v", err)
	}
	if !strings.Contains(text, "大文件验收正文") || !strings.Contains(text, "第二页：媒体零解压") {
		t.Fatalf("pptx text missing content: %q", text)
	}
	if elapsed > 2*time.Minute {
		t.Errorf("pptx extraction took %s, want <= 2m", elapsed)
	}
	t.Logf("pptx extract: %s, read %d MB during extraction", elapsed, readDelta>>20)
	// media 零解压：整包 2GB，若读过 ppt/media 则进程读字节数至少增长 mediaBytes
	if readBefore > 0 && readDelta > 64<<20 {
		t.Errorf("read %d bytes while extracting text from %d-byte package, want <= 64MB (media must be skipped)", readDelta, size)
	}
	if readBefore == 0 {
		t.Log("process IO counters unavailable on this platform, skip media-zero-decompress assertion")
	}
	assertPeakRSS(t, peakBefore)
}

// assertPeakRSS 断言进程峰值工作集不超过验收上限（非 Windows 平台采样为 0 时跳过）。
func assertPeakRSS(t *testing.T, baseline uint64) {
	t.Helper()
	peak := peakWorkingSetBytes()
	if peak == 0 {
		t.Log("peak RSS sampling unsupported on this platform, skip RSS assertion")
		return
	}
	t.Logf("peak RSS = %d MB (baseline %d MB)", peak>>20, baseline>>20)
	if peak > maxLargeFilePeakRSS {
		t.Errorf("peak RSS = %d MB (baseline %d MB), want < %d MB", peak>>20, baseline>>20, maxLargeFilePeakRSS>>20)
	}
}

// buildLargePDF 生成 pages 页带正文的最小 PDF，并附加 padBytes 的无引用大对象把体积撑到验收量级。
// 大对象不被 catalog 引用，页级解析永远不会读到它（模拟标书里的大图/附件）。
func buildLargePDF(t *testing.T, path string, pages int, padBytes int64) int64 {
	t.Helper()

	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create pdf: %v", err)
	}
	bw := bufio.NewWriterSize(f, 1<<20)

	var off int64
	write := func(s string) {
		n, err := bw.WriteString(s)
		if err != nil {
			t.Fatalf("write pdf: %v", err)
		}
		off += int64(n)
	}

	write("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")

	offsets := make([]int64, 0, pages*2+4) // 下标 = 对象号-1
	beginObj := func(num int) {
		offsets = append(offsets, off)
		write(fmt.Sprintf("%d 0 obj\n", num))
	}

	// 1 catalog / 2 pages / 3 font（标准 14 字体，无需内嵌）
	beginObj(1)
	write("<< /Type /Catalog /Pages 2 0 R >>\nendobj\n")

	kids := make([]string, 0, pages)
	for i := 1; i <= pages; i++ {
		kids = append(kids, fmt.Sprintf("%d 0 R", 2*i+2))
	}
	beginObj(2)
	write(fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>\nendobj\n", strings.Join(kids, " "), pages))

	beginObj(3)
	write("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>\nendobj\n")

	for i := 1; i <= pages; i++ {
		contentObj := 2*i + 3
		beginObj(2*i + 2)
		write(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents %d 0 R "+
			"/Resources << /Font << /F1 3 0 R >> >> >>\nendobj\n", contentObj))

		text := fmt.Sprintf("BT /F1 12 Tf 72 720 Td (Page %d large file acceptance text) Tj ET\n", i)
		beginObj(contentObj)
		write(fmt.Sprintf("<< /Length %d >>\nstream\n", len(text)))
		write(text)
		write("endstream\nendobj\n")
	}

	// 无引用大对象：占据文件体积但任何页面都不引用
	beginObj(4 + 2*pages)
	write(fmt.Sprintf("<< /Type /EmbeddedFile /Length %d >>\nstream\n", padBytes))
	zero := make([]byte, 1<<20)
	for padBytes > 0 {
		chunk := int64(len(zero))
		if chunk > padBytes {
			chunk = padBytes
		}
		n, err := bw.Write(zero[:chunk])
		if err != nil {
			t.Fatalf("write pad: %v", err)
		}
		off += int64(n)
		padBytes -= int64(n)
	}
	write("\nendstream\nendobj\n")

	xrefOff := off
	total := 4 + 2*pages + 1
	write(fmt.Sprintf("xref\n0 %d\n", total))
	write("0000000000 65535 f \n")
	for _, o := range offsets {
		write(fmt.Sprintf("%010d 00000 n \n", o))
	}
	write(fmt.Sprintf("trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", total, xrefOff))

	if err := bw.Flush(); err != nil {
		t.Fatalf("flush pdf: %v", err)
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		t.Fatalf("stat pdf: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close pdf: %v", err)
	}
	return info.Size()
}

// buildLargePPTX 生成含 slide 正文 + mediaBytes 体积 ppt/media 的 PPTX（media 以 Store 写入，不解压即可验证）。
func buildLargePPTX(t *testing.T, path string, mediaBytes int64) int64 {
	t.Helper()

	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create pptx: %v", err)
	}
	zw := zip.NewWriter(f)

	writeEntry := func(name, content string) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	writeEntry("ppt/slides/slide1.xml", `<p:sld xmlns:p="p" xmlns:a="a">
  <a:p><a:r><a:t>大文件验收正文</a:t></a:r></a:p>
</p:sld>`)
	writeEntry("ppt/slides/slide2.xml", `<p:sld xmlns:p="p" xmlns:a="a">
  <a:p><a:r><a:t>第二页：媒体零解压</a:t></a:r></a:p>
</p:sld>`)

	// 媒体以大文件存储（Store 不压缩）：读它必然触发同量级 IO/解压
	w, err := zw.CreateHeader(&zip.FileHeader{Name: "ppt/media/big.bin", Method: zip.Store})
	if err != nil {
		t.Fatalf("create media entry: %v", err)
	}
	zero := make([]byte, 1<<20)
	for mediaBytes > 0 {
		chunk := int64(len(zero))
		if chunk > mediaBytes {
			chunk = mediaBytes
		}
		if _, err := w.Write(zero[:chunk]); err != nil {
			t.Fatalf("write media: %v", err)
		}
		mediaBytes -= chunk
	}

	if err := zw.Close(); err != nil {
		t.Fatalf("close pptx zip: %v", err)
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		t.Fatalf("stat pptx: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close pptx: %v", err)
	}
	return info.Size()
}
