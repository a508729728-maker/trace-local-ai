// Package contentcheck 提供"文件内容与其扩展名是否相符"的轻量校验。
//
// 背景：企业微信 / 微信 / 浏览器缓存目录里存在大量"扩展名像文档、内容却是加密块或
// 半截缓存"的文件（如 Cache\File\xxx.pdf 实为非 PDF 二进制），仅靠路径规则无法识别，
// 一旦进入文件库与向量库就会污染搜索结果且点开必然失败。
//
// 设计约束（SOLID）：
//   - 只做判定，不做 IO 编排：Check 是纯函数（样本由调用方提供），便于单测与
//     在主进程/插件/搜索链路复用同一份规则；
//   - CheckFile 只是给"手上只有路径"的调用方准备的薄适配器（一次 Stat + 一次 4KB 读取）；
//   - 未知扩展名放行：图片、压缩包、音视频等合法文件不属本包职责，避免误杀。
package contentcheck

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
)

// SampleSize 校验所需的最小头部样本大小。
// PDF 规范允许 "%PDF-" 出现在前 1024 字节内；OOXML/OLE/RTF 魔数均在文件首部。
const SampleSize = 4096

// Reason 判定结果原因。用于日志、统计与"暂时不可读 vs 永久脏数据"的区分。
type Reason string

const (
	ReasonOK            Reason = ""               // 通过
	ReasonUnverified    Reason = "unverified"     // 未知扩展名，未做格式判定（放行）
	ReasonEmptyFile     Reason = "empty_file"     // 0 字节
	ReasonReadError     Reason = "read_error"     // 读取失败（权限/网络盘/文件消失）
	ReasonNoContent     Reason = "no_content"     // 读不到任何头部内容
	ReasonMagicMismatch Reason = "magic_mismatch" // 魔数与扩展名不符
	ReasonBinary        Reason = "binary_content" // 文本族扩展名但内容是二进制
)

// Result 校验结果。
// Confidence 是启发式判定的可信度（0~1）：魔数族最高，文本族其次，未知扩展名最低。
// 调用方不应把它当概率使用，只用于排序/统计/降级决策。
type Result struct {
	OK         bool
	Reason     Reason
	Confidence float64
}

// Reject 构造一个拒绝结果。
func Reject(reason Reason) Result { return Result{OK: false, Reason: reason} }

// Accept 构造一个通过结果。
func Accept(reason Reason, confidence float64) Result {
	return Result{OK: true, Reason: reason, Confidence: confidence}
}

// 扩展名分族：同一族共享同一种校验方式。
var (
	// 基于 ZIP 容器的办公文档（OOXML / OpenDocument）
	zipBasedExts = map[string]struct{}{
		".docx": {}, ".xlsx": {}, ".pptx": {},
		".odt": {}, ".ods": {}, ".odp": {},
	}
	// 基于 OLE 复合文档的办公文档（旧版 Office / WPS 系）
	oleBasedExts = map[string]struct{}{
		".doc": {}, ".xls": {}, ".ppt": {},
		".wps": {}, ".et": {}, ".dps": {},
	}
	// 文本类扩展名（内容应为可读文本）
	textExts = map[string]struct{}{
		".txt": {}, ".md": {}, ".markdown": {}, ".rst": {},
		".go": {}, ".py": {}, ".js": {}, ".ts": {}, ".tsx": {}, ".jsx": {},
		".java": {}, ".c": {}, ".cpp": {}, ".h": {}, ".hpp": {},
		".cs": {}, ".rs": {}, ".rb": {}, ".php": {}, ".swift": {},
		".kt": {}, ".scala": {}, ".lua": {}, ".r": {}, ".sql": {},
		".html": {}, ".htm": {}, ".css": {}, ".scss": {}, ".less": {},
		".xml": {}, ".json": {}, ".yaml": {}, ".yml": {}, ".toml": {},
		".ini": {}, ".cfg": {}, ".conf": {}, ".env": {},
		".sh": {}, ".bash": {}, ".zsh": {}, ".bat": {}, ".ps1": {},
		".dockerfile": {}, ".makefile": {}, ".cmake": {},
		".log": {}, ".csv": {}, ".tsv": {},
		".vue": {}, ".svelte": {}, ".astro": {},
	}
)

// 各格式文件头魔数
var (
	magicPDF   = []byte("%PDF-")
	magicZIP   = []byte{'P', 'K', 0x03, 0x04}
	magicOLE   = []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}
	magicRTF   = []byte("{\\rtf")
	bomUTF16LE = []byte{0xFF, 0xFE}
	bomUTF16BE = []byte{0xFE, 0xFF}
)

