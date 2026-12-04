package extract

// 老二进制办公文档（.doc/.xls/.ppt/.rtf）正文提取测试。
// CFB 夹具由 buildTestCFB 现场构造：小于 4096 字节的流走 mini stream，
// 大流走常规扇区链，覆盖两条读取路径。

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"golang.org/x/text/encoding/simplifiedchinese"
)

// testCFBStream CFB 内一条流
type testCFBStream struct {
	name string
	data []byte
}

// buildTestCFB 构造最小可读的 CFB（OLE 复合文档）文件内容。
// 小流（< 4096B）写入 mini stream + miniFAT，大流写入常规扇区链。
func buildTestCFB(t *testing.T, streams []testCFBStream) []byte {
	t.Helper()
	const sectorSize = 512
	const miniSectorSize = 64
	const miniCutoff = 4096

	type place struct {
		start uint32
		size  uint64
		mini  bool
	}
	places := make([]place, len(streams))

	var miniStream []byte
	var miniFAT []uint32
	for i, s := range streams {
		if len(s.data) == 0 {
			continue
		}
		if len(s.data) >= miniCutoff {
			continue
		}
		n := (len(s.data) + miniSectorSize - 1) / miniSectorSize
		start := uint32(len(miniFAT))
		for k := 0; k < n; k++ {
			if k == n-1 {
				miniFAT = append(miniFAT, 0xFFFFFFFE)
			} else {
				miniFAT = append(miniFAT, start+uint32(k)+1)
			}
		}
		miniStream = append(miniStream, s.data...)
		for len(miniStream)%miniSectorSize != 0 {
			miniStream = append(miniStream, 0)
		}
		places[i] = place{start: start, size: uint64(len(s.data)), mini: true}
	}

	var sectors [][]byte
	appendSectors := func(data []byte) uint32 {
		start := uint32(len(sectors))
		for off := 0; off < len(data); off += sectorSize {
			buf := make([]byte, sectorSize)
			end := off + sectorSize
			if end > len(data) {
				copy(buf, data[off:])
			} else {
				copy(buf, data[off:end])
			}
			sectors = append(sectors, buf)
		}
		return start
	}

	for i, s := range streams {
		if len(s.data) == 0 || places[i].mini {
			continue
		}
		places[i] = place{start: appendSectors(s.data), size: uint64(len(s.data))}
	}
	var miniStreamStart uint32
	if len(miniStream) > 0 {
		miniStreamStart = appendSectors(miniStream)
	}
	var miniFATStart uint32
	miniFATSectors := 0
	if len(miniFAT) > 0 {
		buf := make([]byte, len(miniFAT)*4)
		for i, v := range miniFAT {
			binary.LittleEndian.PutUint32(buf[i*4:], v)
		}
		miniFATStart = appendSectors(buf)
		miniFATSectors = (len(buf) + sectorSize - 1) / sectorSize
	}

	dirBytes := (1 + len(streams)) * cfbDirEntrySize
	dirStart := uint32(len(sectors))
	dirSectors := (dirBytes + sectorSize - 1) / sectorSize
	for k := 0; k < dirSectors; k++ {
		sectors = append(sectors, make([]byte, sectorSize))
	}

	numFAT := 1
	for {
		total := len(sectors) + numFAT
		need := (total + sectorSize/4 - 1) / (sectorSize / 4)
		if need == numFAT {
			break
		}
		numFAT = need
	}
	fatStart := uint32(len(sectors))
	for k := 0; k < numFAT; k++ {
		sectors = append(sectors, nil)
	}

	fat := make([]uint32, numFAT*(sectorSize/4))
	for i := range fat {
		fat[i] = 0xFFFFFFFF
	}
	link := func(start uint32, count int) {
		for k := 0; k < count; k++ {
			if k == count-1 {
				fat[int(start)+k] = 0xFFFFFFFE
			} else {
				fat[int(start)+k] = start + uint32(k) + 1
			}
		}
	}
	for i, s := range streams {
		if len(s.data) == 0 || places[i].mini {
			continue
		}
		link(places[i].start, (len(s.data)+sectorSize-1)/sectorSize)
	}
	if len(miniStream) > 0 {
		link(miniStreamStart, (len(miniStream)+sectorSize-1)/sectorSize)
	}
	if miniFATSectors > 0 {
		link(miniFATStart, miniFATSectors)
	}
	link(dirStart, dirSectors)
	for k := 0; k < numFAT; k++ {
		fat[int(fatStart)+k] = 0xFFFFFFFD
	}
	for k := 0; k < numFAT; k++ {
		buf := make([]byte, sectorSize)
		for j := 0; j < sectorSize/4; j++ {
			binary.LittleEndian.PutUint32(buf[j*4:], fat[k*(sectorSize/4)+j])
		}
		sectors[int(fatStart)+k] = buf
	}

	// 目录项
	dirBuf := make([]byte, dirSectors*sectorSize)
	writeEntry := func(idx int, name string, typ byte, start uint32, size uint64) {
		e := dirBuf[idx*cfbDirEntrySize:]
		u := utf16.Encode([]rune(name))
		if len(u) > 31 {
			u = u[:31]
		}
		for i, v := range u {
			binary.LittleEndian.PutUint16(e[i*2:], v)
		}
		binary.LittleEndian.PutUint16(e[64:], uint16((len(u)+1)*2))
		e[66] = typ
		e[67] = 1
		binary.LittleEndian.PutUint32(e[68:], 0xFFFFFFFF)
		binary.LittleEndian.PutUint32(e[72:], 0xFFFFFFFF)
		binary.LittleEndian.PutUint32(e[76:], 0xFFFFFFFF)
		binary.LittleEndian.PutUint32(e[116:], start)
		binary.LittleEndian.PutUint64(e[120:], size)
	}
	writeEntry(0, "Root Entry", 5, miniStreamStart, uint64(len(miniStream)))
	for i, s := range streams {
		writeEntry(i+1, s.name, 2, places[i].start, places[i].size)
	}
	for k := 0; k < dirSectors; k++ {
		copy(sectors[int(dirStart)+k], dirBuf[k*sectorSize:])
	}

	// 头部
	hdr := make([]byte, cfbHeaderSize)
	copy(hdr[0:8], cfbSignature[:])
	binary.LittleEndian.PutUint16(hdr[24:], 0x003E)
	binary.LittleEndian.PutUint16(hdr[26:], 0x0003)
	binary.LittleEndian.PutUint16(hdr[28:], 0xFFFE)
	binary.LittleEndian.PutUint16(hdr[30:], 9)
	binary.LittleEndian.PutUint16(hdr[32:], 6)
	binary.LittleEndian.PutUint32(hdr[44:], uint32(numFAT))
	binary.LittleEndian.PutUint32(hdr[48:], dirStart)
	binary.LittleEndian.PutUint32(hdr[56:], miniCutoff)
	if miniFATSectors > 0 {
		binary.LittleEndian.PutUint32(hdr[60:], miniFATStart)
		binary.LittleEndian.PutUint32(hdr[64:], uint32(miniFATSectors))
	} else {
		binary.LittleEndian.PutUint32(hdr[60:], 0xFFFFFFFE)
	}
	binary.LittleEndian.PutUint32(hdr[68:], 0xFFFFFFFE)
	binary.LittleEndian.PutUint32(hdr[72:], 0)
	for i := 0; i < 109; i++ {
		v := uint32(0xFFFFFFFF)
		if i < numFAT {
			v = fatStart + uint32(i)
		}
		binary.LittleEndian.PutUint32(hdr[76+i*4:], v)
	}

	out := append(make([]byte, 0, len(hdr)+len(sectors)*sectorSize), hdr...)
	for _, s := range sectors {
		out = append(out, s...)
	}
	return out
}

