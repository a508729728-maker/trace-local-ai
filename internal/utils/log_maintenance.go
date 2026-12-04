package utils

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// 日志生命周期策略：
//   - 0 字节的 crash-*.log（无崩溃堆栈）→ 立即删除，不留垃圾
//   - 修改时间超过 1 周的日志（app-*.log / crash-*.log）→ 归档到 <logDir>/archive/
//   - 归档内文件超过 3 个月 → 自动删除
const (
	LogArchiveAfterDays = 7
	LogDeleteAfterDays  = 90
)

// CleanEmptyCrashLogs 删除 logs 目录下 0 字节的 crash-*.log。
// debug.SetCrashOutput 只在 unrecovered panic / fatal error 时写入内容，
// 正常退出遗留的空文件没有任何取证价值。
// 只应从主进程启动路径调用（子进程并发调用存在误删他进程正在持有的
// 空文件的竞态；Windows 上句柄占用时 Remove 失败，静默忽略即可）。
func CleanEmptyCrashLogs(logDir string) {
	entries, err := os.ReadDir(logDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() || !isCrashLogName(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil || info.Size() != 0 {
			continue
		}
		_ = os.Remove(filepath.Join(logDir, entry.Name()))
	}
}

// ArchiveOldLogs 执行日志归档与过期清理（由 Logger 启动/跨天轮转时触发）：
//  1. logDir 下修改时间超过 1 周的 app-*.log / 非空 crash-*.log → 移动到 logDir/archive/
//  2. archive/ 内超过 3 个月的文件 → 删除
//
// os.Rename 保留 mtime，年龄判定跨目录保持稳定。
func ArchiveOldLogs(logDir string) {
	archiveDir := filepath.Join(logDir, "archive")
	pruneArchive(archiveDir)

	entries, err := os.ReadDir(logDir)
	if err != nil {
		return
	}
	archiveCutoff := time.Now().AddDate(0, 0, -LogArchiveAfterDays)
	mkdirDone := false
	for _, entry := range entries {
		if entry.IsDir() || !isMaintainedLogName(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil || info.ModTime().After(archiveCutoff) {
			continue
		}
		if !mkdirDone {
			if err := os.MkdirAll(archiveDir, 0755); err != nil {
				return
			}
			mkdirDone = true
		}
		_ = os.Rename(filepath.Join(logDir, entry.Name()), filepath.Join(archiveDir, entry.Name()))
	}
}

// pruneArchive 删除归档目录内超过 3 个月的文件
func pruneArchive(archiveDir string) {
	entries, err := os.ReadDir(archiveDir)
	if err != nil {
		return
	}
	deleteCutoff := time.Now().AddDate(0, 0, -LogDeleteAfterDays)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil || info.ModTime().After(deleteCutoff) {
			continue
		}
		_ = os.Remove(filepath.Join(archiveDir, entry.Name()))
	}
}

func isCrashLogName(name string) bool {
	return strings.HasPrefix(name, "crash-") && strings.HasSuffix(name, ".log")
}

func isMaintainedLogName(name string) bool {
	if isCrashLogName(name) {
		return true
	}
	return strings.HasPrefix(name, "app-") && strings.HasSuffix(name, ".log")
}
