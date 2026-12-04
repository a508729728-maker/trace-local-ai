package kernel

// LanceDB 依赖运行时自动升级器（主程序侧）
//
// 背景：vector 插件进程经 FFI 加载 lancedb_go.dll（211MB 原生库）后，Windows 文件锁
// 使插件自身无法覆盖升级；存量旧版插件（0.3.33）升级链路缺失，旧 dll 缺少表清理导出，
// LanceDB 只追加存储产生的冗余数据无人回收（线上单机膨胀至 544GB 事故）。
//
// 关键事实：该 dll 只被插件子进程加载，主程序进程未持有句柄——主程序具备完整的
// 文件操作能力。因此由主程序后台协程完成「查版本 → 下载 → 停插件（释放文件锁）→
// 替换文件 → 重启插件」全链路，全程软件内自动完成：客户零操作、零感知
//（唯一影响是 vector 插件秒级重启，索引构建有断点续传）。
//
// 升级源优先级：
//  1. 插件已下载好的 pending 包（新版插件 dll 被锁时落 .pending 等待交换）——免下载直接交换
//  2. 主程序自查商城版本并下载——覆盖旧版插件（无 pending 机制）场景；
//     dll 缺失时不介入（插件自身首次下载逻辑负责，下载即最新，避免双下载竞态）
//
// 任何失败仅记日志、下轮静默重试，绝不影响主流程与用户体验。

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
)

const (
	lanceDBDepPluginID    = plugin.PluginIDVector
	lanceDBDepDLLName     = "lancedb_go.dll"
	lanceDBDepVersionFile = "lancedb_go.version"

	// 与 vector 插件侧 LanceDBDownloadSources 保持一致的商城依赖包地址
	lanceDBDepAPIBase = "https://chajian.hechugui.top/api/deps/lancedb-go-windows-x64"

	// 211MB 级原生库，10MB 阈值过滤残缺文件与错误响应页
	lanceDBDepMinDLLSize int64 = 10 * 1024 * 1024

	lanceDBStartupDelay  time.Duration = 2 * time.Minute  // 启动延迟：等插件完成启动与首轮业务恢复
	lanceDBCheckInterval time.Duration = 6 * time.Hour    // 常驻轮询周期（仅轻量 GET 版本号）
	lanceDBPendingSettle time.Duration = 30 * time.Second // pending 写入稳定窗口（防写中途误取）
	lanceDBDownloadLimit time.Duration = 30 * time.Minute // zip 下载超时（45MB 级，弱网兜底）
)

// startLanceDBDepUpgrader 启动 LanceDB 依赖自动升级协程（仅启动期调用一次）
func (k *Kernel) startLanceDBDepUpgrader() {
	go k.runLanceDBDepUpgrader()
}

