package extract

// pdf_cli.go 可选 PDF 外部解析通道（pdftotext）。
//
// 定位：纯 Go 解析器（ledongthuc/pdf）是默认通道，保证绿色版开箱可用；
// pdftotext 仅作为**可选加速通道**——PATH 或应用 tools/ 目录存在时才启用，
// 任何失败都由调用方回退纯 Go，绝不让外部依赖成为硬前置（P0 §3.3）。

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// pdfCLITimeout 单次 pdftotext 调用上限；超时即 kill，避免畸形 PDF 卡死解析线程。
const pdfCLITimeout = 60 * time.Second

var (
	// ErrPDFCLIUnavailable 当前环境没有可用的 pdftotext。
	ErrPDFCLIUnavailable = errors.New("pdftotext unavailable")
	// ErrPDFCLIRange 页码范围非法（from > to 或 from < 1）。
	ErrPDFCLIRange = errors.New("invalid pdf page range")
)

var (
	pdfCLIOnce sync.Once
	pdfCLIPath string
)

// PDFCLIAvailable pdftotext 是否可用（探测结果进程内缓存）。
func PDFCLIAvailable() bool {
	pdfCLIOnce.Do(func() { pdfCLIPath = locatePDFCLI() })
	return pdfCLIPath != ""
}

// PDFCLIPath 返回探测到的 pdftotext 可执行文件路径（不可用时为空串）。
func PDFCLIPath() string {
	if !PDFCLIAvailable() {
		return ""
	}
	return pdfCLIPath
}

// SetPDFCLIPath 显式指定 pdftotext 路径（空串表示禁用），供测试与配置覆盖。
// 传入后覆盖缓存，不再重新探测。
func SetPDFCLIPath(path string) {
	pdfCLIOnce.Do(func() {})
	pdfCLIPath = strings.TrimSpace(path)
}

// locatePDFCLI 按「应用目录 tools/ → 可执行文件同级 → PATH」顺序探测。
func locatePDFCLI() string {
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		for _, candidate := range []string{
			filepath.Join(dir, "tools", "pdftotext.exe"),
			filepath.Join(dir, "tools", "pdftotext"),
			filepath.Join(dir, "bin", "pdftotext.exe"),
			filepath.Join(dir, "bin", "pdftotext"),
			filepath.Join(dir, "pdftotext.exe"),
			filepath.Join(dir, "pdftotext"),
		} {
			if isRegularFile(candidate) {
				return candidate
			}
		}
	}
	if p, err := exec.LookPath("pdftotext"); err == nil {
		return p
	}
	return ""
}

// ExtractPDFRangeCLI 用 pdftotext 提取 [from, to] 页正文（页码 1 起，含端点）。
//
// 输出保留换页符（\f），调用方据此还原页号；失败返回错误，由调用方回退纯 Go 解析。
func ExtractPDFRangeCLI(ctx context.Context, path string, from, to int) (string, error) {
	if !PDFCLIAvailable() {
		return "", ErrPDFCLIUnavailable
	}
	if from < 1 || to < from {
		return "", fmt.Errorf("%w: from=%d to=%d", ErrPDFCLIRange, from, to)
	}

	runCtx, cancel := context.WithTimeout(ctx, pdfCLITimeout)
	defer cancel()

	args := []string{
		"-q",
		"-f", fmt.Sprint(from),
		"-l", fmt.Sprint(to),
		"-enc", "UTF-8",
		"-layout",
		path,
		"-",
	}
	cmd := exec.CommandContext(runCtx, pdfCLIPath, args...)
	out, err := cmd.Output()
	if err != nil {
		if runCtx.Err() != nil {
			return "", fmt.Errorf("pdftotext timeout after %s", pdfCLITimeout)
		}
		return "", fmt.Errorf("pdftotext failed: %w", err)
	}
	return string(out), nil
}

// isRegularFile 是否为普通文件（排除目录）。
func isRegularFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}
