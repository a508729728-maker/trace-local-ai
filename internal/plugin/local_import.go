package plugin

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	pkgerrors "github.com/a508729728-maker/trace-local-ai/internal/errors"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// validPluginIDPattern 插件 ID 白名单：仅允许字母数字、下划线、中划线。
// 防止 plugin.json 中的 id 携带路径分隔符/绝对路径导致安装目录穿越（C-1）。
var validPluginIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

// validatePluginID 校验插件 ID 合法性（拒绝空值与非白名单字符）
func validatePluginID(id string) error {
	if id == "" {
		return fmt.Errorf("插件 id 不能为空")
	}
	if !validPluginIDPattern.MatchString(id) {
		return fmt.Errorf("非法插件 id %q: 仅允许字母、数字、下划线、中划线", id)
	}
	return nil
}

// isSafeRelativeSubpath 校验 sub 是否为 base 目录内的相对路径（拒绝绝对路径与 .. 穿越）。
// 用于校验 plugin.json 中 binary 等"zip 内相对路径"字段，防御解压后加载阶段的路径逃逸。
func isSafeRelativeSubpath(base, sub string) bool {
	if sub == "" || filepath.IsAbs(sub) {
		return false
	}
	clean := filepath.Clean(filepath.Join(base, sub))
	if clean == base {
		return true
	}
	return strings.HasPrefix(clean, base+string(os.PathSeparator))
}

// localManifest zip 内 plugin.json 的最小结构（本地导入只需 id / version / binary / SDK 声明 / 变体）
type localManifest struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Version       string `json:"version"`
	Binary        string `json:"binary"`
	MinSDKVersion string `json:"min_sdk_version"`
	SDKVersion    string `json:"sdk_version"`
	// Variant 分发包变体（full/lite）；历史包未声明时由 zip 条目探测判定
	Variant string `json:"variant,omitempty"`

	// 以下为解析期探测结果，不参与 JSON 编解码
	variantDeclared bool // plugin.json 是否显式声明了 variant
	hasFullAssets   bool // zip 内是否含全量版内置资产
}

// effectiveVariant 目标包的实际变体：显式声明优先，否则按 zip 内是否含全量版资产探测。
func (m *localManifest) effectiveVariant() string {
	if m.variantDeclared {
		return normalizeVariant(m.Variant)
	}
	if m.hasFullAssets {
		return VariantFull
	}
	return VariantLite
}

// compareVersionStrings 比较两个点分版本号（忽略 v/V 前缀，按 "." 分段数值比较，缺段补 0）。
// 返回 1 表示 a 更新，-1 表示 a 更旧，0 表示等价。
// 非数字后缀（如 "0.3.0-beta"）按数字前缀截断参与比较，仅满足常规版本判断，不做完整 semver 语义。
func compareVersionStrings(a, b string) int {
	normalize := func(s string) []int {
		s = strings.ToLower(strings.TrimSpace(s))
		s = strings.TrimPrefix(s, "v")
		nums := make([]int, 0, 4)
		for _, p := range strings.Split(s, ".") {
			end := 0
			for end < len(p) && p[end] >= '0' && p[end] <= '9' {
				end++
			}
			n := 0
			if end > 0 {
				n, _ = strconv.Atoi(p[:end])
			}
			nums = append(nums, n)
		}
		return nums
	}
	na, nb := normalize(a), normalize(b)
	maxLen := len(na)
	if len(nb) > maxLen {
		maxLen = len(nb)
	}
	for i := 0; i < maxLen; i++ {
		var va, vb int
		if i < len(na) {
			va = na[i]
		}
		if i < len(nb) {
			vb = nb[i]
		}
		if va != vb {
			if va > vb {
				return 1
			}
			return -1
		}
	}
	return 0
}

