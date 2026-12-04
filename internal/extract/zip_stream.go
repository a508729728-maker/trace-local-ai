package extract

// zip_stream.go OOXML/ODF 包（docx/xlsx/pptx/odt…）的逐 entry 流式遍历（P0 §3.3）。
//
// 背景：几 GB 的 PPTX 里 >95% 体积是 ppt/media 下的图片/视频，正文只在 slide XML 中。
// 旧实现的「解压总量上限」会把整个包一次性读穿才失败；这里改为：
//   - 按 entry 流式读取（zip.OpenReader 本身不整包解压）；
//   - 媒体目录直接跳过（零解压）；
//   - 单 entry 超过 64MiB 只跳过该 entry 并回调原因，不影响其它 entry。

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"strings"
)

// MaxZipEntryBytes 单 entry 解压后体积上限（超限仅跳过该 entry，不失败整个文件）。
const MaxZipEntryBytes = 64 << 20

// ErrZipEntryTooLarge 单个 zip entry 超过 MaxZipEntryBytes。
var ErrZipEntryTooLarge = errors.New("zip entry exceeds size cap")

// officeMediaPrefixes OOXML 包内的二进制媒体目录（正文提取一律跳过）。
var officeMediaPrefixes = []string{
	"word/media/",
	"ppt/media/",
	"xl/media/",
	"pictures/", // ODF（odt/ods/odp）图片目录
}

// IsOfficeMediaEntry 是否为办公包内媒体目录下的 entry（大小写无关）。
func IsOfficeMediaEntry(name string) bool {
	n := strings.ToLower(name)
	for _, p := range officeMediaPrefixes {
		if strings.HasPrefix(n, p) {
			return true
		}
	}
	return false
}

// WalkOptions 逐 entry 遍历参数。
//
//	Want 为可选的过滤条件（nil 表示全部 entry）；
//	Emit 回调 entry 内容（Reader 已按 MaxZipEntryBytes 截断，读完即关闭）；
//	OnSkip 可选：entry 因超限被跳过时回调原因（用于统计 partial）。
type WalkOptions struct {
	Want   func(name string) bool
	Emit   func(name string, r io.Reader) error
	OnSkip func(name string, reason error)
}

// WalkOfficeEntries 逐 entry 流式遍历办公包；媒体目录与目录项自动跳过。
func WalkOfficeEntries(path string, opt WalkOptions) error {
	if opt.Emit == nil {
		return fmt.Errorf("walk office entries: emit func is nil")
	}
	zr, err := zip.OpenReader(path)
	if err != nil {
		return fmt.Errorf("open office zip: %w", err)
	}
	defer zr.Close()

	for _, f := range zr.File {
		name := f.Name
		if f.FileInfo().IsDir() || IsOfficeMediaEntry(name) {
			continue
		}
		if opt.Want != nil && !opt.Want(name) {
			continue
		}
		if f.UncompressedSize64 > MaxZipEntryBytes {
			if opt.OnSkip != nil {
				opt.OnSkip(name, fmt.Errorf("%w: %d bytes", ErrZipEntryTooLarge, f.UncompressedSize64))
			}
			continue
		}
		if err := emitZipEntry(f, opt.Emit); err != nil {
			return err
		}
	}
	return nil
}

// emitZipEntry 打开单个 entry 并回调（Reader 额外限流，防止头部声明与实际解压量不符）。
func emitZipEntry(f *zip.File, emit func(name string, r io.Reader) error) error {
	rc, err := f.Open()
	if err != nil {
		return fmt.Errorf("open %s: %w", f.Name, err)
	}
	defer rc.Close()

	if err := emit(f.Name, io.LimitReader(rc, MaxZipEntryBytes)); err != nil {
		return fmt.Errorf("walk %s: %w", f.Name, err)
	}
	return nil
}
