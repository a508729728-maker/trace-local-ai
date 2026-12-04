package kernel

// restore.go 知识库备份恢复（启动期应用）。
//
// 链路：vector 插件的 vector.backup_restore 完成 zip 校验与解压后，
// 把 staging 目录路径写入 <appDataRoot>/plugins/vector/backups/pending_restore.json，
// 随后提示用户重启。本函数在初始化早期（打开 FTS5 / 加载插件之前）整体替换
// data/fts_index.db 与 plugins/vector/vector_storage/，规避 Windows 文件锁
// （运行中替换必被句柄占用拒绝）。
//
// 安全约束：
//   - 替换前完整校验 staging（快照库 + vector_storage 目录都在），缺件不动现场；
//   - 旧数据改名 .retired 留存一份（先删上一份 retired，防无限堆积），可人工回滚；
//   - WAL 副产物（-wal/-shm）必须随主库一起退役——残留旧 WAL 会被重放到新库上；
//   - 任一步失败仅记录错误并保留现场，不阻断启动（用户可重试或人工处理）。

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// pendingRestoreMarkerName 备份恢复待办标记文件名（位于 vector 插件 backups 目录）
const pendingRestoreMarkerName = "pending_restore.json"

// pendingRestoreMarker vector 插件写入的恢复待办标记
type pendingRestoreMarker struct {
	StagingPath string          `json:"staging_path"` // 解压暂存目录（含 fts_index_snapshot.db 与 vector_storage/）
	Manifest    json.RawMessage `json:"manifest"`     // 备份清单（透传记录日志，不在此二次校验——插件已校验过）
	CreatedAt   string          `json:"created_at"`
}

// applyPendingBackupRestore 启动早期应用「备份恢复」待办（若存在）。
// 必须在 initFTS5 / initPluginManager 之前调用（开库/开表前完成文件替换）。
func (k *Kernel) applyPendingBackupRestore(appDataRoot, dataDir string) {
	backupsDir := filepath.Join(appDataRoot, "plugins", "vector", "backups")
	markerPath := filepath.Join(backupsDir, pendingRestoreMarkerName)

	data, err := os.ReadFile(markerPath)
	if err != nil {
		return // 无待办标记，正常路径
	}
	var mk pendingRestoreMarker
	if err := json.Unmarshal(data, &mk); err != nil || mk.StagingPath == "" {
		k.logger.Warnf("[Kernel] pending restore marker unreadable, removing: %v", err)
		_ = os.Remove(markerPath)
		return
	}

	k.logger.Infof("[Kernel] Pending backup restore detected (created_at=%s), applying...", mk.CreatedAt)

	if err := k.executeBackupRestore(&mk, dataDir, appDataRoot); err != nil {
		// 失败保留现场：标记改名 .failed 避免每次启动重试打循环，staging/retired 留待人工排查
		k.logger.Errorf("[Kernel] Backup restore FAILED: %v (marker kept as .failed, live data untouched where possible)", err)
		_ = os.Rename(markerPath, markerPath+".failed")
		return
	}

	// 成功：清理标记与 staging 空壳（内容已 rename 走）
	_ = os.Remove(markerPath)
	_ = os.RemoveAll(mk.StagingPath)
	k.logger.Info("[Kernel] Backup restore applied successfully")
}

// executeBackupRestore 执行整体替换：先校验 staging 完整性，再先后替换 FTS 库与向量库。
func (k *Kernel) executeBackupRestore(mk *pendingRestoreMarker, dataDir, appDataRoot string) error {
	snapDB := filepath.Join(mk.StagingPath, "fts_index_snapshot.db")
	stagedVS := filepath.Join(mk.StagingPath, "vector_storage")

	// 1. 校验 staging 完整性（缺件不动现场）
	if st, err := os.Stat(snapDB); err != nil || st.IsDir() {
		return errOrf(err, "staged snapshot db missing: %s", snapDB)
	}
	if st, err := os.Stat(stagedVS); err != nil || !st.IsDir() {
		return errOrf(err, "staged vector_storage missing: %s", stagedVS)
	}

	// 2. 替换主索引 SQLite（含 WAL 副产物一起退役）
	liveDB := filepath.Join(dataDir, "fts_index.db")
	if err := retirePath(liveDB); err != nil {
		return errOrf(err, "retire live fts_index.db failed")
	}
	for _, side := range []string{liveDB + "-wal", liveDB + "-shm"} {
		_ = os.Remove(side) // 旧 WAL/SHM 绝不能留给新库
	}
	if err := os.Rename(snapDB, liveDB); err != nil {
		return errOrf(err, "move staged snapshot into place failed")
	}
	k.logger.Infof("[Kernel] fts_index.db restored from backup snapshot")

	// 3. 替换向量库目录
	liveVS := filepath.Join(appDataRoot, "plugins", "vector", "vector_storage")
	if err := retirePath(liveVS); err != nil {
		return errOrf(err, "retire live vector_storage failed")
	}
	if err := os.Rename(stagedVS, liveVS); err != nil {
		return errOrf(err, "move staged vector_storage into place failed")
	}
	k.logger.Infof("[Kernel] vector_storage restored from backup snapshot")
	return nil
}

// retirePath 把现有文件/目录改名为 <name>.retired（同名 retired 先删除，只保留一份）。
// 目标不存在时视为无操作（全新装机恢复场景）。
func retirePath(p string) error {
	if _, err := os.Stat(p); err != nil {
		return nil
	}
	retired := p + ".retired"
	_ = os.RemoveAll(retired)
	return os.Rename(p, retired)
}

// errOrf 包装错误；err 非 nil 时用 %w 携带原因
func errOrf(err error, format string, args ...interface{}) error {
	if err != nil {
		return fmt.Errorf(format+": %w", append(args, err)...)
	}
	return fmt.Errorf(format, args...)
}
