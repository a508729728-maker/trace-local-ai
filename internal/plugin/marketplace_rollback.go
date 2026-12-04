package plugin

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// pluginUserDataDirs 插件升级/重复注册清理时需从旧目录迁移保留的用户数据目录。
// 清单为插件通用约定，新增持久化目录时必须同步加入，否则升级后数据仍留在 .bak 中，
// 用户侧表现为"数据丢失"（典型：runtime_cache_rag 缺失导致智能工坊知识库升级后清空）。
var pluginUserDataDirs = []string{
	"model",             // 本地模型文件
	"plugin_config",     // 插件配置
	"runtime_cache",     // 运行时缓存（日志/技能等）
	"runtime_cache_rag", // RAG 知识库持久化数据（智能工坊知识库本体）
	"vector_storage",    // 向量库持久化数据
	"logs",              // 插件日志
}

// restorePluginUserData 升级后从 .bak 备份迁移用户数据目录到新目录
// ExtractPluginAtomic 升级时会先把旧目录整体备份为 pluginDir.bak 再原子替换，
// 新包通常不含 model/plugin_config/runtime_cache 等用户数据，需从 .bak 迁移回来，避免升级丢失模型与配置。
func (m *Manager) restorePluginUserData(pluginID string) error {
	pluginDir := filepath.Join(m.configManager.pluginsDir, pluginID)
	backupDir := pluginDir + ".bak"
	if _, err := os.Stat(backupDir); os.IsNotExist(err) {
		m.logger.Infof("[Marketplace] No backup dir for %s, skip user data restore", pluginID)
		return nil
	}
	for _, sub := range pluginUserDataDirs {
		src := filepath.Join(backupDir, sub)
		dst := filepath.Join(pluginDir, sub)
		if info, err := os.Stat(src); err == nil && info.IsDir() {
			if _, err := os.Stat(dst); os.IsNotExist(err) {
				if err := renameDirRetry(src, dst, 3, 300*time.Millisecond); err != nil {
					return fmt.Errorf("迁移 %s 失败: %w", sub, err)
				}
				m.logger.Infof("[Marketplace] Restored user data %s for %s", sub, pluginID)
			}
		}
	}

	// 兜底：.bak 中存在、但未列入 pluginUserDataDirs 的子目录，若新目录缺失也迁移回来。
	// 清单是静态枚举，插件新增持久化目录而主程序未同步时（历史事故：runtime_cache_rag
	// 未入清单导致智能工坊知识库升级后清空），仅靠清单会静默丢失用户数据。
	// 新包已自带同名目录时以新包为准跳过，不会用旧代码覆盖新版本。
	m.restoreUnlistedDirs(backupDir, pluginDir)

	// 恢复 .bak 根目录下、新目录缺失的运行时依赖文件（如 lancedb_go.dll 等）。
	// 子目录已在上方处理；此处只处理"散落在插件根目录"的依赖文件——它们不属于任何恢复子目录，
	// 升级时旧目录整体被备份为 .bak 后若不恢复，插件会因依赖缺失回退核心功能
	// （典型：lancedb_go.dll 未恢复 → LanceDB 不可用 → 回退 local 全量重建向量库，数据看似"丢失"）。
	// 用复制而非移动，保留 .bak 完整性供回滚使用；已存在文件（如 vector-plugin.exe / plugin.json）以新包为准跳过。
	if entries, err := os.ReadDir(backupDir); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			src := filepath.Join(backupDir, e.Name())
			dst := filepath.Join(pluginDir, e.Name())
			if _, err := os.Stat(dst); err == nil {
				continue // 新目录已有同名文件，以新包为准
			}
			if err := copyFileRetry(src, dst, 3, 300*time.Millisecond); err != nil {
				m.logger.Warnf("[Marketplace] Failed to restore runtime file %s for %s: %v", e.Name(), pluginID, err)
				continue
			}
			m.logger.Infof("[Marketplace] Restored runtime file %s for %s", e.Name(), pluginID)
		}
	}
	return nil
}

