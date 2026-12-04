package plugin

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// marketplace.go P3-8 拆分: Zip 解压与原子性解压
// ==================== Zip 解压 ====================

// zip 解压安全限制（防 zip bomb / 恶意压缩包）
// 插件包正常尺寸通常 < 50MB，512MB 单文件上限与 2GB 总上限足够宽松且能拦截
// 极高压缩比（如 "42.zip" 解压后达 PB 级）的恶意包
const (
	maxZipEntrySize = 512 << 20 // 单文件解压上限 512MB
	maxZipTotalSize = 2 << 30   // 所有文件解压总上限 2GB

	// maxPluginZipSize 插件包（zip 文件本身）下载落盘上限。
	// 与单文件解压上限解耦：分发包内置模型后体积可达 1GB+（如智能工坊 v0.3.29），
	// 若沿用 512MB 会在落盘阶段直接拒绝合法大包。
	maxPluginZipSize = maxZipTotalSize
)

// verifyZipCRC 逐条目读流校验 zip 完整性（CRC 与解压大小上限），不落盘。
// Go archive/zip 在条目流读结束时校验 CRC，损坏条目（打包工具缺陷、传输截断等）
// 会返回 checksum error。升级流程必须在停止/注销旧插件之前调用本函数预检：
// 损坏包直接拒绝升级，旧插件原地保留可用，避免「注销后才在解压阶段失败、
// 插件从列表中消失」的次生故障（2026-11 智能工坊 v0.3.46 导入事故）。
func verifyZipCRC(zipPath string) error {
	reader, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("无法读取 zip 文件（文件可能已损坏）: %w", err)
	}
	defer reader.Close()

	var totalSize uint64
	for _, f := range reader.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if f.UncompressedSize64 > maxZipEntrySize {
			return fmt.Errorf("zip 内文件 %s 声明大小 %d 字节超过单文件上限 %d 字节",
				f.Name, f.UncompressedSize64, maxZipEntrySize)
		}
		totalSize += f.UncompressedSize64
		if totalSize > maxZipTotalSize {
			return fmt.Errorf("zip 包解压总大小 %d 字节超过上限 %d 字节，疑似 zip bomb",
				totalSize, maxZipTotalSize)
		}
		rc, err := f.Open()
		if err != nil {
			return fmt.Errorf("打开 zip 内文件 %s 失败: %w", f.Name, err)
		}
		// io.LimitReader 与 extractPlugin 的防御口径一致：即使声明大小被伪造，
		// 实际读取也限制在单文件上限内
		_, copyErr := io.Copy(io.Discard, io.LimitReader(rc, maxZipEntrySize+1))
		closeErr := rc.Close()
		if copyErr != nil {
			return fmt.Errorf("校验 zip 内文件 %s 失败（文件已损坏）: %w", f.Name, copyErr)
		}
		if closeErr != nil {
			return fmt.Errorf("校验 zip 内文件 %s 失败: %w", f.Name, closeErr)
		}
	}
	return nil
}

// ExtractPlugin 解压插件 zip 包到目标目录（客户端方法，委托包级函数）
func (c *MarketplaceClient) ExtractPlugin(zipPath string, pluginDir string) error {
	return extractPlugin(zipPath, pluginDir, c.logger)
}

