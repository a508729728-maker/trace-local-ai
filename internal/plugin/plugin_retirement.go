package plugin

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	pkgerrors "github.com/a508729728-maker/trace-local-ai/internal/errors"
)

// ===== 插件卸载留存数据 =====
// 场景：卸载 vector 插件时，向量索引（vector_storage，重建需数小时 embedding）与
// 模型文件（model，数百 MB）删除成本高。用户在卸载确认框勾选「保留向量数据与模型」时，
// 白名单数据目录移入 plugins/_retired/<id>_<时间戳>/ 暂存（其余照常删除）；
// 重装完成后前端经 CheckRetiredData 检测并询问用户恢复或清除。
// 注意：仅移动白名单目录，plugin.json（业务配置）不随迁；API Key 由 app_config 清理链路负责。

// retiredRootName plugins 根下的留存暂存目录（下划线前缀为系统目录约定，插件扫描器跳过）
const retiredRootName = "_retired"

// retiredDataWhitelist 卸载可留存的数据目录名白名单（仅收录重装后可无损恢复、重建成本高的目录）。
// runtime_cache_rag 虽名为「缓存」，实际存放知识库文档/chunks/vector_index.json（见
// impl/vector/storage_paths.go），遗漏会导致勾选「保留数据」后知识库仍被删除。
var retiredDataWhitelist = []string{"vector_storage", "runtime_cache_rag", "model"}

// 留存目录移动重试：Windows 下插件进程刚退出时 LanceDB 句柄/杀软扫描仍可能占用数秒，
// 原 3×300ms（<1s）在大目录上几乎必然 Access denied，失败后被后续 RemoveAll 抹掉。
const (
	retiredMoveRetries  = 10
	retiredMoveInterval = 500 * time.Millisecond
)

// retiredStampLayout 留存目录内嵌时间戳格式（长度恒为 15）
const retiredStampLayout = "20060102_150405"

// retiredMetaFile 留存条目归属元数据文件名（记录卸载时的注册键与工厂 id）
const retiredMetaFile = "_retired_meta.json"

// retiredMeta 留存条目归属元数据。
// 卸载时注册键可能是商城行 id（如 "4"），而重装后注册键变为工厂 id（如 "vector"），
// 仅靠目录名前缀无法跨键匹配；记录工厂 id 后，重装换键亦能精确恢复。
type retiredMeta struct {
	PluginID   string   `json:"plugin_id"`   // 卸载时的注册表权威键
	InternalID string   `json:"internal_id"` // 插件工厂 id（如 "vector"）
	RetiredAt  string   `json:"retired_at"`  // 留存时间（本地时区）
	Items      []string `json:"items"`       // 实际留存的数据目录名
}

// retiredExclusiveDirOwner 插件独占数据目录 -> 工厂 id 映射。
// 供历史留存条目（写入元数据前产生、无 _retired_meta.json）做归属兜底推断：
// 条目内出现某插件独占的数据目录即可判定归属，避免换键重装后恢复静默失效。
var retiredExclusiveDirOwner = map[string]string{
	"vector_storage":    PluginIDVector,
	"runtime_cache_rag": PluginIDVector,
}

// retiredStampRe 从留存目录名末尾提取时间戳（<key>_<20060102_150405>[_<n>]）
var retiredStampRe = regexp.MustCompile(`_(\d{8}_\d{6})(?:_\d+)?$`)

// RetiredDataInfo 一条留存记录（供前端展示与恢复）
type RetiredDataInfo struct {
	Dir       string   `json:"dir"`        // _retired 下的留存目录名
	PluginID  string   `json:"plugin_id"`  // 所属插件（注册表权威键）
	RetiredAt string   `json:"retired_at"` // 留存时间（本地时区，yyyy-MM-dd HH:mm:ss；解析失败为空）
	Items     []string `json:"items"`      // 实际留存的数据目录名（vector_storage / model）
}

