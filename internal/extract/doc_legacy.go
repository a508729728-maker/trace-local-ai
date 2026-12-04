package extract

// .doc（Word 97-2003）正文提取：CFB 容器 → WordDocument 流 FIB → Clx/piece table。
// 文本按 piece 拼接：fCompressed 片段按 8-bit 解码，其余按 UTF-16LE；只取主文档
// （ccpText 范围），脚注/页眉/批注不进入索引，避免噪音稀释主题。

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// docPiece 一个文本片段（CP 区间 + 文件偏移 + 编码）
type docPiece struct {
	cpStart    uint32
	cpEnd      uint32
	fc         uint32
	compressed bool
}

// extractDocBinary 提取 .doc 正文。
func extractDocBinary(path string) (string, error) {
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
		return "", fmt.Errorf("doc container: %w", err)
	}
	wd, err := c.stream("WordDocument")
	if err != nil {
		return "", fmt.Errorf("doc: %w", err)
	}
	if len(wd) < 0x200 {
		return "", fmt.Errorf("doc: WordDocument stream too short (%d)", len(wd))
	}

	wIdent := binary.LittleEndian.Uint16(wd[0:2])
	if wIdent != 0xA5EC && wIdent != 0xA5DC {
		return "", fmt.Errorf("doc: bad FIB magic 0x%04X", wIdent)
	}
	flags := binary.LittleEndian.Uint16(wd[0x0A:0x0C])
	if flags&0x0100 != 0 {
		return "", fmt.Errorf("%w: %s", ErrDocEncrypted, filepath.Base(path))
	}
	fcMin := binary.LittleEndian.Uint32(wd[0x18:0x1C])
	ccpText := binary.LittleEndian.Uint32(wd[0x4C:0x50])
	fcClx := binary.LittleEndian.Uint32(wd[0x01A2:0x01A6])
	lcbClx := binary.LittleEndian.Uint32(wd[0x01A6:0x01AA])

	var pieces []docPiece
	if lcbClx > 0 {
		tableName := "0Table"
		if flags&0x0200 != 0 {
			tableName = "1Table"
		}
		if tbl, terr := c.stream(tableName); terr == nil {
			pieces, _ = parseDocPieces(tbl, fcClx, lcbClx)
		}
	}

	lim := &textLimiter{}
	if len(pieces) > 0 {
		for _, p := range pieces {
			start, end := p.cpStart, p.cpEnd
			if ccpText > 0 {
				if start >= ccpText {
					break
				}
				if end > ccpText {
					end = ccpText
				}
			}
			if end <= start || lim.full() {
				continue
			}
			n := int(end - start)
			if p.compressed {
				off := int(p.fc)
				if off < 0 || off+n > len(wd) {
					continue
				}
				lim.write(cleanWordText(decodeGBK(wd[off : off+n])))
			} else {
				off := int(p.fc)
				if off < 0 || off+n*2 > len(wd) {
					continue
				}
				lim.write(cleanWordText(decodeUTF16LE(wd[off : off+n*2])))
			}
		}
	} else {
		// 无 piece table（早期简单文档）：按 fcMin 起 ccpText 个字符读取
		if ccpText == 0 || fcMin == 0 || fcMin >= uint32(len(wd)) {
			return "", ErrDocNoText
		}
		n := int(ccpText)
		if int(fcMin)+n*2 <= len(wd) {
			lim.write(cleanWordText(decodeUTF16LE(wd[fcMin : int(fcMin)+n*2])))
		} else if int(fcMin)+n <= len(wd) {
			lim.write(cleanWordText(decodeGBK(wd[fcMin : int(fcMin)+n])))
		}
	}

	text := strings.TrimSpace(lim.buf.String())
	if text == "" {
		return "", ErrDocNoText
	}
	return text, nil
}

// parseDocPieces 解析 Clx（Prc 数组 + Pcdt），返回 piece 列表。
func parseDocPieces(tbl []byte, fcClx, lcbClx uint32) ([]docPiece, error) {
	if lcbClx == 0 || int64(fcClx)+int64(lcbClx) > int64(len(tbl)) {
		return nil, fmt.Errorf("doc: clx out of range")
	}
	clx := tbl[fcClx : fcClx+lcbClx]
	i := 0
	// Prc: clxt=0x01 + cbGrpprl(2) + grpprl
	for i < len(clx) && clx[i] == 0x01 {
		if i+3 > len(clx) {
			return nil, fmt.Errorf("doc: truncated prc")
		}
		cb := int(binary.LittleEndian.Uint16(clx[i+1 : i+3]))
		i += 3 + cb
	}
	if i+5 > len(clx) || clx[i] != 0x02 {
		return nil, fmt.Errorf("doc: missing pcdt")
	}
	lcb := int(binary.LittleEndian.Uint32(clx[i+1 : i+5]))
	plc := clx[i+5:]
	if lcb > len(plc) {
		lcb = len(plc)
	}
	plc = plc[:lcb]
	if len(plc) < 16 {
		return nil, fmt.Errorf("doc: plc too short")
	}
	n := (len(plc) - 4) / 12
	if n <= 0 {
		return nil, nil
	}
	cps := plc[:(n+1)*4]
	pcds := plc[(n+1)*4:]
	pieces := make([]docPiece, 0, n)
	for k := 0; k < n; k++ {
		cpStart := binary.LittleEndian.Uint32(cps[k*4:])
		cpEnd := binary.LittleEndian.Uint32(cps[k*4+4:])
		pcd := pcds[k*8 : k*8+8]
		fcv := binary.LittleEndian.Uint32(pcd[2:6])
		comp := fcv&0x40000000 != 0
		fc := fcv & 0x3FFFFFFF
		if comp {
			fc /= 2
		}
		pieces = append(pieces, docPiece{cpStart: cpStart, cpEnd: cpEnd, fc: fc, compressed: comp})
	}
	return pieces, nil
}

// cleanWordText 规范化 Word 控制字符：段落回车统一为换行，单元格标记为制表符。
func cleanWordText(s string) string {
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case '\r', '\x0b', '\x0c', '\x0e':
			b.WriteByte('\n')
		case '\x07', '\t':
			b.WriteByte('\t')
		case '\n':
			b.WriteByte('\n')
		default:
			if r < 0x20 {
				continue
			}
			b.WriteRune(r)
		}
	}
	return b.String()
}