// restoreUnlistedDirs 兜底迁移 srcDir 中未列入 pluginUserDataDirs 的子目录到 dstDir（仅补缺失项）
func (m *Manager) restoreUnlistedDirs(srcDir, dstDir string) {
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() || isKnownUserDataDir(e.Name()) {
			continue
		}
		src := filepath.Join(srcDir, e.Name())
		dst := filepath.Join(dstDir, e.Name())
		if _, err := os.Stat(dst); err == nil {
			continue // 新包已自带同名目录，以新包为准
		}
		if err := renameDirRetry(src, dst, 3, 300*time.Millisecond); err != nil {
			m.logger.Warnf("[Marketplace] Failed to restore unlisted dir %s: %v", e.Name(), err)
			continue
		}
		m.logger.Infof("[Marketplace] Restored unlisted user data dir %s (fallback)", e.Name())
	}
}

// isKnownUserDataDir 判断子目录是否已在 pluginUserDataDirs 清单中
func isKnownUserDataDir(name string) bool {
	for _, d := range pluginUserDataDirs {
		if d == name {
			return true
		}
	}
	return false
}

// cleanupDuplicateRegistrations 清理与本次升级目标同一工厂插件的重复注册条目
// manifestID: zip 内 plugin.json 的工厂 id（如 vector）；keepID: 本次升级保留的注册键。
// 匹配规则（可证实同源才清理）：注册键 == manifestID，或 InternalID == manifestID。
func (m *Manager) cleanupDuplicateRegistrations(manifestID, keepID string) {
	if manifestID == "" || manifestID == keepID {
		return
	}
	for _, entry := range m.registry.ListAll() {
		dupID := entry.Plugin.ID()
		if dupID == keepID {
			continue
		}
		same := dupID == manifestID
		if !same && entry.Info != nil && entry.Info.InternalID == manifestID {
			same = true
		}
		if !same {
			continue
		}
		m.logger.Warnf("[Marketplace] Cleaning up duplicate registration %s (same plugin as %s)", dupID, keepID)
		// 先迁移重复条目目录中保留目录缺失的用户数据，避免卸载时丢失模型/配置/向量存储
		m.migrateUserDataDir(
			filepath.Join(m.configManager.pluginsDir, dupID),
			filepath.Join(m.configManager.pluginsDir, keepID),
		)
		// 数据已在上方 migrateUserDataDir 迁移到保留目录，此处不勾选留存（keepData=false）
		// 调用方（安装流程）已持有 installMu，必须走 Locked 版本，避免自锁。
		if err := m.uninstallPluginLocked(dupID, false); err != nil {
			m.logger.Warnf("[Marketplace] Failed to cleanup duplicate %s: %v", dupID, err)
		}
	}
}

// migrateUserDataDir 将 srcDir 中存在而 dstDir 缺失的用户数据迁移到 dstDir
// （与 restorePluginUserData 恢复粒度一致：pluginUserDataDirs 子目录
// + 散落根目录的运行时依赖文件如 lancedb_go.dll；已存在的条目以保留目录为准）
func (m *Manager) migrateUserDataDir(srcDir, dstDir string) {
	if info, err := os.Stat(srcDir); err != nil || !info.IsDir() {
		return
	}
	for _, sub := range pluginUserDataDirs {
		src := filepath.Join(srcDir, sub)
		dst := filepath.Join(dstDir, sub)
		if info, err := os.Stat(src); err == nil && info.IsDir() {
			if _, err := os.Stat(dst); os.IsNotExist(err) {
				if err := renameDirRetry(src, dst, 3, 300*time.Millisecond); err != nil {
					m.logger.Warnf("[Marketplace] Failed to migrate user data dir %s: %v", sub, err)
					continue
				}
				m.logger.Infof("[Marketplace] Migrated user data dir %s from duplicate plugin dir", sub)
			}
		}
	}
	// 兜底：未列入清单的子目录同样迁移，避免重复条目清理时丢数据
	m.restoreUnlistedDirs(srcDir, dstDir)
	if entries, err := os.ReadDir(srcDir); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			src := filepath.Join(srcDir, e.Name())
			dst := filepath.Join(dstDir, e.Name())
			if _, err := os.Stat(dst); err == nil {
				continue
			}
			if err := copyFileRetry(src, dst, 3, 300*time.Millisecond); err != nil {
				m.logger.Warnf("[Marketplace] Failed to migrate runtime file %s: %v", e.Name(), err)
				continue
			}
			m.logger.Infof("[Marketplace] Migrated runtime file %s from duplicate plugin dir", e.Name())
		}
	}
}