// extractPlugin 解压插件 zip 包到目标目录
// 包级函数：商城安装与本地导入共用同一套解压/防护逻辑
func extractPlugin(zipPath string, pluginDir string, logger *utils.Logger) error {
	logger.Infof("[Marketplace] Extracting %s to %s", filepath.Base(zipPath), pluginDir)

	reader, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("打开 zip 文件失败: %w", err)
	}
	defer reader.Close()

	// 预扫描：累计解压总大小，超过上限直接拒绝，避免解压过程中途失败留下半成品
	var totalSize uint64
	for _, file := range reader.File {
		if file.FileInfo().IsDir() {
			continue
		}
		// 单文件声明大小超过上限，直接拒绝整个包
		if file.UncompressedSize64 > maxZipEntrySize {
			return fmt.Errorf("zip 内文件 %s 声明大小 %d 字节超过单文件上限 %d 字节，拒绝解压",
				file.Name, file.UncompressedSize64, maxZipEntrySize)
		}
		totalSize += file.UncompressedSize64
		if totalSize > maxZipTotalSize {
			return fmt.Errorf("zip 包解压总大小 %d 字节超过上限 %d 字节，疑似 zip bomb，拒绝解压",
				totalSize, maxZipTotalSize)
		}
	}

	// 确保目标目录存在
	if err := os.MkdirAll(pluginDir, 0755); err != nil {
		return fmt.Errorf("创建插件目录失败: %w", err)
	}

	for _, file := range reader.File {
		// 安全检查：防止路径穿越攻击
		targetPath := filepath.Join(pluginDir, file.Name)
		if !strings.HasPrefix(filepath.Clean(targetPath), filepath.Clean(pluginDir)+string(os.PathSeparator)) {
			logger.Warnf("[Marketplace] 跳过可疑路径: %s", file.Name)
			continue
		}

		if file.FileInfo().IsDir() {
			os.MkdirAll(targetPath, 0755)
			continue
		}

		// 确保父目录存在
		if err := os.MkdirAll(filepath.Dir(targetPath), 0755); err != nil {
			return fmt.Errorf("创建目录失败 %s: %w", filepath.Dir(targetPath), err)
		}

		// 解压文件
		srcFile, err := file.Open()
		if err != nil {
			return fmt.Errorf("打开 zip 内文件 %s 失败: %w", file.Name, err)
		}

		dstFile, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, file.Mode())
		if err != nil {
			srcFile.Close()
			return fmt.Errorf("创建目标文件 %s 失败: %w", targetPath, err)
		}

		// 防御性限制：即使声明大小被伪造，实际解压也限制在单文件上限内
		// （io.LimitReader 读取超过限制的字节时 io.Copy 返回 ErrInvalidWrite）
		written, err := io.Copy(dstFile, io.LimitReader(srcFile, maxZipEntrySize+1))
		srcFile.Close()
		dstFile.Close()

		if err != nil {
			return fmt.Errorf("解压文件 %s 失败: %w", file.Name, err)
		}
		if written > maxZipEntrySize {
			return fmt.Errorf("解压文件 %s 超过单文件上限 %d 字节", file.Name, maxZipEntrySize)
		}
	}

	logger.Infof("[Marketplace] Extracted %d files to %s", len(reader.File), pluginDir)
	return nil
}

// ==================== 原子性解压 ====================

// 备份旧版本 rename 的重试参数（Windows 顽固文件锁兜底，实测杀软扫描可锁 5s 以上）：
// 指数退避 200ms 起每次 ×2 封顶 2s，12 轮总等待约 19s，叠加每轮 recover 清杀耗时，
// 实际容忍窗口超过 20s，足够覆盖杀毒软件扫描 17MB 级插件 exe + 模型目录的长时锁
const (
	backupRenameAttempts    = 12
	backupRenameBaseBackoff = 200 * time.Millisecond
)

// ExtractPluginAtomic 原子性解压：先解压到临时目录，校验通过后再移到正式目录（客户端方法，委托包级函数）
// 返回值 warning 非空表示本次安装走了降级路径（如原地覆盖，无 .bak 回滚点），需提示用户。
func (c *MarketplaceClient) ExtractPluginAtomic(zipPath string, pluginDir string) (string, error) {
	return extractPluginAtomicWithRecoverResult(zipPath, pluginDir, c.logger, nil)
}

// extractPluginAtomic 原子性解压：先解压到临时目录，校验通过后再移到正式目录
// 包级函数：商城安装与本地导入共用；避免下载中断或 zip 损坏导致的 registry 与文件不一致
func extractPluginAtomic(zipPath string, pluginDir string, logger *utils.Logger) error {
	_, err := extractPluginAtomicWithRecoverResult(zipPath, pluginDir, logger, nil)
	return err
}

// extractPluginAtomicWithRecover 原子性解压（备份 rename 带恢复钩子）。
// recoverFn 在备份 rename 每轮重试失败时被调用——本地导入传"按镜像名再强杀一次
// 残留插件进程"，商城路径传 nil；备份 rename 彻底失败时降级为就地逐文件覆盖。
func extractPluginAtomicWithRecover(zipPath string, pluginDir string, logger *utils.Logger, recoverFn func()) error {
	_, err := extractPluginAtomicWithRecoverResult(zipPath, pluginDir, logger, recoverFn)
	return err
}

