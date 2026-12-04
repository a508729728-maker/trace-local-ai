package extract

// .ppt（PowerPoint 97-2003）正文提取：CFB → PowerPoint Document 流 → 记录树。
// 文本在 TextCharsAtom（UTF-16LE）与 TextBytesAtom（8-bit）中，容器记录递归遍历；
// 每个文本原子单独成行，保证幻灯片条目不被拼成一坨。

import (
	"encoding/binary"
	"fmt"
	"os"
	"strings"
)

const (
	pptTextCharsAtom = 0x0FA0
	pptTextBytesAtom = 0x0FA8
	pptRecordHeader  = 8
	pptMaxDepth      = 16
)

// extractPptBinary 提取 .ppt 全部文本。
func extractPptBinary(path string) (string, error) {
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
		return "", fmt.Errorf("ppt container: %w", err)
	}
	data, err := c.stream("PowerPoint Document")
	if err != nil {
		return "", fmt.Errorf("ppt: %w", err)
	}
	if len(data) < pptRecordHeader {
		return "", ErrDocNoText
	}

	lim := &textLimiter{}
	walkPptRecords(data, 0, len(data), lim, 0)
	text := strings.TrimSpace(lim.buf.String())
	if text == "" {
		return "", ErrDocNoText
	}
	return text, nil
}

// walkPptRecords 递归遍历记录树；version 低 4 位为 0xF 表示容器。
func walkPptRecords(data []byte, start, end int, lim *textLimiter, depth int) {
	if depth > pptMaxDepth {
		return
	}
	if end > len(data) {
		end = len(data)
	}
	for pos := start; pos+pptRecordHeader <= end; {
		verInst := binary.LittleEndian.Uint16(data[pos : pos+2])
		typ := binary.LittleEndian.Uint16(data[pos+2 : pos+4])
		length := int(binary.LittleEndian.Uint32(data[pos+4 : pos+8]))
		body := pos + pptRecordHeader
		if length < 0 || body+length > end {
			return
		}
		if verInst&0x0F == 0x0F {
			walkPptRecords(data, body, body+length, lim, depth+1)
		} else {
			switch typ {
			case pptTextCharsAtom:
				lim.write(cleanPptText(decodeUTF16LE(data[body : body+length])))
				if s := strings.TrimSpace(lim.buf.String()); s != "" {
					lim.write("\n")
				}
			case pptTextBytesAtom:
				lim.write(cleanPptText(decodeGBK(data[body : body+length])))
				if s := strings.TrimSpace(lim.buf.String()); s != "" {
					lim.write("\n")
				}
			}
		}
		pos = body + length
		if lim.full() {
			return
		}
	}
}

// cleanPptText 去掉 PPT 文本中的控制字符（\r 统一为换行）。
func cleanPptText(s string) string {
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\r' || r == '\x0b':
			b.WriteByte('\n')
		case r == '\x07' || r == '\t':
			b.WriteByte('\t')
		case r < 0x20 && r != '\n':
			continue
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