// copyFileRetry 复制单个文件并重试（Windows 文件锁/杀软扫描可能短暂占用源文件）
func copyFileRetry(src, dst string, attempts int, backoff time.Duration) error {
	var lastErr error
	for i := 1; i <= attempts; i++ {
		if err := copyFile(src, dst); err == nil {
			return nil
		} else {
			lastErr = err
			time.Sleep(backoff)
		}
	}
	return lastErr
}

// copyFile 复制单个文件（源 → 目标），目标已存在则覆盖
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()

	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return out.Sync()
}

// pluginManifestExists 判断目录下是否存在 plugin.json（升级失败恢复的启发式判断，
// 完整性由 LoadConfig 解析兜底）
func pluginManifestExists(dir string) bool {
	if dir == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(dir, "plugin.json"))
	return err == nil
}

// restoreUpgradeRegistration 升级失败后尽力恢复插件注册，避免插件从列表中消失。
// 背景：升级流程必须在解压/替换前停止并注销旧插件（释放文件句柄的必要前提），
// 若解压或后续步骤失败，旧注册已不在 registry，插件列表变空（2026-11 智能工坊
// v0.3.46 导入事故：zip 条目 CRC 损坏 → 解压失败 → ListPlugins 返回 0 条）。
// 恢复策略（尽力而为；所有失败仅记日志，不覆盖升级流程的原始错误）：
//  1. registry 仍有该插件（注册成功但加载失败）→ 无需恢复
//  2. 主目录含 plugin.json → 用主目录恢复注册（解压已成功、后续步骤失败的场景；
//     主目录是新版本半成品，保留新文件注册等价于「升级部分完成」）
//  3. 主目录无 plugin.json 且 .bak 存在 → 还原 .bak 后恢复注册（解压阶段失败且
//     旧目录已备份为 .bak 的场景）
//  4. 两者皆无效 → 放弃恢复，用户需重新导入/安装
func (m *Manager) restoreUpgradeRegistration(pluginID string, oldEnabled bool) {
	if _, ok := m.registry.Get(pluginID); ok {
		m.logger.Infof("[Plugin] %s still registered after failed upgrade, no restore needed", pluginID)
		return
	}

	pluginDir := filepath.Join(m.configManager.pluginsDir, pluginID)
	backupDir := pluginDir + ".bak"
	if !pluginManifestExists(pluginDir) && pluginManifestExists(backupDir) {
		// 还原备份：先移走残缺的主目录，再把 .bak rename 回主目录
		if err := os.RemoveAll(pluginDir); err != nil {
			m.logger.Errorf("[Plugin] Failed to clear broken plugin dir before restore %s: %v", pluginDir, err)
			return
		}
		if err := renameDirRetry(backupDir, pluginDir, 3, 300*time.Millisecond); err != nil {
			m.logger.Errorf("[Plugin] Failed to restore %s from .bak backup: %v", pluginID, err)
			return
		}
		m.logger.Warnf("[Plugin] Restored plugin %s directory from .bak backup after failed upgrade", pluginID)
	}

	cfg, err := m.configManager.LoadConfig(pluginID)
	if err != nil || cfg == nil {
		m.logger.Errorf("[Plugin] Cannot restore registration for %s: no valid plugin.json on disk", pluginID)
		return
	}
	// 与升级路径一致的对齐逻辑：zip 内工厂 id 与注册键不一致时保留旧键
	if cfg.ID != pluginID {
		cfg.InternalID = cfg.ID
		cfg.ID = pluginID
	}
	cfg.Enabled = oldEnabled
	if err := m.registerPluginByType(m.configManager.pluginsDir, cfg); err != nil {
		m.logger.Errorf("[Plugin] Failed to re-register plugin %s after failed upgrade: %v", pluginID, err)
		return
	}
	if err := m.LoadPlugin(pluginID); err != nil {
		m.logger.Warnf("[Plugin] Plugin %s restored but failed to load: %v", pluginID, err)
	}
	m.logger.Warnf("[Plugin] Plugin %s registration restored after failed upgrade (loaded but NOT started)", pluginID)
}