// writeTestCFBFile 构造 CFB 并落盘。
func writeTestCFBFile(t *testing.T, dir, name string, streams []testCFBStream) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, buildTestCFB(t, streams), 0644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}

// gbkBytes 把字符串按 GBK 编码（老文档的 8-bit 正文）。
func gbkBytes(t *testing.T, s string) []byte {
	t.Helper()
	out, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(s))
	if err != nil {
		t.Fatalf("encode gbk: %v", err)
	}
	return out
}

// buildTestDoc 构造带 FIB + Clx/piece table 的 WordDocument 流。
// 两个 piece：ASCII 段按压缩（8-bit）存储，中文段按 UTF-16LE 存储，
// 与真实 .doc 一致——压缩片段的 CP 数等于字节数，CJK 必须走双字节片段。
func buildTestDoc(t *testing.T, encrypted bool) []testCFBStream {
	t.Helper()
	asciiPart := "Hello world\r"
	widePart := "中文正文\rSecond"
	off1, off2 := 0x300, 0x500

	wd := make([]byte, off2+len(widePart)*2+64)
	binary.LittleEndian.PutUint16(wd[0:], 0xA5EC)
	var flags uint16
	if encrypted {
		flags |= 0x0100
	}
	binary.LittleEndian.PutUint16(wd[0x0A:], flags)
	binary.LittleEndian.PutUint32(wd[0x18:], uint32(off1))
	copy(wd[off1:], []byte(asciiPart))
	wide := utf16.Encode([]rune(widePart))
	for i, v := range wide {
		binary.LittleEndian.PutUint16(wd[off2+i*2:], v)
	}

	cp1 := uint32(len(asciiPart)) // 压缩片段：CP = 字节数
	cp2 := uint32(len(wide))
	binary.LittleEndian.PutUint32(wd[0x4C:], cp1+cp2)

	plc := make([]byte, 0, 28)
	cps := make([]byte, 12)
	binary.LittleEndian.PutUint32(cps[4:], cp1)
	binary.LittleEndian.PutUint32(cps[8:], cp1+cp2)
	plc = append(plc, cps...)
	pcd1 := make([]byte, 8)
	binary.LittleEndian.PutUint32(pcd1[2:], uint32(off1)<<1|0x40000000) // fCompressed + fc/2
	pcd2 := make([]byte, 8)
	binary.LittleEndian.PutUint32(pcd2[2:], uint32(off2))
	plc = append(plc, pcd1...)
	plc = append(plc, pcd2...)

	clx := make([]byte, 5+len(plc))
	clx[0] = 0x02
	binary.LittleEndian.PutUint32(clx[1:5], uint32(len(plc)))
	copy(clx[5:], plc)
	binary.LittleEndian.PutUint32(wd[0x1A2:], 0)
	binary.LittleEndian.PutUint32(wd[0x1A6:], uint32(len(clx)))

	return []testCFBStream{
		{name: "WordDocument", data: wd},
		{name: "0Table", data: clx},
	}
}