// extractPluginAtomicWithRecoverResult 原子性解压，额外返回降级 warning（P2-2）。
// warning 仅在「备份 rename 彻底失败 → 就地覆盖」时非空：本次升级没有 .bak 回滚点，
// 必须回传 UI 显式告知，不能只写日志。
func extractPluginAtomicWithRecoverResult(zipPath string, pluginDir string, logger *utils.Logger, recoverFn func()) (string, error) {
	logger.Infof("[Marketplace] Atomic extracting %s to %s", filepath.Base(zipPath), pluginDir)

	// 1. 创建临时目录
	tmpDir := pluginDir + ".tmp"
	if err := removeDirRetry(tmpDir, 3, 300*time.Millisecond); err != nil {
		return "", fmt.Errorf("清理旧的临时目录失败: %w", err)
	}

	// 2. 解压到临时目录
	if err := extractPlugin(zipPath, tmpDir, logger); err != nil {
		os.RemoveAll(tmpDir)
		return "", fmt.Errorf("解压到临时目录失败: %w", err)
	}

	// 3. 校验必要文件（plugin.json 必须存在）
	manifestPath := filepath.Join(tmpDir, "plugin.json")
	if _, err := os.Stat(manifestPath); os.IsNotExist(err) {
		os.RemoveAll(tmpDir)
		return "", fmt.Errorf("解压后缺少 plugin.json，安装拒绝")
	}

	// 4. 备份旧版本（如果存在）。
	// Windows 下旧插件进程退出/杀毒软件扫描可能长时间占用目录（实测超 5 秒），
	// rename 立即执行会报 Access denied。三层防线根治（本地导入截图插件
	// v0.1.4→v0.1.6 间歇性 Access denied 的场景）：
	//   a. recoverFn：每轮重试失败后再强杀一次残留插件进程，句柄可能在重试间隙释放
	//   b. 指数退避重试（backupRenameAttempts × backupRenameBaseBackoff），覆盖杀软长时扫描
	//   c. 彻底失败降级就地覆盖：逐文件复制只依赖文件写句柄，对目录级只读锁
	//      （资源管理器/搜索索引/杀软扫描句柄）免疫；exe 已被反复强杀，覆盖写通常可成功
	if info, err := os.Stat(pluginDir); err == nil && info.IsDir() {
		backupDir := pluginDir + ".bak"
		if err := removeDirRetry(backupDir, 3, 300*time.Millisecond); err != nil {
			os.RemoveAll(tmpDir)
			return "", fmt.Errorf("清理旧备份目录失败: %w", err)
		}
		if err := renameDirRetryWithRecover(pluginDir, backupDir, backupRenameAttempts, backupRenameBaseBackoff, recoverFn); err != nil {
			// 就地覆盖升级：旧目录移不走就不移了，直接把新包内容逐文件覆盖进去。
			// 旧目录中新包没有的文件（用户数据、运行时依赖）原地保留，等效于
			// restorePluginUserData 的迁移语义；本次升级无 .bak 回滚，可接受
			//（升级本身成功即无需回滚，彻底失败时旧文件也仍在原位未损失）。
			logger.Warnf("[Marketplace] Backup rename failed after %d retries (%v), falling back to in-place overwrite", backupRenameAttempts, err)
			if copyErr := copyDirContents(tmpDir, pluginDir); copyErr == nil {
				removeDirRetry(tmpDir, 3, 300*time.Millisecond)
				logger.Warnf("[Marketplace] In-place overwrite upgrade complete: %s (no .bak rollback for this upgrade)", pluginDir)
				return "本次升级为原地覆盖（旧版本目录被占用，无法生成备份），没有 .bak 回滚点，升级后无法自动回滚", nil
			}
			logger.Errorf("[Marketplace] In-place overwrite also failed, aborting upgrade")
			os.RemoveAll(tmpDir)
			return "", fmt.Errorf("备份旧版本失败: %w（旧版本目录被其他程序长期占用；常见原因：杀毒软件正在扫描插件文件、或旧插件进程未完全退出。请稍候重试，若仍失败请重启主程序后再导入）", err)
		}
		logger.Infof("[Marketplace] Backed up old version to %s", backupDir)
	}

	// 5. 原子替换：将临时目录 rename 为正式目录
	if err := renameDirRetry(tmpDir, pluginDir, 15, 500*time.Millisecond); err != nil {
		// Windows 下杀毒软件/搜索服务可能长时间占用新解压文件句柄，rename 目录持续失败
		// （Access denied）。降级方案：逐文件复制到目标目录（读取不依赖目录移动句柄），
		// 成功后清理临时目录，保证安装可用而非直接失败。
		if copyErr := copyDirContents(tmpDir, pluginDir); copyErr == nil {
			removeDirRetry(tmpDir, 3, 300*time.Millisecond)
			logger.Warnf("[Marketplace] Atomic rename failed (%v), fell back to directory copy: %s", err, pluginDir)
			return "", nil
		}
		// 恢复备份
		backupDir := pluginDir + ".bak"
		if _, statErr := os.Stat(backupDir); statErr == nil {
			os.Rename(backupDir, pluginDir)
		}
		removeDirRetry(tmpDir, 3, 300*time.Millisecond)
		return "", fmt.Errorf("原子替换失败: %w", err)
	}

	logger.Infof("[Marketplace] Atomic extraction complete: %s", pluginDir)
	return "", nil
}