// InstallFromLocalZip 从本地 zip 文件导入安装插件（测试版功能，正式版构建下返回友好错误）。
// 与商城安装共用同一套原子解压/注册/加载流程，但跳过云端下载与签名校验：
//  1. 读取 zip 内 plugin.json 得到插件 id
//  2. 未安装则全新安装；已安装则按版本号比较后原地升级（不卸载、保留用户数据）
//  3. 原子解压到 plugins/<id>/（.tmp → 校验 plugin.json → 原子替换）
//  4. 对齐注册键（zip 内 id 与目录名不一致时保留 internal_id）
//  5. 注册为远程插件（进程隔离）+ 加载（不自动启动）
//
// 返回插件注册键（供前端安装完成后检测并恢复卸载时留存的数据）。
func (m *Manager) InstallFromLocalZip(zipPath string) (installedID string, err error) {
	// 统一失败日志 + 错误码翻译层（对齐 installFromMarketplace 样板）：
	// 内部操作失败（解压/保存配置/注册/加载等）的技术细节只入日志，返回前端统一为
	// 错误码 10107（ErrPluginInstallFail）对应的用户可读消息；已通过 NewUserFacing
	// 标记的可读业务错误（正式版限制、已安装、zip 包内容不合规）保持原样透传。
	defer func() {
		if err != nil {
			m.logger.Errorf("[LocalImport] Import failed: %v", err)
			if !pkgerrors.IsUserFacing(err) {
				code := pkgerrors.ErrPluginInstallFail
				err = pkgerrors.WrapWithCode(fmt.Errorf("%s", pkgerrors.ErrorMessage(code)), code)
			}
		}
	}()

	if !LocalImportEnabled {
		return "", pkgerrors.NewUserFacing(fmt.Errorf("当前为正式版，本地导入插件功能未开放"))
	}

	// BIZ-005：本地导入与商城安装共用 installMu，避免同一插件目录被并发原子替换/删除。
	if !m.installMu.TryLock() {
		return "", pkgerrors.NewUserFacing(fmt.Errorf("已有插件正在安装或升级，请稍候再试"))
	}
	defer m.installMu.Unlock()

	// 1. 读取 zip 内 plugin.json，得到插件 id
	manifest, err := readLocalZipManifest(zipPath)
	if err != nil {
		return "", err
	}
	if manifest.ID == "" {
		return "", pkgerrors.NewUserFacing(fmt.Errorf("zip 中 plugin.json 缺少必填字段: id"))
	}
	pluginID := manifest.ID
	// 安全校验：拒绝 pluginID 携带路径分隔符/绝对路径（目录穿越 C-1）
	if verr := validatePluginID(pluginID); verr != nil {
		return "", pkgerrors.NewUserFacing(verr)
	}
	// 防御性校验 zip 内声明的 binary 相对路径：必须位于插件目录内，
	// 防止加载阶段（locatePluginBinary）拼接出逃逸路径
	if manifest.Binary != "" && !isSafeRelativeSubpath(pluginID, manifest.Binary) {
		return "", pkgerrors.NewUserFacing(fmt.Errorf("zip 中 plugin.json 的 binary 字段非法: %q", manifest.Binary))
	}
	// P3-9c：导入前先协商宿主 SDK 兼容性（插件要求高于宿主 SDK 时拒绝，避免不兼容插件入库）
	if err := checkPluginSDKCompatibility(manifest.MinSDKVersion); err != nil {
		return "", err
	}
	m.logger.Infof("[LocalImport] Importing plugin %s from %s", pluginID, filepath.Base(zipPath))

	// 2. 已安装识别：优先按插件 id 命中；id 未命中时按插件名兜底识别以商城行 id 注册的
	// 同源条目——否则同一插件会被装成第二个条目（全量版与轻量版各占一条，或重复注册）。
	entry, registered := m.registry.Get(pluginID)
	if !registered && manifest.Name != "" {
		if byName := m.findInstalledEntry("", manifest.Name); byName != nil {
			// 2.1 变体互斥：全量版与轻量版只能二选一
			if err := m.checkVariantConflictAgainst(byName, manifest.effectiveVariant()); err != nil {
				return "", err
			}
			// 同源但注册键不同：拒绝二次登记，要求先卸载（避免插件列表出现两个同名条目）
			return "", pkgerrors.NewUserFacing(fmt.Errorf(
				"本地已安装同一插件（登记键 %s），请先卸载现有版本后再导入",
				byName.Plugin.ID()))
		}
	}

	// 2.2 同 id 已安装：变体互斥 → 版本比较原地升级（不卸载、保留用户数据）
	if registered {
		// 直接覆盖会把两个变体的模型/运行时混进同一插件目录（全量版资产残留 / 轻量版缺模型），
		// 且商城侧会把另一变体判定为「未安装」
		if err := m.checkVariantConflictAgainst(entry, manifest.effectiveVariant()); err != nil {
			return "", err
		}
		if err := m.upgradeLocalPlugin(entry, manifest, zipPath); err != nil {
			return "", err
		}
		return entry.Plugin.ID(), nil // 升级沿用旧注册键
	}

	// 3. 兜底强杀残留插件进程：registry 状态可能与真实进程脱管（主程序异常退出后
	// 子进程残留、上次升级中断等），State ≠ Running 会让安装流程跳过正常停止，
	// 存活进程持有插件目录内 exe 句柄 → 备份 rename 持续 Access denied
	//（renameDirRetry 10×500ms 也等不到释放，实际案例见截图插件 v0.1.4 导入失败）。
	// 按 manifest.Binary 的进程镜像名 taskkill 强杀（插件 binary 名全局唯一，误杀风险低），
	// 进程不存在时 taskkill 非零返回属正常，忽略即可。
	//
	// 此处仅在插件完全未安装时执行：已安装（原地升级）路径不能预杀——taskkill 强杀会让
	// 旧进程以 exit code 1 退出，被 monitorProcess 误报为 "Plugin process exited unexpectedly"
	//（本地导入热更新的已知误报）。升级路径由 upgradeLocalPlugin 优雅停止后兜底清杀。
	m.killLeftoverPluginProcess(manifest.Binary)

	// 4. 原子解压到插件目录（先 .tmp 后 rename，校验 plugin.json 存在）
	pluginDir := filepath.Join(m.configManager.pluginsDir, pluginID)
	warning, err := m.extractPluginAtomicForImport(zipPath, pluginDir, manifest.Binary)
	if err != nil {
		return "", fmt.Errorf("解压插件包失败: %w", err)
	}
	if warning != "" {
		m.setInstallWarning(pluginID, warning)
	}

	// 4. 确保插件目录结构（model/plugin_config/runtime_cache/logs）
	m.ensurePluginDirs(pluginID)

	// 5. 加载 zip 内置的 plugin.json 配置，按目录名对齐注册键
	cfg, err := m.configManager.LoadConfig(pluginID)
	if err != nil || cfg == nil {
		m.logger.Warnf("[LocalImport] No valid plugin.json after extraction for %s: %v", pluginID, err)
		return "", pkgerrors.NewUserFacing(fmt.Errorf("解压后缺少有效的 plugin.json，安装拒绝"))
	}
	if cfg.ID != pluginID {
		m.logger.Infof("[LocalImport] Aligning plugin internal id %q to dir id %s", cfg.ID, pluginID)
		cfg.InternalID = cfg.ID // 保留工厂 id：子进程 host 依据 internal_id 查找插件工厂
		cfg.ID = pluginID
	}
	cfg.Enabled = false // 规范：安装后默认不启用，由用户在插件管理页手动启用
	// 变体归属：仅显式声明或确含全量版资产时落库，避免单变体插件（如剪贴板）被误标为轻量版
	if manifest.variantDeclared || manifest.hasFullAssets {
		cfg.Variant = manifest.effectiveVariant()
	}
	if saveErr := m.configManager.Save(cfg); saveErr != nil {
		m.logger.Warnf("[LocalImport] Failed to persist config for %s: %v", pluginID, saveErr)
		return "", fmt.Errorf("保存插件配置失败: %w", saveErr)
	}

	// 6. 注册（应用型→AppPlugin 窗口进程；服务型→RemotePlugin 隔离进程）
	if err := m.registerPluginByType(m.configManager.pluginsDir, cfg); err != nil {
		return "", fmt.Errorf("注册插件失败: %w", err)
	}

	// 7. 加载插件（Init + RegisterHooks，不自动启动）
	if err := m.LoadPlugin(pluginID); err != nil {
		m.logger.Warnf("[LocalImport] Plugin %s installed but failed to load: %v", pluginID, err)
		return "", fmt.Errorf("加载插件失败: %w", err)
	}

	m.logger.Infof("[LocalImport] Plugin %s imported from %s (loaded but NOT started)", pluginID, filepath.Base(zipPath))
	return pluginID, nil
}

