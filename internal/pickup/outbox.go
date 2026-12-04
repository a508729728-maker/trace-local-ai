package pickup

import (
	"bufio"
	"encoding/json"
	"os"
	"strings"
	"time"
)

// ==================== 通用离线队列（outbox.jsonl） ====================
// 《插件数据统一存储与主库唯一真相源_v1.1.md》§7.1 的共享实现：
//   - append-only 追加 + fsync，崩溃后最多丢末行；
//   - 读取时跳过空行、超长脏行与无法解析的末行（torn write）；
//   - 已确认落库后按行 id 重写队列（先落库、后清队列）；
//   - 推送失败指数退避 1s→上限（默认 60s）。
// notes / nav / history 各自只保留业务字段与实体转换，文件读写统一走本文件。

const outboxDefaultLineLimit = 8 << 20

// appendOutboxRecords 追加一批 JSONL 行并 fsync。
// 使用 O_APPEND：并发追加（若有）不会互相覆盖；单次写入后强制落盘，保证主程序离线期间不丢。
func appendOutboxRecords[T any](path string, entries []T) error {
	if len(entries) == 0 {
		return nil
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	enc := json.NewEncoder(w)
	for i := range entries {
		if err := enc.Encode(&entries[i]); err != nil {
			_ = f.Close()
			return err
		}
	}
	if err := w.Flush(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// rewriteOutboxRecords 原子重写队列（临时文件 + fsync + rename）。
// 仅用于「确认落库后删除已推送行」，不会在 push 成功前调用。
func rewriteOutboxRecords[T any](path string, entries []T) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	enc := json.NewEncoder(w)
	for i := range entries {
		if err := enc.Encode(&entries[i]); err != nil {
			_ = f.Close()
			return err
		}
	}
	if err := w.Flush(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// readOutboxRecords 读取队列；normalize 负责补齐默认值并返回该行是否有效。
// 文件不存在视为空队列（首次启动/重装）。
func readOutboxRecords[T any](path string, lineLimit int, normalize func(*T) bool) ([]T, error) {
	if lineLimit <= 0 {
		lineLimit = outboxDefaultLineLimit
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	lines := strings.Split(string(raw), "\n")
	out := make([]T, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || len(line) > lineLimit {
			continue
		}
		var entry T
		if json.Unmarshal([]byte(line), &entry) != nil {
			continue
		}
		if normalize != nil && !normalize(&entry) {
			continue
		}
		out = append(out, entry)
	}
	return out, nil
}

// outboxBackoff 推送失败退避：1s 起指数增长，上限 max（<=0 时按 60s）。
func outboxBackoff(failures int, max time.Duration) time.Duration {
	if max <= 0 {
		max = 60 * time.Second
	}
	if failures < 1 {
		return time.Second
	}
	exp := failures - 1
	if exp > 6 {
		exp = 6
	}
	d := time.Second << exp
	if d > max {
		d = max
	}
	return d
}