// removeDirRetry 删除目录并重试（Windows 文件锁/杀软扫描可能短暂占用目录）
func removeDirRetry(path string, attempts int, backoff time.Duration) error {
	var lastErr error
	for i := 1; i <= attempts; i++ {
		if err := os.RemoveAll(path); err == nil {
			return nil
		} else {
			lastErr = err
			time.Sleep(backoff)
		}
	}
	return lastErr
}

// renameDirRetry 重命名目录并重试（Windows 文件锁/杀软扫描可能短暂占用目录）
func renameDirRetry(oldPath, newPath string, attempts int, backoff time.Duration) error {
	var lastErr error
	for i := 1; i <= attempts; i++ {
		if err := os.Rename(oldPath, newPath); err == nil {
			return nil
		} else {
			lastErr = err
			time.Sleep(backoff)
		}
	}
	return lastErr
}

// renameDirRetryWithRecover 带恢复钩子的目录重命名重试（Windows 顽固文件锁兜底）。
// 与 renameDirRetry 的区别：
//  1. 每轮 rename 失败先调用 recoverFn（典型动作：按镜像名再强杀一次残留插件进程）
//     再进入退避等待——主动清杀比纯等待更可靠，句柄可能在重试间隙释放
//  2. 指数退避（baseBackoff 起 ×2 递增，封顶 2s），总等待窗口远大于固定间隔，
//     覆盖杀毒软件扫描新文件动辄数十秒的长时锁
func renameDirRetryWithRecover(oldPath, newPath string, attempts int, baseBackoff time.Duration, recoverFn func()) error {
	var lastErr error
	backoff := baseBackoff
	for i := 1; i <= attempts; i++ {
		if err := os.Rename(oldPath, newPath); err == nil {
			return nil
		} else {
			lastErr = err
		}
		if recoverFn != nil {
			recoverFn()
		}
		if i == attempts {
			break
		}
		time.Sleep(backoff)
		backoff *= 2
		if backoff > 2*time.Second {
			backoff = 2 * time.Second
		}
	}
	return lastErr
}

// copyDirContents 递归复制 src 目录内容到 dst（dst 需为不存在或空目录）。
// 作为 Windows 下目录 rename 失败（源被占用导致 Access denied）时的降级方案：
// 逐文件复制只依赖文件读句柄，不要求整目录可移动，容忍杀软扫描期间的部分占用。
func copyDirContents(src, dst string) error {
	if err := os.MkdirAll(dst, 0755); err != nil {
		return fmt.Errorf("创建目标目录失败: %w", err)
	}
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, relErr := filepath.Rel(src, path)
		if relErr != nil {
			return relErr
		}
		if rel == "." {
			return nil
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, info.Mode())
		}
		// 复制文件：读源 → 写目标（保留权限位）
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		return os.WriteFile(target, data, info.Mode())
	})
}

// ==================== 安装降级提示（P2-2） ====================

// installWarningTTL 提示有效期：避免前端未消费的旧提示在很久之后误弹给用户
const installWarningTTL = 10 * time.Minute

// installWarning 待前端消费的安装/升级降级提示
type installWarning struct {
	message string
	at      time.Time
}

// setInstallWarning 记录降级提示（安装/升级完全成功后调用，由前端主动消费）
func (m *Manager) setInstallWarning(pluginID, message string) {
	if pluginID == "" || message == "" {
		return
	}
	m.installWarningMu.Lock()
	m.installWarnings[pluginID] = installWarning{message: message, at: time.Now()}
	m.installWarningMu.Unlock()
}

// ConsumeInstallWarning 取出并清除指定插件的降级提示（一次性消费，过期返回空）
func (m *Manager) ConsumeInstallWarning(pluginID string) string {
	m.installWarningMu.Lock()
	defer m.installWarningMu.Unlock()
	w, ok := m.installWarnings[pluginID]
	if !ok {
		return ""
	}
	delete(m.installWarnings, pluginID)
	if time.Since(w.at) > installWarningTTL {
		return ""
	}
	return w.message
}
