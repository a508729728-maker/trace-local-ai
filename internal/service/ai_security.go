package service

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"

	"github.com/a508729728-maker/trace-local-ai/internal/audit"
)

// maxSnapshotReadBytes old/new 摘要读文件的大小上限（超过只记 size，不读正文）
const maxSnapshotReadBytes = 4 << 20

// auditToolFileOp 文件工具执行审计（主程序侧本地路径兜底时记录）
func (s *AIService) auditToolFileOp(action, path, detail, result string) {
	audit.Append(audit.Entry{
		Category: "file_op",
		Action:   action,
		Path:     path,
		Detail:   detail,
		Result:   result,
	})
}

// auditToolFileChange 记录带 old/new 摘要的文件变更审计（BIZ-010）。
// 摘要只包含大小与内容哈希，不落文件正文：既能回溯「变了什么」，又不扩大泄漏面；
// 脱敏与长度截断由 audit 包统一处理。
func (s *AIService) auditToolFileChange(action, path, oldSnapshot, newSnapshot, detail, result string) {
	audit.Append(audit.Entry{
		Category: "file_op",
		Action:   action,
		Path:     path,
		Old:      oldSnapshot,
		New:      newSnapshot,
		Detail:   detail,
		Result:   result,
	})
}

// snapshotBytes 生成内存内容摘要：size + sha256 前 8 字节（碰撞概率足够审计比对）
func snapshotBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return fmt.Sprintf("size=%dB sha256=%s", len(b), hex.EncodeToString(sum[:8]))
}

// snapshotPath 生成磁盘文件摘要；超过上限或读取失败时降级为只有大小/状态
func snapshotPath(path string) string {
	fi, err := os.Stat(path)
	if err != nil {
		return "absent"
	}
	if fi.Size() > maxSnapshotReadBytes {
		return fmt.Sprintf("size=%dB sha256=(skipped:too-large)", fi.Size())
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Sprintf("size=%dB sha256=(unreadable)", fi.Size())
	}
	return snapshotBytes(b)
}