// archivePluginBackup 升级完全成功后，把旧版本备份 .bak 归档到回收站 _trash/<id>_<ts>.bak（P0.4）
// 仅在安装链路（restore/注册/加载）全部成功后才归档；失败场景 .bak 保留原位供自动回滚。
// 归档后清理回收站超量备份（每插件保留最近 trashKeepCount 个）。
func (m *Manager) archivePluginBackup(pluginID string) {
	pluginDir := filepath.Join(m.configManager.pluginsDir, pluginID)
	backupDir := pluginDir + ".bak"
	if _, err := os.Stat(backupDir); os.IsNotExist(err) {
		return
	}
	trashDir := filepath.Join(m.configManager.pluginsDir, trashDirName)
	if err := os.MkdirAll(trashDir, 0755); err != nil {
		m.logger.Warnf("[Marketplace] Failed to create trash dir: %v", err)
		return
	}
	dest := filepath.Join(trashDir, fmt.Sprintf("%s_%d.bak", pluginID, time.Now().Unix()))
	if err := os.Rename(backupDir, dest); err != nil {
		m.logger.Warnf("[Marketplace] Failed to archive backup %s to trash: %v", backupDir, err)
		return
	}
	m.logger.Infof("[Marketplace] Archived plugin %s backup to trash: %s", pluginID, dest)
	m.cleanTrashDir()
}

// latestTrashBackup 从回收站返回指定插件最新的归档备份路径（按修改时间），无则返回空串
func (m *Manager) latestTrashBackup(pluginID string) string {
	trashDir := filepath.Join(m.configManager.pluginsDir, trashDirName)
	entries, err := os.ReadDir(trashDir)
	if err != nil {
		return ""
	}
	prefix := pluginID + "_"
	var latest string
	var latestMod time.Time
	for _, e := range entries {
		// 归档备份为目录（<id>_<ts>.bak），不能按文件过滤，否则永远取不到可回滚的备份
		if !strings.HasPrefix(e.Name(), prefix) || !strings.HasSuffix(e.Name(), ".bak") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if info.ModTime().After(latestMod) {
			latestMod = info.ModTime()
			latest = filepath.Join(trashDir, e.Name())
		}
	}
	return latest
}

// ==================== 版本回滚（改进版） ====================