// processExitWaitTimeout 强杀后轮询确认进程退出的最长等待。
// taskkill /F 返回不代表句柄已释放，但进程从进程表消失后句柄必然已随进程终结；
// 超过该时长仍存活则交由后续 rename 重试的 recover hook 反复清杀兜底。
const processExitWaitTimeout = 5 * time.Second

// killLeftoverPluginProcess 按 binary 进程镜像名强杀残留插件进程（Windows）。
// registry 状态与真实进程可能脱管：State ≠ Running 但子进程仍存活（主程序异常
// 退出、上次升级中断等），正常停止流程被跳过，存活进程持有插件目录内 exe 句柄，
// 导致安装/升级备份 rename 持续 Access denied。taskkill /F /IM 按进程镜像名匹配，
// 插件 binary 名全局唯一（如 screenshot-plugin.exe），无误杀风险；目标进程不存在
// 时 taskkill 返回非零（返回码 128）属正常情形，仅记 info 日志不阻断导入。
func (m *Manager) killLeftoverPluginProcess(binary string) {
	if binary == "" {
		return
	}
	name := filepath.Base(binary)
	cmd := exec.Command("taskkill", "/F", "/IM", name)
	// 主程序为 windowsgui 子系统，taskkill 是控制台程序，不隐藏会闪黑框
	cmd.SysProcAttr = utils.HiddenSysProcAttr()
	out, err := cmd.CombinedOutput()
	output := strings.TrimSpace(string(out))
	if err != nil {
		m.logger.Infof("[LocalImport] taskkill %s: no leftover process to kill (%v %s)", name, err, output)
		return
	}
	m.logger.Warnf("[LocalImport] Killed leftover process %s before import (registry state desync): %s", name, output)
	// 不盲等固定时长：轮询 tasklist 确认进程真正从进程表消失（句柄随进程退出
	// 才释放），避免紧随其后的目录 rename 仍撞上释放中的句柄
	if waitProcessExit(name, processExitWaitTimeout) {
		return
	}
	m.logger.Warnf("[LocalImport] Process %s still alive %v after taskkill, rename retries will re-kill", name, processExitWaitTimeout)
}