// TestCFBStreamRegularChain 验证常规扇区链读取（> 4096B 流）。
func TestCFBStreamRegularChain(t *testing.T) {
	payload := make([]byte, 9000)
	for i := range payload {
		payload[i] = byte(i % 251)
	}
	data := buildTestCFB(t, []testCFBStream{{name: "Big", data: payload}})
	c, err := openCFB(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("openCFB: %v", err)
	}
	got, err := c.stream("Big")
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("regular chain mismatch: got %d bytes, want %d", len(got), len(payload))
	}
}

// TestCFBStreamMiniChain 验证 mini stream 读取（< 4096B 流）。
func TestCFBStreamMiniChain(t *testing.T) {
	payload := []byte("mini stream payload 中文")
	data := buildTestCFB(t, []testCFBStream{{name: "Small", data: payload}})
	c, err := openCFB(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("openCFB: %v", err)
	}
	got, err := c.stream("small") // 大小写不敏感
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("mini chain mismatch: got %q, want %q", got, payload)
	}
}

// TestExtractDocBinary 验证 .doc 的 FIB + piece table 正文提取（压缩段 + UTF-16 段）。
func TestExtractDocBinary(t *testing.T) {
	dir := t.TempDir()
	path := writeTestCFBFile(t, dir, "old.doc", buildTestDoc(t, false))

	content, err := extractDocText(path)
	if err != nil {
		t.Fatalf("extractDocText(doc): %v", err)
	}
	want := "Hello world\n中文正文\nSecond"
	if content != want {
		t.Fatalf("doc content = %q, want %q", content, want)
	}
	if got := ExtractStatusFromError(nil); got != ExtractStatusOK {
		t.Errorf("status = %s, want ok", got)
	}
}

