package extract

// .xls（Excel 97-2003，BIFF8）正文提取：CFB → Workbook 流 → 记录流。
// 关注文本类单元格（SST/LABELSST/LABEL/RSTRING）、数值（NUMBER/RK/MULRK/FORMULA）；
// 一行输出一行（制表符分隔单元格），保留表格语义便于分段检索。

import (
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
)

// BIFF 记录类型
const (
	biffBOF      = 0x0809
	biffSST      = 0x00FC
	biffCONTINUE = 0x003C
	biffLABELSST = 0x00FD
	biffLABEL    = 0x0204
	biffRSTRING  = 0x00D6
	biffNUMBER   = 0x0203
	biffRK       = 0x027E
	biffMULRK    = 0x00BD
	biffFORMULA  = 0x0006
	biffSTRING   = 0x0207
	biffBOOLERR  = 0x0205
)

// extractXlsBinary 提取 .xls 全部工作表文本。
func extractXlsBinary(path string) (string, error) {
	if err := checkOfficeRawSize(path); err != nil {
		return "", err
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	c, err := openCFB(f, st.Size())
	if err != nil {
		return "", fmt.Errorf("xls container: %w", err)
	}
	name := "Workbook"
	if !c.hasStream(name) {
		name = "Book"
	}
	data, err := c.stream(name)
	if err != nil {
		return "", fmt.Errorf("xls: %w", err)
	}
	if len(data) < 4 {
		return "", ErrDocNoText
	}
	if binary.LittleEndian.Uint16(data[0:2]) == biffBOF {
		ver := binary.LittleEndian.Uint16(data[4:6])
		if ver != 0x0600 {
			return "", fmt.Errorf("xls: unsupported BIFF version 0x%04X", ver)
		}
	}

	it := &biffIter{data: data}
	var shared []string
	pendingString := false
	lim := &textLimiter{}
	lastRow := -1

	for {
		typ, payload, ok := it.next()
		if !ok || lim.full() {
			break
		}
		switch typ {
		case biffSST:
			shared = parseSST(it, payload)
		case biffCONTINUE:
			// SST 之外的 CONTINUE 无意义，忽略
		case biffLABELSST:
			if len(payload) < 10 {
				continue
			}
			idx := binary.LittleEndian.Uint32(payload[6:10])
			if int(idx) < len(shared) {
				lastRow = emitXlsCell(lim, payload, lastRow, shared[idx])
			}
		case biffLABEL, biffRSTRING:
			if len(payload) < 9 {
				continue
			}
			lastRow = emitXlsCell(lim, payload, lastRow, decodeBiffString(payload[6:]))
		case biffNUMBER:
			if len(payload) < 14 {
				continue
			}
			v := math.Float64frombits(binary.LittleEndian.Uint64(payload[6:14]))
			lastRow = emitXlsCell(lim, payload, lastRow, formatExcelNumber(v))
		case biffRK:
			if len(payload) < 10 {
				continue
			}
			rk := binary.LittleEndian.Uint32(payload[6:10])
			lastRow = emitXlsCell(lim, payload, lastRow, formatExcelNumber(decodeRK(rk)))
		case biffMULRK:
			if len(payload) < 12 {
				continue
			}
			n := (len(payload) - 6) / 6
			row := int(binary.LittleEndian.Uint16(payload[0:2]))
			sameRow := row == lastRow
			if !sameRow && lastRow >= 0 {
				lim.write("\n")
			}
			lastRow = row
			for k := 0; k < n; k++ {
				rk := binary.LittleEndian.Uint32(payload[4+k*6+2 : 4+k*6+6])
				if k > 0 || sameRow {
					lim.write("\t")
				}
				lim.write(formatExcelNumber(decodeRK(rk)))
			}
		case biffFORMULA:
			if len(payload) < 14 {
				continue
			}
			if payload[12] == 0xFF && payload[13] == 0xFF {
				pendingString = true
				continue
			}
			v := math.Float64frombits(binary.LittleEndian.Uint64(payload[6:14]))
			lastRow = emitXlsCell(lim, payload, lastRow, formatExcelNumber(v))
		case biffSTRING:
			if pendingString {
				pendingString = false
				lastRow = emitXlsCell(lim, payload, lastRow, decodeBiffString(payload))
			}
		case biffBOOLERR:
			if len(payload) < 8 {
				continue
			}
			if payload[7] == 0 {
				val := "FALSE"
				if payload[6] != 0 {
					val = "TRUE"
				}
				lastRow = emitXlsCell(lim, payload, lastRow, val)
			}
		}
	}

	text := strings.TrimSpace(lim.buf.String())
	if text == "" {
		return "", ErrDocNoText
	}
	return text, nil
}

// emitXlsCell 输出单元格文本：同一行以制表符分隔，换行以换行符分隔。
// 分隔符前置（而非后置）避免行尾残留制表符。
func emitXlsCell(lim *textLimiter, payload []byte, lastRow int, value string) int {
	value = strings.TrimSpace(strings.ReplaceAll(value, "\x00", ""))
	if value == "" {
		return lastRow
	}
	if len(payload) < 2 {
		return lastRow
	}
	row := int(binary.LittleEndian.Uint16(payload[0:2]))
	if row == lastRow {
		lim.write("\t")
	} else if lastRow >= 0 {
		lim.write("\n")
	}
	lim.write(value)
	return row
}

// biffIter BIFF 记录迭代器
type biffIter struct {
	data []byte
	pos  int
}

func (it *biffIter) next() (uint16, []byte, bool) {
	if it.pos+4 > len(it.data) {
		return 0, nil, false
	}
	typ := binary.LittleEndian.Uint16(it.data[it.pos : it.pos+2])
	n := int(binary.LittleEndian.Uint16(it.data[it.pos+2 : it.pos+4]))
	start := it.pos + 4
	if n < 0 || start+n > len(it.data) {
		return 0, nil, false
	}
	it.pos = start + n
	return typ, it.data[start : start+n], true
}

// parseSST 解析共享字符串表；字符串可跨 CONTINUE 记录，跨段后需重读单/双字节标志。
func parseSST(it *biffIter, payload []byte) []string {
	if len(payload) < 8 {
		return nil
	}
	unique := int(binary.LittleEndian.Uint32(payload[4:8]))
	if unique <= 0 || unique > 1<<22 {
		return nil
	}
	cur := &sstCursor{it: it, buf: payload, pos: 8}
	out := make([]string, 0, unique)
	for len(out) < unique {
		cch, ok := cur.u16()
		if !ok {
			break
		}
		gb, ok := cur.byte()
		if !ok {
			break
		}
		// fRichSt：2 字节富文本 run 数；fExtSt：4 字节扩展数据长度
		cRun := 0
		if gb&0x08 != 0 {
			v, ok := cur.u16()
			if !ok {
				break
			}
			cRun = int(v)
		}
		var cbExt uint32
		if gb&0x04 != 0 { // fExtSt
			v, ok := cur.u32()
			if !ok {
				break
			}
			cbExt = v
		}
		var sb strings.Builder
		if !cur.readChars(int(cch), gb&0x01 != 0, &sb) {
			break
		}
		if cRun > 0 && !cur.skip(cRun*4) {
			break
		}
		if cbExt > 0 && !cur.skip(int(cbExt)) {
			break
		}
		out = append(out, sb.String())
	}
	return out
}

// sstCursor SST 跨记录读取游标
type sstCursor struct {
	it  *biffIter
	buf []byte
	pos int
}

func (c *sstCursor) nextSegment() bool {
	for {
		typ, payload, ok := c.it.next()
		if !ok {
			return false
		}
		if typ != biffCONTINUE {
			// 非 CONTINUE 记录：回退一步不可行（迭代器无回退），直接结束
			return false
		}
		c.buf = payload
		c.pos = 0
		return true
	}
}

func (c *sstCursor) byte() (byte, bool) {
	if c.pos >= len(c.buf) && !c.nextSegment() {
		return 0, false
	}
	if c.pos >= len(c.buf) {
		return 0, false
	}
	v := c.buf[c.pos]
	c.pos++
	return v, true
}

func (c *sstCursor) u16() (uint16, bool) {
	lo, ok := c.byte()
	if !ok {
		return 0, false
	}
	hi, ok := c.byte()
	if !ok {
		return 0, false
	}
	return uint16(lo) | uint16(hi)<<8, true
}

func (c *sstCursor) u32() (uint32, bool) {
	lo, ok := c.u16()
	if !ok {
		return 0, false
	}
	hi, ok := c.u16()
	if !ok {
		return 0, false
	}
	return uint32(lo) | uint32(hi)<<16, true
}

// skip 跳过 n 字节（可跨 CONTINUE）
func (c *sstCursor) skip(n int) bool {
	for n > 0 {
		if c.pos >= len(c.buf) && !c.nextSegment() {
			return false
		}
		avail := len(c.buf) - c.pos
		step := n
		if step > avail {
			step = avail
		}
		c.pos += step
		n -= step
	}
	return true
}

// readChars 读取 cch 个字符；跨段后按新段的单/双字节标志继续。
func (c *sstCursor) readChars(cch int, highByte bool, sb *strings.Builder) bool {
	for cch > 0 {
		if c.pos >= len(c.buf) {
			if !c.nextSegment() {
				return false
			}
			gb, ok := c.byte()
			if !ok {
				return false
			}
			highByte = gb&0x01 != 0
			continue
		}
		avail := len(c.buf) - c.pos
		if highByte {
			n := avail / 2
			if n == 0 {
				c.pos = len(c.buf)
				continue
			}
			if n > cch {
				n = cch
			}
			sb.WriteString(decodeUTF16LE(c.buf[c.pos : c.pos+n*2]))
			c.pos += n * 2
			cch -= n
		} else {
			n := avail
			if n > cch {
				n = cch
			}
			sb.WriteString(decodeGBK(c.buf[c.pos : c.pos+n]))
			c.pos += n
			cch -= n
		}
	}
	return true
}

// decodeBiffString 解析 BIFF8 Unicode 字符串（2 字节长度 + 1 字节标志 + 字符）。
func decodeBiffString(b []byte) string {
	if len(b) < 3 {
		return ""
	}
	cch := int(binary.LittleEndian.Uint16(b[0:2]))
	gb := b[2]
	pos := 3
	if gb&0x08 != 0 {
		if pos+2 > len(b) {
			return ""
		}
		pos += 2
	}
	if gb&0x04 != 0 {
		if pos+4 > len(b) {
			return ""
		}
		pos += 4
	}
	if gb&0x01 != 0 {
		if pos+cch*2 > len(b) {
			cch = (len(b) - pos) / 2
		}
		return decodeUTF16LE(b[pos : pos+cch*2])
	}
	if pos+cch > len(b) {
		cch = len(b) - pos
	}
	return decodeGBK(b[pos : pos+cch])
}

// decodeRK 解码 RK 数值（低 2 位为标志）。
func decodeRK(rk uint32) float64 {
	var v float64
	if rk&0x02 != 0 {
		v = float64(int32(rk) >> 2)
	} else {
		v = math.Float64frombits(uint64(rk&0xFFFFFFFC) << 32)
	}
	if rk&0x01 != 0 {
		v /= 100
	}
	return v
}

// formatExcelNumber 数值格式化（避免科学计数法噪音）。
func formatExcelNumber(v float64) string {
	if v == math.Trunc(v) && math.Abs(v) < 1e15 {
		return strconv.FormatInt(int64(v), 10)
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}