// waitProcessExit 轮询 tasklist 确认指定镜像名的进程已退出（Windows）。
// 返回 true 表示进程表中已无该镜像名（首次查询即不在则立即返回）；超时返回 false。
func waitProcessExit(name string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		cmd := exec.Command("tasklist", "/FI", fmt.Sprintf("IMAGENAME eq %s", name), "/FO", "CSV", "/NH")
		cmd.SysProcAttr = utils.HiddenSysProcAttr()
		out, err := cmd.CombinedOutput()
		// 进程不存在时 tasklist 正常返回但输出提示行（"信息: 没有运行的任务匹配
		// 指定标准。"，不含镜像名）；命令失败或输出不含镜像名均视为已退出
		if err != nil || !strings.Contains(strings.ToLower(string(out)), strings.ToLower(name)) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// extractPluginAtomicForImport 本地导入专用原子解压：备份 rename 每轮重试失败时
// 按插件 binary 镜像名再强杀一次残留进程——导入前虽已清杀，但杀毒软件/延迟释放的
// 句柄可能在重试间隙仍占用目录，主动清杀比纯等待可靠（Access denied 根治防线之一）。
func (m *Manager) extractPluginAtomicForImport(zipPath, pluginDir, binary string) (string, error) {
	return extractPluginAtomicWithRecoverResult(zipPath, pluginDir, m.logger, func() {
		m.killLeftoverPluginProcess(binary)
	})
}

// readLocalZipManifest 从 zip 中读取 plugin.json（支持根目录或一级子目录）
func readLocalZipManifest(zipPath string) (*localManifest, error) {
	reader, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, fmt.Errorf("无法读取 zip 文件（文件可能已损坏）: %w", err)
	}
	defer reader.Close()

	var entry *zip.File
	hasFullAssets := false
	for _, f := range reader.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if entry == nil && filepath.Base(f.Name) == "plugin.json" {
			entry = f
		}
		if variantAssetInZipName(f.Name) {
			hasFullAssets = true
		}
	}
	if entry == nil {
		return nil, pkgerrors.NewUserFacing(fmt.Errorf("zip 包中缺少 plugin.json 文件"))
	}

	rc, err := entry.Open()
	if err != nil {
		return nil, fmt.Errorf("读取 plugin.json 失败: %w", err)
	}
	defer rc.Close()

	data, err := io.ReadAll(io.LimitReader(rc, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("读取 plugin.json 失败: %w", err)
	}

	// 容错：剥离 UTF-8 BOM（PowerShell 等工具生成的 plugin.json 可能带 BOM，Go json.Unmarshal 不接受）
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))

	var manifest localManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, fmt.Errorf("plugin.json 格式错误，无法解析: %w", err)
	}
	// 变体归属：plugin.json 显式声明优先；历史包未声明时按 zip 内是否含全量版内置资产探测
	manifest.variantDeclared = strings.TrimSpace(manifest.Variant) != ""
	manifest.hasFullAssets = hasFullAssets
	return &manifest, nil
}