// retirePluginData 卸载前把白名单数据目录移入 _retired 暂存目录。
// 返回暂存目录与成功留存的目录名列表。任一白名单目录移动失败即回滚并返回错误：
// 调用方必须中止卸载，否则随后的插件目录删除会把尚未留存的数据一并抹掉。
func (m *Manager) retirePluginData(pluginID string) (string, []string, error) {
	pluginDir := filepath.Join(m.GetPluginsDir(), pluginID)
	retiredRoot := filepath.Join(m.GetPluginsDir(), retiredRootName)

	// 留存目录名：<id>_<20060102_150405>，同秒多次卸载时追加序号防冲突
	stamp := time.Now().Format(retiredStampLayout)
	destDir := filepath.Join(retiredRoot, pluginID+"_"+stamp)
	if _, err := os.Stat(destDir); err == nil {
		for i := 2; ; i++ {
			cand := filepath.Join(retiredRoot, fmt.Sprintf("%s_%s_%d", pluginID, stamp, i))
			if _, err := os.Stat(cand); os.IsNotExist(err) {
				destDir = cand
				break
			}
		}
	}
	if err := os.MkdirAll(destDir, 0755); err != nil {
		m.logger.Errorf("[Plugin] Failed to create retired dir for %s: %v", pluginID, err)
		return "", nil, fmt.Errorf("create retired dir: %w", err)
	}

	// 插件虽已 Stop，但残留进程/杀软扫描仍可能持有目录内文件句柄（Windows 下目录 rename
	// 会持续 Access denied）；搬移前按 binary 清杀残留进程并等待其从进程表消失
	m.killLeftoverProcessBeforeRetire(pluginID)

	var moved []string
	for _, name := range retiredDataWhitelist {
		src := filepath.Join(pluginDir, name)
		if st, err := os.Stat(src); err != nil || !st.IsDir() {
			continue
		}
		if err := moveDirRetry(src, filepath.Join(destDir, name)); err != nil {
			m.logger.Errorf("[Plugin] Failed to retire %s for plugin %s: %v", name, pluginID, err)
			// 回滚已搬走的目录：卸载将中止，插件目录必须保持完整可用
			m.rollbackRetiredData(pluginID, destDir, moved)
			return "", nil, fmt.Errorf("retire %s: %w", name, err)
		}
		moved = append(moved, name)
	}
	if len(moved) == 0 {
		_ = os.Remove(destDir) // 无可留存数据，清理空目录
		return "", nil, nil
	}
	// 写入归属元数据：记录卸载时的注册键与工厂 id，重装换键后仍可精确匹配恢复
	m.writeRetiredMeta(destDir, pluginID, moved)
	m.logger.Infof("[Plugin] Retired data for %s -> %s: %v", pluginID, destDir, moved)
	return destDir, moved, nil
}

// rollbackRetiredData 把已移入留存暂存目录的数据搬回插件目录（卸载中止时恢复现场）。
// 回滚失败的目录保留在 _retired 暂存目录中（按目录名前缀仍可被 CheckRetiredData 找到），
// 绝不删除，避免二次丢失。
func (m *Manager) rollbackRetiredData(pluginID, destDir string, moved []string) {
	if destDir == "" || len(moved) == 0 {
		return
	}
	pluginDir := filepath.Join(m.GetPluginsDir(), pluginID)
	for _, name := range moved {
		if err := moveDirRetry(filepath.Join(destDir, name), filepath.Join(pluginDir, name)); err != nil {
			m.logger.Errorf("[Plugin] Rollback retired %s for %s failed: %v (kept in %s)", name, pluginID, err, destDir)
			return
		}
	}
	_ = os.Remove(destDir)
}

// killLeftoverProcessBeforeRetire 留存搬移前清杀插件残留进程（binary 取注册信息，
// 注册表缺失时回退读 plugin.json）；binary 未知时 killLeftoverPluginProcess 直接跳过。
func (m *Manager) killLeftoverProcessBeforeRetire(pluginID string) {
	binary := ""
	if entry, ok := m.registry.Get(pluginID); ok && entry.Info != nil {
		binary = entry.Info.Binary
	}
	if binary == "" {
		if cfg, err := m.configManager.LoadConfig(pluginID); err == nil && cfg != nil {
			binary = cfg.Binary
		}
	}
	m.killLeftoverPluginProcess(binary)
}