// runLanceDBDepUpgrader 常驻轮询：启动延迟后首查，此后按固定周期复查
func (k *Kernel) runLanceDBDepUpgrader() {
	defer func() {
		if r := recover(); r != nil {
			k.logger.Errorf("[LanceDBUpgrader] panicked: %v", r)
		}
	}()

	select {
	case <-k.ctx.Done():
		return
	case <-time.After(lanceDBStartupDelay):
	}

	k.logger.Info("[LanceDBUpgrader] runtime dependency auto-upgrader started")
	k.warnLegacyVectorPluginDir()
	ticker := time.NewTicker(lanceDBCheckInterval)
	defer ticker.Stop()
	for {
		k.checkAndUpgradeLanceDBDep()
		select {
		case <-k.ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// warnLegacyVectorPluginDir 检测历史遗留的 plugins/vector 目录（启动时一次）。
// 商城安装后的运行目录是 plugins/<数字ID>，旧版本按工厂 id 建的 plugins/vector
// 不会被现行卸载逻辑清理；其中可能残留旧模型/runtime_cache，既占空间又容易被
// 误当成生效目录。这里只做非破坏式告警：确认无引用后由用户自行备份删除，
// 绝不自动删用户数据。
func (k *Kernel) warnLegacyVectorPluginDir() {
	pm := k.pluginManager
	if pm == nil {
		return
	}
	activeID, ok := resolveLanceDBDepPluginID(pm)
	if !ok || activeID == lanceDBDepPluginID {
		return
	}
	legacyDir := filepath.Join(pm.GetPluginsDir(), lanceDBDepPluginID)
	info, err := os.Stat(legacyDir)
	if err != nil || !info.IsDir() {
		return
	}
	var files int
	var size int64
	_ = filepath.WalkDir(legacyDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if fi, statErr := d.Info(); statErr == nil {
			files++
			size += fi.Size()
		}
		return nil
	})
	k.logger.Warnf("[Plugin] legacy plugin dir detected: %s (active=%s, %d files, %.1f MB); it is not in use, back it up and delete manually after confirming no referenced models",
		legacyDir, activeID, files, float64(size)/(1024*1024))
}

// checkAndUpgradeLanceDBDep 单轮检查与升级（幂等，失败静默留待下轮）
func (k *Kernel) checkAndUpgradeLanceDBDep() {
	defer func() {
		if r := recover(); r != nil {
			k.logger.Errorf("[LanceDBUpgrader] check panicked: %v", r)
		}
	}()

	pm := k.pluginManager
	if pm == nil {
		return
	}
	// 解析运行期注册键：商城安装后 ID 是商店行 id（如 "4"），内部工厂 id 才是 "vector"。
	// 历史实现直接把 "vector" 当目录名，导致 dll 路径指向残留旧目录，
	// GetPlugin 能解析但文件路径不存在 → 升级器每轮首行即 return，dll 永不升级。
	pluginID, ok := resolveLanceDBDepPluginID(pm)
	if !ok {
		return // vector 插件未安装，无需升级
	}

	pluginDir := filepath.Join(pm.GetPluginsDir(), pluginID)
	dllPath := filepath.Join(pluginDir, lanceDBDepDLLName)
	versionPath := filepath.Join(pluginDir, lanceDBDepVersionFile)
	pendingPath := dllPath + ".pending"

	// 升级源 1：插件已下载好的 pending 包——稳定校验（≥10MB 且一个窗口期大小不变）后免下载直接交换
	if st, err := os.Stat(pendingPath); err == nil && st.Size() >= lanceDBDepMinDLLSize {
		select {
		case <-k.ctx.Done():
			return
		case <-time.After(lanceDBPendingSettle):
		}
		if st2, err := os.Stat(pendingPath); err == nil && st2.Size() == st.Size() {
			k.swapLanceDBDLL(pm, pluginID, pendingPath, dllPath, versionPath, "")
			return
		}
		k.logger.Warnf("[LanceDBUpgrader] pending dll unstable (size=%d), skip this round", st.Size())
		return
	}

	// 升级源 2：主程序自查商城版本。dll 缺失/残缺时不介入（插件自身首次下载逻辑负责）
	if st, err := os.Stat(dllPath); err != nil || st.Size() < lanceDBDepMinDLLSize {
		k.logger.Debugf("[LanceDBUpgrader] skip: dll missing or incomplete (%s), plugin will download on demand", dllPath)
		return
	}
	installed := readLanceDBDepVersion(versionPath)
	latest, err := fetchLanceDBDepLatest()
	if err != nil {
		k.logger.Debugf("[LanceDBUpgrader] fetch latest version failed (retry next round): %v", err)
		return
	}
	// 版本记录缺失时做校正性升级（历史版本可能从未写 version 文件），收敛后不再触发
	if installed != "" && !lanceDBDepVersionGreater(latest, installed) {
		// 显式记录"已是最新"，便于确认升级链路是否真的跑通（排查 lacks cleanup_old_versions 时关键）
		k.logger.Debugf("[LanceDBUpgrader] up to date: installed=%s latest=%s (%s)", installed, latest, dllPath)
		return // 已是最新
	}
	k.logger.Infof("[LanceDBUpgrader] upgrade needed: installed=%q latest=%s, downloading...", installed, latest)

	newDLL, err := k.downloadLanceDBDep()
	if err != nil {
		k.logger.Warnf("[LanceDBUpgrader] download failed (retry next round): %v", err)
		return
	}
	defer os.Remove(newDLL)

	k.swapLanceDBDLL(pm, pluginID, newDLL, dllPath, versionPath, latest)
}

// resolveLanceDBDepPluginID 返回 vector 插件当前在注册表中的权威键。
// 优先按内部工厂 id（"vector"）解析；解析不到时按目录内 plugin.json 兜底探测，
// 避免"注册表未就绪/别名缺失"直接放弃升级。
func resolveLanceDBDepPluginID(pm *plugin.Manager) (string, bool) {
	if entry, err := pm.GetPlugin(lanceDBDepPluginID); err == nil && entry.Plugin != nil {
		return entry.Plugin.ID(), true
	}
	pluginsDir := pm.GetPluginsDir()
	entries, err := os.ReadDir(pluginsDir)
	if err != nil {
		return "", false
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(pluginsDir, e.Name(), lanceDBDepDLLName)); err != nil {
			continue
		}
		if _, err := pm.GetPlugin(e.Name()); err == nil {
			return e.Name(), true
		}
	}
	return "", false
}

// swapLanceDBDLL 交换核心：停插件（释放 dll 文件锁）→ 替换文件 → 记录版本 → 重启插件。
// src 为待安装的新 dll（pending 或临时下载文件）；dstVersion 为空时优先采用
// 插件写入的 version.pending，避免主程序与插件对版本号的认知不一致。
func (k *Kernel) swapLanceDBDLL(pm *plugin.Manager, pluginID, src, dllPath, versionPath, dstVersion string) {
	// 应用退出中不再动作：dll/pending 留待下次启动继续，保证原子性
	select {
	case <-k.ctx.Done():
		return
	default:
	}

	// 1. 优雅停止插件：Stop 语义含 RPC stop → 进程退出/强杀，返回即文件锁已释放；
	//    插件非运行态时幂等成功（dll 本就未锁，直接替换）。
	//    必须走 StopLoadedPlugin（置 stopRequested 防 watchdog 竞态拉起），严禁强杀
	if err := pm.StopLoadedPlugin(pluginID); err != nil {
		k.logger.Warnf("[LanceDBUpgrader] stop vector plugin failed (retry next round): %v", err)
		return
	}

	// 2. 删旧 dll（进程刚退出句柄释放可能有延迟，短重试一次）
	if err := removeWithRetry(dllPath); err != nil {
		k.logger.Warnf("[LanceDBUpgrader] remove old dll failed (retry next round): %v", err)
		k.restartVectorPlugin(pm, pluginID)
		return
	}

	// 3. 安装新 dll：同目录临时名 → rename（同盘原子），失败不影响旧版可用性以外的状态
	tmpDst := dllPath + ".upgrading"
	if err := copyFile(src, tmpDst); err != nil {
		k.logger.Warnf("[LanceDBUpgrader] stage new dll failed: %v", err)
		k.restartVectorPlugin(pm, pluginID)
		return
	}
	if err := os.Rename(tmpDst, dllPath); err != nil {
		k.logger.Warnf("[LanceDBUpgrader] install new dll failed: %v", err)
		os.Remove(tmpDst)
		k.restartVectorPlugin(pm, pluginID)
		return
	}

	// 4. 版本记录：优先交换插件写入的 version.pending，其次主程序已知版本。
	//    必须在 dll 落地成功之后写（顺序反了会导致「版本已记录但 dll 仍是旧版」的死锁）
	installed := dstVersion
	pendingVersion := versionPath + ".pending"
	if data, err := os.ReadFile(pendingVersion); err == nil && strings.TrimSpace(string(data)) != "" {
		installed = strings.TrimSpace(string(data))
		os.Remove(pendingVersion)
	}
	if installed != "" {
		_ = os.WriteFile(versionPath, []byte(installed), 0644)
	}

	// 5. 重启插件（vector 停止期间业务请求短暂失败，秒级恢复；重建任务断点续传）
	k.restartVectorPlugin(pm, pluginID)
	k.logger.Infof("[LanceDBUpgrader] LanceDB runtime upgraded to %s, vector plugin restarted", installed)
}

// restartVectorPlugin 重启 vector 插件；失败时依赖崩溃自愈/巡检兜底，仅记日志
func (k *Kernel) restartVectorPlugin(pm *plugin.Manager, pluginID string) {
	if err := pm.StartLoadedPluginWithSource(pluginID, plugin.StartSourceCrashRecovery); err != nil {
		k.logger.Errorf("[LanceDBUpgrader] restart vector plugin failed (watchdog will recover): %v", err)
	}
}

// downloadLanceDBDep 下载商城依赖 zip 到临时目录并解出 dll，返回临时 dll 路径
func (k *Kernel) downloadLanceDBDep() (string, error) {
	tmpZip := filepath.Join(os.TempDir(), "lancedb_go_host_upgrade.zip")
	defer os.Remove(tmpZip)

	client := &http.Client{Timeout: lanceDBDownloadLimit}
	resp, err := client.Get(lanceDBDepAPIBase)
	if err != nil {
		return "", fmt.Errorf("download zip: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download zip: status %d", resp.StatusCode)
	}

	f, err := os.Create(tmpZip)
	if err != nil {
		return "", fmt.Errorf("create tmp zip: %w", err)
	}
	written, err := io.Copy(f, resp.Body)
	f.Close()
	if err != nil {
		return "", fmt.Errorf("save tmp zip: %w", err)
	}
	if written < 1024*1024 {
		return "", fmt.Errorf("downloaded zip too small (%d bytes), likely an error page", written)
	}
	k.logger.Infof("[LanceDBUpgrader] dependency zip downloaded: %.1f MB", float64(written)/1024/1024)

	r, err := zip.OpenReader(tmpZip)
	if err != nil {
		return "", fmt.Errorf("open zip: %w", err)
	}
	defer r.Close()

	for _, entry := range r.File {
		if entry.FileInfo().IsDir() || !strings.EqualFold(filepath.Base(entry.Name), lanceDBDepDLLName) {
			continue
		}
		rc, err := entry.Open()
		if err != nil {
			return "", fmt.Errorf("open zip entry: %w", err)
		}
		outPath := filepath.Join(os.TempDir(), fmt.Sprintf("lancedb_go_host_%d.dll", time.Now().UnixNano()))
		out, err := os.Create(outPath)
		if err != nil {
			rc.Close()
			return "", fmt.Errorf("create tmp dll: %w", err)
		}
		size, copyErr := io.Copy(out, rc)
		out.Close()
		rc.Close()
		if copyErr != nil {
			os.Remove(outPath)
			return "", fmt.Errorf("extract dll: %w", copyErr)
		}
		if size < lanceDBDepMinDLLSize {
			os.Remove(outPath)
			return "", fmt.Errorf("extracted dll too small (%d bytes), possibly corrupted", size)
		}
		k.logger.Infof("[LanceDBUpgrader] dll extracted from zip entry: %s (%.1f MB)", entry.Name, float64(size)/1024/1024)

		// 诊断性验证：LoadLibrary 提前发现损坏/位数不匹配（验证后立即释放，不常驻）
		handle, loadErr := syscall.LoadLibrary(outPath)
		if loadErr != nil {
			os.Remove(outPath)
			return "", fmt.Errorf("dll load check failed (corrupted or wrong arch): %w", loadErr)
		}
		syscall.FreeLibrary(handle)
		return outPath, nil
	}
	return "", fmt.Errorf("lancedb_go.dll not found in zip (entries: %d)", len(r.File))
}

// fetchLanceDBDepLatest 查询商城依赖包最新版本
func fetchLanceDBDepLatest() (string, error) {
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Get(lanceDBDepAPIBase + "/latest")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("latest check: status %d", resp.StatusCode)
	}
	var payload struct {
		Success bool `json:"success"`
		Data    struct {
			Version string `json:"version"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return "", err
	}
	if !payload.Success || payload.Data.Version == "" {
		return "", fmt.Errorf("latest check: invalid response")
	}
	return payload.Data.Version, nil
}

// readLanceDBDepVersion 读取本地已安装版本记录（缺失/不可读返回 ""）
func readLanceDBDepVersion(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// lanceDBDepVersionGreater 语义化版本比较（x.y.z 简化，容忍 v 前缀）：a > b 返回 true
func lanceDBDepVersionGreater(a, b string) bool {
	pa := strings.Split(strings.TrimPrefix(a, "v"), ".")
	pb := strings.Split(strings.TrimPrefix(b, "v"), ".")
	for i := 0; i < 3; i++ {
		va, vb := 0, 0
		if i < len(pa) {
			va, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			vb, _ = strconv.Atoi(pb[i])
		}
		if va != vb {
			return va > vb
		}
	}
	return false
}

// removeWithRetry 删除文件（Windows 句柄释放可能有延迟，短重试一次）
func removeWithRetry(path string) error {
	if err := os.Remove(path); err == nil {
		return nil
	}
	time.Sleep(500 * time.Millisecond)
	return os.Remove(path)
}

// copyFile 复制文件（源 → 目标，写后刷盘）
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
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