// TestExtractDocBinaryEncrypted 验证加密位（fEncrypted）返回 ErrDocEncrypted。
func TestExtractDocBinaryEncrypted(t *testing.T) {
	dir := t.TempDir()
	path := writeTestCFBFile(t, dir, "locked.doc", buildTestDoc(t, true))

	_, err := extractDocText(path)
	if !errors.Is(err, ErrDocEncrypted) {
		t.Fatalf("want ErrDocEncrypted, got %v", err)
	}
	if got := ExtractStatusFromError(err); got != ExtractStatusEncrypted {
		t.Errorf("status = %s, want encrypted", got)
	}
}

// TestExtractOleAutoDispatch 验证 zip/OLE 自动分派：OLE 容器内的 WordDocument
// 按 .doc 解析，而不是直接退化为仅文件名索引。
func TestExtractOleAutoDispatch(t *testing.T) {
	dir := t.TempDir()
	path := writeTestCFBFile(t, dir, "legacy.wps", buildTestDoc(t, false))

	content, err := extractDocText(path)
	if err != nil {
		t.Fatalf("extractDocText(wps ole): %v", err)
	}
	if !strings.Contains(content, "中文正文") {
		t.Fatalf("wps ole content mismatch: %q", content)
	}
}

// biffRecord 构造 BIFF 记录（type + len + payload）。
func biffRecord(typ uint16, payload []byte) []byte {
	out := make([]byte, 4+len(payload))
	binary.LittleEndian.PutUint16(out[0:2], typ)
	binary.LittleEndian.PutUint16(out[2:4], uint16(len(payload)))
	copy(out[4:], payload)
	return out
}

// u16 小端写两字节
func u16(v uint16) []byte {
	b := make([]byte, 2)
	binary.LittleEndian.PutUint16(b, v)
	return b
}

// u32 小端写四字节
func u32(v uint32) []byte {
	b := make([]byte, 4)
	binary.LittleEndian.PutUint32(b, v)
	return b
}

// buildTestXls 构造 BIFF8 Workbook 流：两列文本 + 两列数值。
func buildTestXls(t *testing.T) []testCFBStream {
	t.Helper()
	var buf bytes.Buffer

	bof := make([]byte, 16)
	binary.LittleEndian.PutUint16(bof[0:], 0x0600) // BIFF8
	buf.Write(biffRecord(biffBOF, bof))

	// SST：2 条唯一字符串，Alpha 单字节 / Beta 双字节
	sst := append([]byte{}, u32(2)...)
	sst = append(sst, u32(2)...)
	sst = append(sst, u16(5)...)
	sst = append(sst, 0x00)
	sst = append(sst, []byte("Alpha")...)
	sst = append(sst, u16(4)...)
	sst = append(sst, 0x01)
	for _, r := range "Beta" {
		sst = append(sst, u16(uint16(r))...)
	}
	buf.Write(biffRecord(biffSST, sst))

	// LABELSST: row 0 / col 0 → 共享串 0
	buf.Write(biffRecord(biffLABELSST, append(append(append(u16(0), u16(0)...), u16(0)...), u32(0)...)))
	// LABELSST: row 0 / col 1 → 共享串 1
	buf.Write(biffRecord(biffLABELSST, append(append(append(u16(0), u16(1)...), u16(0)...), u32(1)...)))

	// NUMBER: row 1 / col 0 = 42（row/col/xf 6 字节 + float64 8 字节）
	num := append(append(append(u16(1), u16(0)...), u16(0)...), u32(0)...)
	num = append(num, u32(0x40450000)...)
	buf.Write(biffRecord(biffNUMBER, num))

	// RK: row 1 / col 1 = 整数 7（bit1 置位）
	buf.Write(biffRecord(biffRK, append(append(append(u16(1), u16(1)...), u16(0)...), u32(7<<2|0x02)...)))

	return []testCFBStream{{name: "Workbook", data: buf.Bytes()}}
}

// TestExtractXlsBinary 验证 BIFF8 的 SST/LABELSST/NUMBER/RK 提取与行列排版。
func TestExtractXlsBinary(t *testing.T) {
	dir := t.TempDir()
	path := writeTestCFBFile(t, dir, "old.xls", buildTestXls(t))

	content, err := extractDocText(path)
	if err != nil {
		t.Fatalf("extractDocText(xls): %v", err)
	}
	want := "Alpha\tBeta\n42\t7"
	if content != want {
		t.Fatalf("xls content = %q, want %q", content, want)
	}
}