// writeRetiredMeta 写入留存条目归属元数据（失败仅告警，不影响留存结果）。
// 工厂 id 取自卸载前插件目录内的 plugin.json（此时目录尚未删除）。
func (m *Manager) writeRetiredMeta(dir, pluginID string, items []string) {
	internalID := ""
	if cfg, err := m.configManager.LoadConfig(pluginID); err == nil && cfg != nil {
		internalID = cfg.InternalID
	}
	meta := retiredMeta{
		PluginID:   pluginID,
		InternalID: internalID,
		RetiredAt:  time.Now().Format("2006-01-02 15:04:05"),
		Items:      items,
	}
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		m.logger.Warnf("[Plugin] marshal retired meta for %s failed: %v", pluginID, err)
		return
	}
	if err := os.WriteFile(filepath.Join(dir, retiredMetaFile), data, 0644); err != nil {
		m.logger.Warnf("[Plugin] write retired meta for %s failed: %v", pluginID, err)
	}
}

// retiredAliases 返回插件的全部可用键别名（入参键 + 注册键 + 工厂 id），
// 用于匹配历史上以不同键（商城行 id 与工厂 id）留存的条目。
func (m *Manager) retiredAliases(pluginID string) map[string]bool {
	aliases := map[string]bool{pluginID: true}
	if entry, ok := m.registry.Get(pluginID); ok && entry.Info != nil {
		if entry.Info.ID != "" {
			aliases[entry.Info.ID] = true
		}
		if entry.Info.InternalID != "" {
			aliases[entry.Info.InternalID] = true
		}
	}
	return aliases
}

// retiredEntryBelongsTo 判断 _retired 条目是否属于目标插件。
// 优先按目录名前缀匹配别名；历史条目（写入元数据前产生）再按独占数据目录兜底推断。
func (m *Manager) retiredEntryBelongsTo(entryName string, aliases map[string]bool) bool {
	for alias := range aliases {
		if strings.HasPrefix(entryName, alias+"_") {
			return true
		}
	}
	owner := retiredExclusiveDirOwnerOf(filepath.Join(m.GetPluginsDir(), retiredRootName, entryName))
	return owner != "" && aliases[owner]
}

// retiredExclusiveDirOwnerOf 依据条目内独占数据目录推断归属插件的工厂 id（无匹配返回空）
func retiredExclusiveDirOwnerOf(dir string) string {
	for name, owner := range retiredExclusiveDirOwner {
		if st, err := os.Stat(filepath.Join(dir, name)); err == nil && st.IsDir() {
			return owner
		}
	}
	return ""
}

// parseRetiredStamp 从留存目录名解析留存时间（解析失败返回空串）
func parseRetiredStamp(name string) string {
	matched := retiredStampRe.FindStringSubmatch(name)
	if len(matched) < 2 {
		return ""
	}
	if t, err := time.ParseInLocation(retiredStampLayout, matched[1], time.Local); err == nil {
		return t.Format("2006-01-02 15:04:05")
	}
	return ""
}

// HasRetirableData 插件目录下是否存在可留存的白名单数据（卸载确认框据此决定是否展示
// 「保留向量数据与模型」勾选；非 vector 类插件无此数据，应展示通用卸载文案）。
// 注意：仅目录存在不算——部分 Runtime（如 pickup）初始化时无条件创建 model 空目录，
// 必须目录内有实际内容才判定为可留存，否则空 model 目录会让工具类插件误显向量文案。
func (m *Manager) HasRetirableData(pluginID string) bool {
	pluginID = m.resolvePluginID(pluginID)
	pluginDir := filepath.Join(m.GetPluginsDir(), pluginID)
	for _, name := range retiredDataWhitelist {
		entries, err := os.ReadDir(filepath.Join(pluginDir, name))
		if err == nil && len(entries) > 0 {
			return true
		}
	}
	return false
}

// CheckRetiredData 查询插件卸载时留存的本地数据（重装完成后调用，供前端询问恢复/清除）。
// 结果按目录名排序（时间戳升序），最新留存位于末尾。
func (m *Manager) CheckRetiredData(pluginID string) ([]*RetiredDataInfo, error) {
	pluginID = m.resolvePluginID(pluginID)
	retiredRoot := filepath.Join(m.GetPluginsDir(), retiredRootName)
	entries, err := os.ReadDir(retiredRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read retired root: %w", err)
	}

	aliases := m.retiredAliases(pluginID)
	var result []*RetiredDataInfo
	for _, e := range entries {
		if !e.IsDir() || !m.retiredEntryBelongsTo(e.Name(), aliases) {
			continue
		}
		items := make([]string, 0, len(retiredDataWhitelist))
		for _, name := range retiredDataWhitelist {
			if st, err := os.Stat(filepath.Join(retiredRoot, e.Name(), name)); err == nil && st.IsDir() {
				items = append(items, name)
			}
		}
		if len(items) == 0 {
			continue // 空留存条目不上报
		}
		result = append(result, &RetiredDataInfo{
			Dir:       e.Name(),
			PluginID:  pluginID,
			RetiredAt: parseRetiredStamp(e.Name()),
			Items:     items,
		})
	}
	return result, nil
}