// NormalizeExt 归一化扩展名（小写、带前导点）。
func NormalizeExt(ext string) string {
	if ext == "" {
		return ""
	}
	if !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}
	return strings.ToLower(ext)
}

// IsTextExt 判断扩展名是否属文本族。
// 用途：决定是否需要把文件正文送给语义嵌入（二进制办公文档送原始字节只会得到
// 无意义向量，应走正文提取或文件名回退）。
func IsTextExt(ext string) bool {
	_, ok := textExts[NormalizeExt(ext)]
	return ok
}

// Check 按扩展名分族校验内容样本，纯函数、不做任何 IO。
//
// 分层判定顺序：
//  1. 读失败 → 拒绝（read_error）
//  2. 0 字节 → 拒绝（empty_file）
//  3. 已知魔数族（PDF/RTF/ZIP 系/OLE 系）→ 校验魔数
//  4. 文本族 → 校验是否为可读文本（NUL 字节 / 控制字符占比）
//  5. 未知扩展名 → 放行（unverified），避免误杀图片/压缩包/音视频
func Check(ext string, size int64, sample []byte, readErr error) Result {
	if readErr != nil {
		return Reject(ReasonReadError)
	}
	if size <= 0 {
		return Reject(ReasonEmptyFile)
	}
	if len(sample) == 0 {
		return Reject(ReasonNoContent)
	}

	e := NormalizeExt(ext)
	switch {
	case e == ".pdf":
		// PDF 规范允许头部前存在少量垃圾字节，按前 1KB 检索魔数
		if bytes.Contains(sample[:min(len(sample), 1024)], magicPDF) {
			return Accept(ReasonOK, 0.95)
		}
		return Reject(ReasonMagicMismatch)
	case e == ".rtf":
		if bytes.HasPrefix(bytes.TrimLeft(sample, " \t\r\n"), magicRTF) {
			return Accept(ReasonOK, 0.9)
		}
		return Reject(ReasonMagicMismatch)
	}
	if _, ok := zipBasedExts[e]; ok {
		if bytes.HasPrefix(sample, magicZIP) {
			return Accept(ReasonOK, 0.9)
		}
		return Reject(ReasonMagicMismatch)
	}
	if _, ok := oleBasedExts[e]; ok {
		if bytes.HasPrefix(sample, magicOLE) {
			return Accept(ReasonOK, 0.9)
		}
		return Reject(ReasonMagicMismatch)
	}
	if _, ok := textExts[e]; ok {
		if !looksLikeText(sample) {
			return Reject(ReasonBinary)
		}
		return Accept(ReasonOK, 0.8)
	}
	// 空扩展名同样视为未知：不做判定
	return Accept(ReasonUnverified, 0.5)
}

// CheckFile 对磁盘上的文件做内容校验（适配器：一次 Stat + 一次头部读取）。
// 文件不存在 / 目录 / 0B / 读取失败一律拒绝，原因可由 Result.Reason 区分。
// 超过 maxSampleBytes 的文件只读头部样本，不整体载入。
func CheckFile(path string) Result {
	return CheckFileWithLimit(path, SampleSize)
}

// CheckFileWithLimit 同上，样本上限可指定（供希望复用更大样本的调用方使用）。
func CheckFileWithLimit(path string, maxSampleBytes int) Result {
	info, err := os.Stat(path)
	if err != nil {
		return Reject(ReasonReadError)
	}
	if info.IsDir() {
		return Reject(ReasonReadError)
	}
	if info.Size() <= 0 {
		return Reject(ReasonEmptyFile)
	}
	if maxSampleBytes <= 0 {
		maxSampleBytes = SampleSize
	}
	sample, readErr := readHead(path, maxSampleBytes)
	return Check(filepath.Ext(path), info.Size(), sample, readErr)
}

// readHead 读取文件头部样本（最多 n 字节，不足 n 时返回实际长度）。
func readHead(path string, n int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, n)
	read, err := f.Read(buf)
	if read <= 0 {
		if err == nil {
			return nil, os.ErrInvalid
		}
		return nil, err
	}
	return buf[:read], nil
}

// looksLikeText 判断样本是否像可读文本：
//   - 出现 NUL 字节即判否（二进制文件的典型特征）；
//   - 控制字符占比 > 2% 判否（加密块 / 压缩数据的高熵特征）；
//   - UTF-16 BOM 开头的文本（记事本另存为 Unicode）正常放行。
func looksLikeText(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	if bytes.HasPrefix(b, bomUTF16LE) || bytes.HasPrefix(b, bomUTF16BE) {
		return true
	}
	ctrl := 0
	for _, c := range b {
		switch {
		case c == 0:
			return false
		case c < 0x09, c > 0x0D && c < 0x20, c == 0x7F:
			ctrl++
		}
	}
	return ctrl*100 <= len(b)*2
}