// upgradeLocalPlugin 本地导入升级已安装插件（原地替换，不卸载、保留用户数据）。
// 流程对齐 installFromMarketplace(forceUpgrade=true) 的升级路径：
// 版本比较 → 停止旧进程 → 注销旧注册 → 原子替换（旧目录备份为 .bak）→
// 从 .bak 迁移用户数据（model/plugin_config/runtime_cache/vector_storage/logs 及根目录配置）→
// 继承启用状态重新注册加载 → 归档 .bak 备份供人工回滚。
// 升级期间任一步失败时 .bak 均保留在原位，用户数据不丢失。
func (m *Manager) upgradeLocalPlugin(entry *PluginEntry, manifest *localManifest, zipPath string) (err error) {
	pluginID := manifest.ID
	// 错误码翻译层：对齐 installFromMarketplace 升级样板，技术错误收敛为 10108
	// （ErrPluginUpgradeFail）用户消息，NewUserFacing 标记的业务拒绝保持原样透传
	defer func() {
		if err != nil {
			m.logger.Errorf("[LocalImport] Upgrade failed for %s: %v", pluginID, err)
			if !pkgerrors.IsUserFacing(err) {
				code := pkgerrors.ErrPluginUpgradeFail
				err = pkgerrors.WrapWithCode(fmt.Errorf("%s", pkgerrors.ErrorMessage(code)), code)
			}
		}
	}()

	// 1. 版本协商。以旧注册键为权威升级目标（商城安装的注册键可能是商城行 id）：
	// 原地替换旧目录，用户数据目录、app_config 注册记录键均不变。
	targetID := entry.Plugin.ID()
	oldVersion := ""
	oldEnabled := false
	if entry.Info != nil {
		oldVersion = entry.Info.Version
		oldEnabled = entry.Info.Enabled
	}
	if manifest.Version == "" && oldVersion != "" {
		return pkgerrors.NewUserFacing(fmt.Errorf(
			"插件 %s 已安装 v%s，升级包未声明版本号，无法升级；如需重装请先卸载（卸载时可选择保留数据）",
			pluginID, oldVersion))
	}
	if manifest.Version != "" && oldVersion != "" {
		switch compareVersionStrings(manifest.Version, oldVersion) {
		case -1:
			return pkgerrors.NewUserFacing(fmt.Errorf(
				"插件 %s 已安装 v%s，升级包版本 v%s 更旧，拒绝降级；如需回退请先卸载（卸载时可选择保留数据）",
				pluginID, oldVersion, manifest.Version))
		default:
			// 新版本或同版本均放行：同版本重装对应"热修复覆盖"场景
		}
	}
	m.logger.Infof("[LocalImport] Upgrading plugin %s: %s -> %s (registry key %s, from %s)",
		pluginID, oldVersion, manifest.Version, targetID, filepath.Base(zipPath))

	// 1.5 升级前置完整性校验：逐条目读流校验 zip CRC（不落盘）。
	// zip 条目损坏（打包缺陷/传输截断）是升级失败最常见的形态，验签与 manifest
	// 读取均无法发现。若不在破坏性动作前拦截，停止/注销已执行后才在解压阶段
	// 失败，插件会从列表中消失（2026-11 智能工坊 v0.3.46 导入事故：
	// onnxruntime.dll CRC 错误 → 解压失败 → ListPlugins 返回 0 条）。
	// 校验失败直接取消升级，旧版本原地保留可用。
	if err := verifyZipCRC(zipPath); err != nil {
		m.logger.Warnf("[LocalImport] zip CRC verify failed for %s: %v", filepath.Base(zipPath), err)
		return pkgerrors.NewUserFacing(fmt.Errorf("升级包完整性校验失败，已取消升级（旧版本未受影响），可重新获取升级包后重试"))
	}

	// 2. 停止旧进程并注销旧注册。
	// 破坏性步骤起点：此后任一步失败都必须尽力恢复旧注册（见下方 defer 恢复），
	// 否则插件从列表中消失，用户侧表现为 ListPlugins 返回 0 条。
	// 先显式停止运行中的插件释放子进程句柄，确保后续目录 rename 不报 Access denied
	//（Unregister 虽有幂等 Stop 兜底，但显式停止附带完整状态处理与日志）。
	unregistered := false
	defer func() {
		if err != nil && unregistered {
			m.restoreUpgradeRegistration(targetID, oldEnabled)
		}
	}()
	if entry.State == StateRunning {
		if err := m.StopLoadedPlugin(targetID); err != nil {
			m.logger.Warnf("[LocalImport] Failed to stop plugin %s before upgrade: %v", targetID, err)
		}
	}
	// 释放插件上下文持有的日志文件句柄：entry.Ctx 的 logger 持续占用
	// plugins/<id>/runtime_cache/logs 下的日志文件，不释放则插件目录 rename 必然失败
	m.releasePluginContext(targetID)
	// 注销旧实例 hooks：升级会销毁旧实例并注册新实例，残留 handler 会让 TriggerHook
	// 命中僵尸 handler（行为与云端升级一致，见 installFromMarketplace 注释）
	m.hookManager.UnregisterPluginHooks(targetID)
	// 注销旧注册（registry.Register 不允许重复注册，StateUnloaded 插件同样必须注销）
	if err := m.registry.Unregister(targetID); err != nil {
		m.logger.Warnf("[LocalImport] Failed to unregister plugin %s: %v", targetID, err)
	}
	unregistered = true
	// 双保险：注销后再兜底强杀一次残留进程。正常路径 Stop/Unregister 已终结子进程，
	// 但异常路径（停止超时、状态脱管、杀软拦截 taskkill）可能仍有存活进程持有
	// 插件目录内 exe 句柄；此处多杀一次成本极低（进程不存在时立即返回）
	m.killLeftoverPluginProcess(manifest.Binary)

	// 3. 原子解压：旧目录整体备份为 .bak 后原子替换。备份 rename 失败时自动降级
	// 就地逐文件覆盖，且每轮重试失败会按 binary 镜像名再清杀一次（三层防线见
	// extractPluginAtomicWithRecover），根治"备份旧版本失败: Access is denied"
	pluginDir := filepath.Join(m.configManager.pluginsDir, targetID)
	warning, err := m.extractPluginAtomicForImport(zipPath, pluginDir, manifest.Binary)
	if err != nil {
		return fmt.Errorf("解压插件包失败: %w", err)
	}
	if warning != "" {
		m.setInstallWarning(targetID, warning)
	}

	// 4. 从 .bak 迁移用户数据：model/plugin_config/runtime_cache/vector_storage/logs 子目录，
	// 以及根目录下新包缺失的运行时依赖与配置文件（如 vector_config.json、lancedb_go.dll）；
	// 已存在文件以新包为准，.bak 保留供回滚
	if err := m.restorePluginUserData(targetID); err != nil {
		return fmt.Errorf("升级后迁移用户数据失败: %w", err)
	}

	// 5. 确保目录结构 + 读取新包配置并对齐注册键
	m.ensurePluginDirs(targetID)
	cfg, err := m.configManager.LoadConfig(targetID)
	if err != nil || cfg == nil {
		m.logger.Warnf("[LocalImport] No valid plugin.json after upgrade for %s: %v", targetID, err)
		return pkgerrors.NewUserFacing(fmt.Errorf(
			"升级包解压后缺少有效的 plugin.json，升级中止（旧版本已保留在 %s.bak）", targetID))
	}
	// zip 内部工厂 id 与旧注册键不一致时，保留旧键为主键：
	// 目录/注册记录/hooks 均按旧键组织，仅以 InternalID 保留工厂 id 供子进程查找
	if cfg.ID != targetID {
		m.logger.Infof("[LocalImport] Aligning plugin internal id %q to registry key %s", cfg.ID, targetID)
		cfg.InternalID = cfg.ID
		cfg.ID = targetID
	}
	// 继承旧启用状态：升级不改变用户启用偏好，重启主程序后按此状态自动恢复
	cfg.Enabled = oldEnabled
	// 变体归属：同变体升级时保持/补齐变体标记（旧轻量版包无声明，升级后按探测结果落库）
	if manifest.variantDeclared || manifest.hasFullAssets {
		cfg.Variant = manifest.effectiveVariant()
	}
	if saveErr := m.configManager.Save(cfg); saveErr != nil {
		m.logger.Warnf("[LocalImport] Failed to persist config for %s: %v", targetID, saveErr)
		return fmt.Errorf("保存插件配置失败: %w", saveErr)
	}

	// 6. 注册 + 加载（不自动启动，行为与全新安装/云端升级一致）
	if err := m.registerPluginByType(m.configManager.pluginsDir, cfg); err != nil {
		return fmt.Errorf("注册插件失败: %w", err)
	}
	if err := m.LoadPlugin(targetID); err != nil {
		m.logger.Warnf("[LocalImport] Plugin %s upgraded but failed to load: %v", targetID, err)
		return fmt.Errorf("加载插件失败: %w", err)
	}

	// 7. 升级完全成功：归档 .bak 备份到回收站（保留最近 N 个供人工回滚）
	m.archivePluginBackup(targetID)

	m.logger.Infof("[LocalImport] Plugin %s upgraded to v%s successfully (loaded but NOT started)",
		targetID, manifest.Version)
	return nil
}