// RestoreRetiredData 将最近一次留存的插件数据恢复到重装后的插件目录。
// 恢复窗口：安装完成、插件未启动（vector_storage/model 尚未被插件新建，目录不存在）。
// 目标已存在同名目录时：空目录视为插件新建的占位目录，可安全覆盖；非空则拒绝恢复，
// 防止覆盖插件刚生成的数据。
func (m *Manager) RestoreRetiredData(pluginID string) error {
	list, err := m.CheckRetiredData(pluginID)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return pkgerrors.NewUserFacing(fmt.Errorf("未找到该插件的留存数据"))
	}
	latest := list[len(list)-1]
	retiredRoot := filepath.Join(m.GetPluginsDir(), retiredRootName)
	pluginDir := filepath.Join(m.GetPluginsDir(), latest.PluginID)

	for _, name := range latest.Items {
		dst := filepath.Join(pluginDir, name)
		if _, err := os.Stat(dst); err == nil {
			if !isEmptyDir(dst) {
				return pkgerrors.NewUserFacing(fmt.Errorf("插件目录已存在 %s，为防覆盖已停止恢复；请先卸载插件（不勾选保留）后再试", name))
			}
			// 空占位目录：删除后由留存数据填充
			if err := os.Remove(dst); err != nil {
				return pkgerrors.WrapWithCode(
					fmt.Errorf("remove empty placeholder %s: %w", name, err),
					pkgerrors.ErrPluginUninstallFail,
				)
			}
		}
		if err := moveDirRetry(filepath.Join(retiredRoot, latest.Dir, name), dst); err != nil {
			return pkgerrors.WrapWithCode(
				fmt.Errorf("restore retired data %s: %w", name, err),
				pkgerrors.ErrPluginUninstallFail,
			)
		}
	}
	_ = os.RemoveAll(filepath.Join(retiredRoot, latest.Dir)) // 已搬空，清理留存条目
	m.logger.Infof("[Plugin] Retired data restored for %s from %s: %v", latest.PluginID, latest.Dir, latest.Items)
	return nil
}

// isEmptyDir 判断路径是否为已存在的空目录（非目录或读取失败返回 false）
func isEmptyDir(path string) bool {
	entries, err := os.ReadDir(path)
	return err == nil && len(entries) == 0
}

// DiscardRetiredData 清除插件的全部留存数据（用户选择不恢复时调用，避免数据长期残留）
func (m *Manager) DiscardRetiredData(pluginID string) error {
	pluginID = m.resolvePluginID(pluginID)
	retiredRoot := filepath.Join(m.GetPluginsDir(), retiredRootName)
	entries, err := os.ReadDir(retiredRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read retired root: %w", err)
	}
	aliases := m.retiredAliases(pluginID)
	for _, e := range entries {
		if !e.IsDir() || !m.retiredEntryBelongsTo(e.Name(), aliases) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(retiredRoot, e.Name())); err != nil {
			return pkgerrors.WrapWithCode(
				fmt.Errorf("discard retired data %s: %w", e.Name(), err),
				pkgerrors.ErrPluginUninstallFail,
			)
		}
	}
	m.logger.Infof("[Plugin] Retired data discarded for %s", pluginID)
	return nil
}

// moveDirRetry 目录重命名重试（Windows 下杀软扫描/句柄释放延迟可能导致短暂 Access denied）
func moveDirRetry(src, dst string) error {
	var err error
	for attempt := 1; attempt <= retiredMoveRetries; attempt++ {
		if err = os.Rename(src, dst); err == nil {
			return nil
		}
		if attempt < retiredMoveRetries {
			time.Sleep(retiredMoveInterval)
		}
	}
	return err
}
