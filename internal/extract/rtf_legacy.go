package extract

// .rtf 正文提取：控制字解析（分组、目标、\uN Unicode、\'hh 8-bit、\binN 二进制）。
// 只保留可见正文：字体表/颜色表/样式表/图片/域指令等目标整体跳过，
// 域结果（\fldrslt）保留（目录、交叉引用里的可见文字都在这里）。

import (
	"encoding/hex"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// rtfSkipDestinations 整体跳过的 RTF 目标（不可见内容）
var rtfSkipDestinations = map[string]bool{
	"fonttbl": true, "colortbl": true, "stylesheet": true, "info": true,
	"pict": true, "objdata": true, "object": true, "shppict": true, "nonshppict": true,
	"header": true, "headerl": true, "headerr": true, "headerf": true,
	"footer": true, "footerl": true, "footerr": true, "footerf": true,
	"footnote": true, "annotation": true, "atnid": true, "atnauthor": true,
	"listtable": true, "listoverridetable": true, "listpicture": true,
	"revtbl": true, "rsidtbl": true, "generator": true, "themedata": true,
	"colorschememapping": true, "latentstyles": true, "datastore": true,
	"xmlnstbl": true, "mmathPr": true, "fldinst": true, "pntext": true,
	"pn": true, "pntxta": true, "pntxtb": true, "filetbl": true,
	"bkmkstart": true, "bkmkend": true, "operator": true, "author": true,
	"title": true, "subject": true, "company": true, "doccomm": true,
	"keywords": true, "comment": true, "template": true, "category": true,
}

// rtfFrame 分组状态
type rtfFrame struct {
	skip bool
}

// extractRtfText 提取 .rtf 正文。
func extractRtfText(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if info.Size() > maxOfficeDocRawBytes {
		return "", fmt.Errorf("%w: %d bytes", ErrDocTooLarge, info.Size())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if len(data) == 0 {
		return "", ErrDocNoText
	}

	lim := &textLimiter{}
	var text strings.Builder // 当前 8-bit 文本累积（按码页解码）
	flush := func() {
		if text.Len() > 0 {
			lim.write(decodeGBK([]byte(text.String())))
			text.Reset()
		}
	}

	stack := []rtfFrame{{}}
	skipping := func() bool { return stack[len(stack)-1].skip }
	pendingSkip := 0 // \uN 后的替代字符数
	greedyStar := false

	appendChar := func(r rune) {
		if skipping() {
			return
		}
		if pendingSkip > 0 {
			pendingSkip--
			return
		}
		flush()
		lim.write(string(r))
	}

	for i := 0; i < len(data); i++ {
		ch := data[i]
		switch ch {
		case '{':
			stack = append(stack, rtfFrame{skip: skipping()})
			greedyStar = false
		case '}':
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
			// \* 只作用于当前分组内的下一个目标；分组结束必须清掉，
			// 否则后续分组的可见内容（如 \fldrslt 域结果）会被误跳过。
			greedyStar = false
		case '\\':
			if i+1 >= len(data) {
				continue
			}
			next := data[i+1]
			switch {
			case next == '\\' || next == '{' || next == '}':
				appendChar(rune(next))
				i++
			case next == '\'':
				if i+3 < len(data) {
					if b, err := hex.DecodeString(string(data[i+2 : i+4])); err == nil && len(b) == 1 {
						if !skipping() && pendingSkip == 0 {
							text.WriteByte(b[0])
						} else if pendingSkip > 0 {
							pendingSkip--
						}
					}
					i += 3
				}
			case next == '*':
				greedyStar = true
				i++
			case next >= 'a' && next <= 'z' || next >= 'A' && next <= 'Z':
				// 控制字：名字 + 可选参数
				j := i + 1
				for j < len(data) && ((data[j] >= 'a' && data[j] <= 'z') || (data[j] >= 'A' && data[j] <= 'Z')) {
					j++
				}
				name := strings.ToLower(string(data[i+1 : j]))
				param := 0
				hasParam := false
				k := j
				if k < len(data) && (data[k] == '-' || (data[k] >= '0' && data[k] <= '9')) {
					start := k
					if data[k] == '-' {
						k++
					}
					for k < len(data) && data[k] >= '0' && data[k] <= '9' {
						k++
					}
					if v, err := strconv.Atoi(string(data[start:k])); err == nil {
						param = v
						hasParam = true
					}
				}
				// 控制字后的单个空格是分隔符
				if k < len(data) && data[k] == ' ' {
					k++
				}
				i = k - 1

				if rtfSkipDestinations[name] || greedyStar {
					greedyStar = false
					flush()
					stack[len(stack)-1].skip = true
					continue
				}
				if skipping() {
					if name == "bin" && hasParam && param > 0 {
						i += param
					}
					continue
				}
				switch name {
				case "par", "line", "row", "sect", "page":
					appendChar('\n')
				case "tab", "cell":
					appendChar('\t')
				case "u":
					if hasParam {
						r := param
						if r < 0 {
							r += 65536
						}
						// 先写 Unicode 字符，再设置跳过替代字符（顺序颠倒会把
						// 字符本身当成替代字符吞掉，表现为正文里只剩 "?"）。
						appendChar(rune(r))
						pendingSkip = 1
					}
				case "uc":
					if hasParam && param >= 0 && param <= 4 {
						pendingSkip = 0
					}
				case "bin":
					if hasParam && param > 0 {
						i += param
					}
				}
			default:
				i++
			}
		case '\r', '\n':
			// RTF 源文件换行只是排版，不是正文
		default:
			if ch < 0x20 {
				continue
			}
			if !skipping() {
				if pendingSkip > 0 {
					pendingSkip--
				} else {
					text.WriteByte(ch)
				}
			}
		}
	}
	flush()

	result := strings.TrimSpace(lim.buf.String())
	if result == "" {
		return "", ErrDocNoText
	}
	return result, nil
}