// buildTestPpt 构造 PPT 记录树：容器内一个 TextCharsAtom + 一个 TextBytesAtom。
func buildTestPpt(t *testing.T) []testCFBStream {
	t.Helper()
	chars := make([]byte, 0, 32)
	for _, r := range "Hello Slide" {
		chars = append(chars, u16(uint16(r))...)
	}
	charsRec := make([]byte, 8+len(chars))
	binary.LittleEndian.PutUint16(charsRec[0:], 0)
	binary.LittleEndian.PutUint16(charsRec[2:], pptTextCharsAtom)
	binary.LittleEndian.PutUint32(charsRec[4:], uint32(len(chars)))
	copy(charsRec[8:], chars)

	bytesPayload := gbkBytes(t, "第二页")
	bytesRec := make([]byte, 8+len(bytesPayload))
	binary.LittleEndian.PutUint16(bytesRec[0:], 0)
	binary.LittleEndian.PutUint16(bytesRec[2:], pptTextBytesAtom)
	binary.LittleEndian.PutUint32(bytesRec[4:], uint32(len(bytesPayload)))
	copy(bytesRec[8:], bytesPayload)

	body := append(append([]byte{}, charsRec...), bytesRec...)
	container := make([]byte, 8+len(body))
	binary.LittleEndian.PutUint16(container[0:], 0x000F) // ver=0xF 容器
	binary.LittleEndian.PutUint16(container[2:], 0x03E8)
	binary.LittleEndian.PutUint32(container[4:], uint32(len(body)))
	copy(container[8:], body)

	return []testCFBStream{{name: "PowerPoint Document", data: container}}
}

// TestExtractPptBinary 验证 PPT 记录树中的文本原子提取（UTF-16 与 8-bit 双编码）。
func TestExtractPptBinary(t *testing.T) {
	dir := t.TempDir()
	path := writeTestCFBFile(t, dir, "old.ppt", buildTestPpt(t))

	content, err := extractDocText(path)
	if err != nil {
		t.Fatalf("extractDocText(ppt): %v", err)
	}
	want := "Hello Slide\n第二页"
	if content != want {
		t.Fatalf("ppt content = %q, want %q", content, want)
	}
}

// TestExtractRtfText 验证 RTF 控制字解析：跳过字体表/域指令，保留 \par/\tab/\uN/域结果。
func TestExtractRtfText(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "old.rtf")
	rtf := `{\rtf1\ansi{\fonttbl{\f0\fnil Arial;}}First\par Second\tab Third \u20013?\u25991?\par` +
		`{\*\fldinst HYPERLINK "http://example.com"}{\fldrslt Link}}`
	if err := os.WriteFile(path, []byte(rtf), 0644); err != nil {
		t.Fatalf("write rtf: %v", err)
	}

	content, err := extractDocText(path)
	if err != nil {
		t.Fatalf("extractDocText(rtf): %v", err)
	}
	for _, want := range []string{"First\n", "Second\t", "中文", "Link"} {
		if !strings.Contains(content, want) {
			t.Errorf("rtf content missing %q: %q", want, content)
		}
	}
	for _, notWant := range []string{"Arial", "HYPERLINK", "fonttbl"} {
		if strings.Contains(content, notWant) {
			t.Errorf("rtf content should skip %q: %q", notWant, content)
		}
	}
}

// TestExtractRtfNoText 验证无正文 RTF 返回 ErrDocNoText（仅文件名索引）。
func TestExtractRtfNoText(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "empty.rtf")
	rtf := `{\rtf1\ansi{\fonttbl{\f0\fnil Arial;}}{\colortbl;}}`
	if err := os.WriteFile(path, []byte(rtf), 0644); err != nil {
		t.Fatalf("write rtf: %v", err)
	}
	_, err := extractDocText(path)
	if !errors.Is(err, ErrDocNoText) {
		t.Fatalf("want ErrDocNoText, got %v", err)
	}
}

// TestIsOfficeDocExtLegacy 验证老格式扩展名纳入正文提取范围。
func TestIsOfficeDocExtLegacy(t *testing.T) {
	for _, ext := range []string{".doc", ".xls", ".ppt", ".rtf"} {
		if !IsOfficeDocExt(ext) {
			t.Errorf("%s should be office doc ext", ext)
		}
	}
}