// RollbackPlugin 将插件回滚到上一版本
// 策略：
// 1. 保留最近 2 个版本（当前版本 + 上一版本 .bak）
// 2. 将 binary 路径从当前目录改为 .bak 目录
// 3. 重启插件进程
func (m *Manager) RollbackPlugin(pluginID string) error {
	m.logger.Infof("[Plugin] Rolling back plugin: %s", pluginID)

	pluginID = m.resolvePluginID(pluginID)

	entry, ok := m.registry.Get(pluginID)
	if !ok {
		return fmt.Errorf("插件 %s 未安装", pluginID)
	}

	// 停止当前版本
	if entry.State == StateRunning {
		if err := m.StopLoadedPlugin(pluginID); err != nil {
			m.logger.Warnf("[Plugin] Failed to stop plugin %s during rollback: %v", pluginID, err)
		}
	}
	// 释放日志文件句柄，否则 rename 插件目录报 Access is denied（Windows 文件锁）
	m.releasePluginContext(pluginID)

	pluginDir := filepath.Join(m.configManager.pluginsDir, pluginID)
	bakDir := pluginDir + ".bak"

	// 备份来源：优先当前目录旁 .bak（升级中途失败保留，供自动回滚）；
	// 否则从回收站取该插件最新归档备份（升级成功后 .bak 已归档到 _trash）。
	if _, err := os.Stat(bakDir); os.IsNotExist(err) {
		if latest := m.latestTrashBackup(pluginID); latest != "" {
			bakDir = latest
			m.logger.Infof("[Plugin] Using trash backup for rollback: %s", bakDir)
		} else {
			return fmt.Errorf("没有可用的备份版本，无法回滚")
		}
	}

	// 切换：当前目录 → .old, .bak → 当前目录
	oldDir := pluginDir + ".old"
	os.RemoveAll(oldDir)

	if err := os.Rename(pluginDir, oldDir); err != nil {
		return fmt.Errorf("备份当前版本失败: %w", err)
	}
	if err := os.Rename(bakDir, pluginDir); err != nil {
		// 恢复
		os.Rename(oldDir, pluginDir)
		return fmt.Errorf("恢复备份版本失败: %w", err)
	}

	// 注销旧实例的 hooks（同升级路径：旧 RemotePlugin 实例被销毁，残留 handler 会污染分发链）
	m.hookManager.UnregisterPluginHooks(pluginID)
	// 注销旧注册
	m.registry.Unregister(pluginID)

	// 重新加载配置（从回滚后的目录中读取 plugin.json）
	cfg, err := m.configManager.LoadConfig(pluginID)
	if err != nil || cfg == nil {
		// 恢复
		os.Rename(pluginDir, bakDir)
		os.Rename(oldDir, pluginDir)
		m.registry.Unregister(pluginID)
		return fmt.Errorf("回滚后找不到插件配置: %w", err)
	}

	// 重新注册（按类型：应用型窗口 / 服务型隔离进程）
	if err := m.registerPluginByType(m.configManager.pluginsDir, cfg); err != nil {
		return fmt.Errorf("回滚注册失败: %w", err)
	}

	// 加载插件（不自动启动，留给上层决定）
	if err := m.LoadPlugin(pluginID); err != nil {
		return fmt.Errorf("回滚加载失败: %w", err)
	}

	// 重置崩溃计数
	m.crashCounters[pluginID] = 0

	m.logger.Infof("[Plugin] Plugin %s rolled back to backup version successfully", pluginID)
	return nil
}

// zipDirectory 将目录打包为 zip 文件
func zipDirectory(sourceDir string, targetZip string) error {
	zipFile, err := os.Create(targetZip)
	if err != nil {
		return err
	}
	defer zipFile.Close()

	zipWriter := zip.NewWriter(zipFile)
	defer zipWriter.Close()

	return filepath.Walk(sourceDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}

		// 跳过备份目录本身
		if strings.Contains(path, ".."+string(os.PathSeparator)+"backups") {
			return nil
		}

		relPath, err := filepath.Rel(sourceDir, path)
		if err != nil {
			return err
		}

		// 跳过目录项
		if info.IsDir() {
			return nil
		}

		zipEntry, err := zipWriter.Create(relPath)
		if err != nil {
			return err
		}

		fileData, err := os.ReadFile(path)
		if err != nil {
			return err
		}

		_, err = zipEntry.Write(fileData)
		return err
	})
}
