package app

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// ==================== 日志上传前的客户端脱敏 ====================
//
// 目标：用户主动上传的排障日志，必须在本机完成脱敏，明文不出本机。
// 原则：抹掉敏感信息（密钥/Token/身份/联系方式/主机地址），但保留排障价值
//      （路径结构、网段、错误原文），避免「误伤」导致日志失去排障意义。
//
// 分层：
//   1. 复用 utils.RedactSensitive（JWT / Authorization / 敏感键值对 / 身份证）；
//   2. 本文件补充：用户目录、邮箱、手机号、IPv4 网段化。
//
// 注意：服务端还会兜底再跑一遍脱敏（纵深防御，防绕过桌面端直传原味日志）。

var (
	// Windows 用户目录：只掩码用户名段，保留盘符与后续路径结构
	// 例：C:\Users\张三\AppData\Local\Temp → C:\Users\<user>\AppData\Local\Temp
	winUserDirRe = regexp.MustCompile(`(?i)([A-Za-z]:\\Users\\)[^\\/\r\n:]+`)
	// POSIX 家目录：/home/<name>/ 与 macOS /Users/<name>/
	posixUserDirRe = regexp.MustCompile(`(/(?:home|Users)/)[^/\r\n:]+`)
	// 邮箱地址
	emailRe = regexp.MustCompile(`\b[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}\b`)
	// 中国大陆手机号（11 位，1[3-9] 开头）；两侧边界单独处理，避免误伤长数字串
	phoneRe = regexp.MustCompile(`1[3-9]\d{9}`)
	// IPv4 候选（仅结构匹配，具体网段化由 maskIPv4 逐段校验）
	ipv4Re = regexp.MustCompile(`\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3}`)
)

// redactLogText 对单行/整段日志文本做客户端脱敏
func redactLogText(text string) string {
	if text == "" {
		return text
	}
	out := utils.RedactSensitive(text) // JWT / Authorization / 敏感键值 / 身份证
	out = winUserDirRe.ReplaceAllString(out, "${1}<user>")
	out = posixUserDirRe.ReplaceAllString(out, "${1}<user>")
	out = emailRe.ReplaceAllString(out, "<email>")
	out = maskPhone(out)
	out = maskIPv4(out)
	return out
}

// maskPhone 掩码中国大陆手机号（要求两侧为非数字，避免误伤更长/更短的数字串）
func maskPhone(text string) string {
	locs := phoneRe.FindAllStringIndex(text, -1)
	if len(locs) == 0 {
		return text
	}
	var b strings.Builder
	last := 0
	for _, loc := range locs {
		if !digitBoundaryOK(text, loc[0], loc[1]) {
			continue
		}
		b.WriteString(text[last:loc[0]])
		b.WriteString("<phone>")
		last = loc[1]
	}
	if last == 0 {
		return text
	}
	b.WriteString(text[last:])
	return b.String()
}

// maskIPv4 将 IPv4 网段化（如 10.0.12.34 → 10.0.12.*），保留主机部分的网段信息，
// 既脱敏又可定位「某网段连接超时」类问题。
// 逐段校验 0-255 且两侧非「单词字符或点」，避免误伤版本号（v1.2.3.4）与更长数字串。
func maskIPv4(text string) string {
	locs := ipv4Re.FindAllStringIndex(text, -1)
	if len(locs) == 0 {
		return text
	}
	var b strings.Builder
	last := 0
	for _, loc := range locs {
		if !wordDotBoundaryOK(text, loc[0], loc[1]) {
			continue
		}
		masked, ok := netmaskIP(text[loc[0]:loc[1]])
		if !ok {
			continue
		}
		b.WriteString(text[last:loc[0]])
		b.WriteString(masked)
		last = loc[1]
	}
	if last == 0 {
		return text
	}
	b.WriteString(text[last:])
	return b.String()
}

// netmaskIP 将合法 IPv4 转成前 3 段 + 通配（10.0.12.34 → 10.0.12.*）
func netmaskIP(ip string) (string, bool) {
	parts := strings.Split(ip, ".")
	if len(parts) != 4 {
		return "", false
	}
	for _, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || n > 255 {
			return "", false
		}
	}
	return fmt.Sprintf("%s.%s.%s.*", parts[0], parts[1], parts[2]), true
}

// digitBoundaryOK 判断 [s,e) 两侧是否为非数字边界
func digitBoundaryOK(text string, s, e int) bool {
	if s > 0 && isDigit(text[s-1]) {
		return false
	}
	if e < len(text) && isDigit(text[e]) {
		return false
	}
	return true
}

// wordDotBoundaryOK 判断 [s,e) 两侧是否为非「单词字符或点」边界
func wordDotBoundaryOK(text string, s, e int) bool {
	if s > 0 && isWordDot(text[s-1]) {
		return false
	}
	if e < len(text) && isWordDot(text[e]) {
		return false
	}
	return true
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }

func isWordDot(b byte) bool {
	return isDigit(b) || (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || b == '.' || b == '_'
}
