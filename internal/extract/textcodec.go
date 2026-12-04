package extract

// 老式办公文档的 8-bit / UTF-16LE 文本解码。
// 8-bit 片段按 GBK(cp936) 解码：ASCII 无损，中文老文档可读；
// BIFF8/PPT 的压缩串本质是 Latin-1，GBK 对纯 ASCII 结果一致。

import (
	"strings"
	"unicode/utf16"

	"golang.org/x/text/encoding/simplifiedchinese"
)

// decodeUTF16LE 解码 UTF-16LE 字节（奇数尾字节丢弃）。
func decodeUTF16LE(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	if len(b)%2 != 0 {
		b = b[:len(b)-1]
	}
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = uint16(b[i*2]) | uint16(b[i*2+1])<<8
	}
	return string(utf16.Decode(u))
}

// decodeGBK 解码 8-bit 文本（GBK 优先，非法字节替换为 U+FFFD）。
func decodeGBK(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	ascii := true
	for _, c := range b {
		if c >= 0x80 {
			ascii = false
			break
		}
	}
	if ascii {
		return string(b)
	}
	out, err := simplifiedchinese.GBK.NewDecoder().Bytes(b)
	if err != nil || len(out) == 0 {
		// 解码失败时按 Latin-1 兜底，至少保留可读字符
		var sb strings.Builder
		sb.Grow(len(b))
		for _, c := range b {
			sb.WriteRune(rune(c))
		}
		return sb.String()
	}
	return string(out)
}
