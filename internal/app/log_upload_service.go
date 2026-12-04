package app

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	pkgerrors "github.com/a508729728-maker/trace-local-ai/internal/errors"
	"github.com/a508729728-maker/trace-local-ai/internal/kernel"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
	"github.com/a508729728-maker/trace-local-ai/internal/service"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// ==================== 日志上传服务（Wails 绑定） ====================
//
// 用户主动上传日志排障包：设置页勾选日志 → 本地脱敏/过滤/截断采样 → 打包 zip →
// multipart 上传到商城（匿名仅主程序日志且 < 2MB；登录后可传插件日志、≤20MB）。
// 全流程「明文不出本机」；任何失败均只返回中文提示，绝不影响主程序核心功能。

const (
	// anonBundleLimitBytes 匿名用户上传包体积上限（2MB，与服务端一致）
	anonBundleLimitBytes = 2 * 1024 * 1024
	// bundleSafetyFactor 体积预估安全阈值（预估不可能 100% 精确，留 10% 余量）
	bundleSafetyFactor = 1.1
	// grayZoneLowerBytes 匿名上限的「灰区」下界（约 1.8MB = 上限的 90%）：此区间允许点击上传，
	// 但需前端捕获服务端 413 并优雅提示，避免「预估通过但实际超限」。
	grayZoneLowerBytes = anonBundleLimitBytes * 9 / 10
	// bundleOverheadBytes zip 内 manifest.json + 各条目文件头开销的粗估
	bundleOverheadBytes = 4096
	// estSampleLimitBytes 体积预估时用于测量压缩率的采样上限（每文件）
	estSampleLimitBytes = 256 * 1024
)

// logUploadBuildNo 构建号（可选；可由 `-ldflags -X` 注入，未注入时为空）
var logUploadBuildNo = ""

// ==================== 对外数据模型（Wails 自动生成 TS 绑定） ====================

// LogSource 单个可上传日志文件
type LogSource struct {
	ID            string `json:"id"`             // 唯一键：<logType>::<pluginID>::<fileName>
	LogType       string `json:"log_type"`       // main | plugin
	PluginID      string `json:"plugin_id"`      // 插件注册键（主程序为空）
	PluginName    string `json:"plugin_name"`    // 插件名称（主程序为空）
	PluginVersion string `json:"plugin_version"` // 插件版本（主程序为空）
	FileName      string `json:"file_name"`      // 文件名（如 app-2026-10-15.log）
	SizeBytes     int64  `json:"size_bytes"`     // 文件大小
	ModTime       string `json:"mod_time"`       // 最后修改时间（yyyy-MM-dd HH:mm）
}

// LogSourceList 可上传日志来源（按类型分组，供前端树形展示）
type LogSourceList struct {
	Main    []LogSource `json:"main"`
	Plugins []LogSource `json:"plugins"`
}

// LogUploadRequest 上传请求（勾选项 + 过滤 + 描述字段）
type LogUploadRequest struct {
	IDs        []string `json:"ids"`         // 选中的日志文件唯一键（LogSource.ID）
	Since      string   `json:"since"`       // 起始日期 YYYY-MM-DD（空=不限）
	Until      string   `json:"until"`       // 结束日期 YYYY-MM-DD（空=不限，含当日）
	Levels     []string `json:"levels"`      // 保留级别（空=全部保留）
	UserDesc   string   `json:"user_desc"`   // 问题描述
	ReproSteps string   `json:"repro_steps"` // 复现步骤
	Contact    string   `json:"contact"`     // 联系方式（选填）
	CollectEnv bool     `json:"collect_env"` // 是否采集环境信息
	Locale     string   `json:"locale"`      // 前端 navigator.language
	Screen     string   `json:"screen"`      // 前端 window.screen（仅 UI 问题需要）
	Network    string   `json:"network"`     // 前端 navigator.connection.effectiveType（可选）
}

// BundleEstimate 打包体积预估（供 UI 实时门禁判定，不实际落盘）
type BundleEstimate struct {
	RawBytes       int64  `json:"raw_bytes"`        // 处理后（脱敏/截断后）原始字节
	EstimatedBytes int64  `json:"estimated_bytes"`  // 预估 zip 体积（已含 ×1.1 安全阈值）
	FileCount      int    `json:"file_count"`       // 选中文件数
	Anonymous      bool   `json:"anonymous"`        // 当前是否匿名（未登录商城）
	AnonLimitBytes int64  `json:"anon_limit_bytes"` // 匿名上限（2MB）
	OverAnonLimit  bool   `json:"over_anon_limit"`  // 预估是否超匿名上限（前端应禁用上传按钮）
	GrayZone       bool   `json:"gray_zone"`        // 是否处于 1.8MB–2MB 灰区（允许点击，但需容错 413）
	HasPluginLogs  bool   `json:"has_plugin_logs"`  // 是否选择了插件日志（匿名时需登录）
	Truncated      bool   `json:"truncated"`        // 是否有文件会被截断采样
	WarnMessage    string `json:"warn_message"`     // 需前端展示的提示（空=无）
}

// LogUploadResult 上传结果
type LogUploadResult struct {
	UploadUID     string            `json:"upload_uid"`     // 服务端上传 ID（排障沟通凭据）
	AcceptedFiles int               `json:"accepted_files"` // 服务端接受的文件数
	RejectedFiles []LogRejectedFile `json:"rejected_files"` // 服务端拒收的文件
	BundleBytes   int64             `json:"bundle_bytes"`   // 实际上传包体积
	Truncated     bool              `json:"truncated"`      // 是否含被截断的文件
	Message       string            `json:"message"`        // 结果提示
}

// LogRejectedFile 服务端拒收的文件项
type LogRejectedFile struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// ==================== 服务 ====================

// LogUploadService 日志上传域 Wails 服务
type LogUploadService struct {
	k  *kernel.Kernel
	pm interface {
		plugin.QueryPort
		plugin.MarketplacePort
		plugin.AppPluginPort
	}
}

// NewLogUploadService 创建日志上传服务（P3-7 C3：构造注入插件管理器端口；ISP 窄化为查询/商城/日志上传三组能力）
func NewLogUploadService(k *kernel.Kernel, pm interface {
	plugin.QueryPort
	plugin.MarketplacePort
	plugin.AppPluginPort
}) *LogUploadService {
	return &LogUploadService{k: k, pm: pm}
}

// ListLogSources 列出可上传的日志文件（主程序 + 已装插件）
func (s *LogUploadService) ListLogSources() LogSourceList {
	out := LogSourceList{Main: []LogSource{}, Plugins: []LogSource{}}
	out.Main = scanLogDir(filepath.Join(utils.GetAppDataRoot(), "logs"), "main", "", "", "")
	if s.pm != nil {
		pluginsDir := s.pm.GetPluginsDir()
		for _, dto := range s.pm.ListPlugins() {
			if dto == nil || dto.Info == nil {
				continue
			}
			items := scanLogDir(filepath.Join(pluginsDir, dto.Info.ID, "logs"),
				"plugin", dto.Info.ID, dto.Info.Name, dto.Info.Version)
			out.Plugins = append(out.Plugins, items...)
		}
	}
	return out
}

// EstimateBundleSize 预估打包体积（供 UI 实时门禁判定，不实际落盘）。
// 采用「真实处理 + 采样压缩率」方式：与上传走同一套 processLogFileTo，
// 因此预估结果与最终包体严格对应；最后统一乘以安全阈值。
func (s *LogUploadService) EstimateBundleSize(req LogUploadRequest) (BundleEstimate, error) {
	be, err := s.estimateBundleSize(req)
	if err != nil {
		return BundleEstimate{}, convergeUserError(err)
	}
	return be, nil
}

func (s *LogUploadService) estimateBundleSize(req LogUploadRequest) (BundleEstimate, error) {
	srcs, err := s.resolveSources(req.IDs)
	if err != nil {
		return BundleEstimate{}, err
	}
	opts := req.filterOptions()

	var raw, est int64
	truncated := false
	hasPlugin := false
	for _, src := range srcs {
		if src.LogType == "plugin" {
			hasPlugin = true
		}
		w := newSampleDeflateWriter(estSampleLimitBytes)
		stats, err := processLogFileTo(src.Path, w, opts, DefaultMaxLogLines)
		if err != nil {
			if lg := s.getLogger(); lg != nil {
				lg.Warnf("[LogUpload] read log file failed: %s: %v", src.Path, err)
			}
			return BundleEstimate{}, pkgerrors.NewUserFacing(fmt.Errorf("读取日志文件失败，请检查文件是否可访问"))
		}
		raw += w.Total()
		est += w.EstimatedCompressed()
		if stats.Truncated {
			truncated = true
		}
	}
	est = int64(float64(est)*bundleSafetyFactor) + bundleOverheadBytes

	anon := !s.isLoggedIn()
	be := BundleEstimate{
		RawBytes:       raw,
		EstimatedBytes: est,
		FileCount:      len(srcs),
		Anonymous:      anon,
		AnonLimitBytes: anonBundleLimitBytes,
		HasPluginLogs:  hasPlugin,
		Truncated:      truncated,
	}
	if anon {
		switch {
		case hasPlugin:
			be.WarnMessage = "插件日志需登录商城账号后上传（登录后可传最大 20MB）"
		case est >= anonBundleLimitBytes:
			be.OverAnonLimit = true
			be.WarnMessage = "当前日志较大，请登录商城账号后上传（可传最大 20MB）"
		case est >= grayZoneLowerBytes:
			be.GrayZone = true
			be.WarnMessage = "日志体积接近匿名上限，若上传失败请登录商城账号后重试"
		}
	}
	return be, nil
}

// UploadLogs 执行完整上传：本地脱敏/过滤/截断 → 打包 zip → 上传商城。
// 返回 upload_uid 供用户反馈排障；失败统一返回中文提示。
func (s *LogUploadService) UploadLogs(req LogUploadRequest) (LogUploadResult, error) {
	res, err := s.uploadLogs(req)
	if err != nil {
		return LogUploadResult{}, convergeUserError(err)
	}
	return res, nil
}

func (s *LogUploadService) uploadLogs(req LogUploadRequest) (LogUploadResult, error) {
	if s.pm == nil {
		return LogUploadResult{}, pkgerrors.NewUserFacing(fmt.Errorf("插件管理器未初始化，无法上传日志"))
	}
	srcs, err := s.resolveSources(req.IDs)
	if err != nil {
		return LogUploadResult{}, err
	}

	loggedIn := s.isLoggedIn()
	if !loggedIn {
		for _, src := range srcs {
			if src.LogType == "plugin" {
				return LogUploadResult{}, pkgerrors.NewUserFacing(fmt.Errorf("插件日志需登录商城账号后上传"))
			}
		}
	}

	tmpDir, err := os.MkdirTemp("", "hcg-logupload-")
	if err != nil {
		return LogUploadResult{}, pkgerrors.NewUserFacing(fmt.Errorf("创建临时目录失败，请检查磁盘空间"))
	}
	defer os.RemoveAll(tmpDir)

	built, err := buildLogBundle(tmpDir, srcs, req.filterOptions(), req, s.envInfo(req))
	if err != nil {
		if lg := s.getLogger(); lg != nil {
			lg.Warnf("[LogUpload] build log bundle failed: %v", err) // 技术细节（%w 链）只进日志
		}
		return LogUploadResult{}, err
	}

	if !loggedIn && built.BundleBytes >= anonBundleLimitBytes {
		return LogUploadResult{}, pkgerrors.NewUserFacing(
			fmt.Errorf("日志包超过匿名上传上限（2MB），请登录商城账号后重试"))
	}

	clientID := utils.ClientID(utils.GetAppDataRoot(), s.getLogger())
	ack, err := s.pm.UploadLogBundle(built.ManifestBytes, built.ZipPath, clientID)
	if err != nil {
		return LogUploadResult{}, mapLogUploadError(err)
	}

	return LogUploadResult{
		UploadUID:     ack.UploadUID,
		AcceptedFiles: ack.AcceptedFiles,
		RejectedFiles: convertRejected(ack.RejectedFiles),
		BundleBytes:   built.BundleBytes,
		Truncated:     built.Truncated,
		Message:       "上传成功",
	}, nil
}

// OpenLogDirectory 打开主程序日志目录（供用户自查本地日志）
func (s *LogUploadService) OpenLogDirectory() error {
	dir := filepath.Join(utils.GetAppDataRoot(), "logs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return pkgerrors.NewUserFacing(fmt.Errorf("日志目录不存在"))
	}
	if err := service.ShellExecute(0, "open", dir, "", "", 1); err != nil {
		return pkgerrors.NewUserFacing(fmt.Errorf("打开日志目录失败"))
	}
	return nil
}

// ==================== 内部实现 ====================

// resolvedSource 已解析的日志来源（含磁盘绝对路径）
type resolvedSource struct {
	LogSource
	Path string
}

// getLogger 安全获取日志器（可能为 nil）
func (s *LogUploadService) getLogger() *utils.Logger {
	if s.k == nil {
		return nil
	}
	return s.k.GetLogger()
}

// isLoggedIn 是否已登录商城（决定匿名限额与插件日志是否可选）
func (s *LogUploadService) isLoggedIn() bool {
	if s.pm == nil {
		return false
	}
	return s.pm.GetStoreLoginStatus().LoggedIn
}

// resolveSources 将前端传入的 ID 列表解析为磁盘路径（校验存在性 + 防目录穿越）。
// 全部非法/为空时返回面向用户的错误。
func (s *LogUploadService) resolveSources(ids []string) ([]resolvedSource, error) {
	index := s.sourceIndex()
	resolved := make([]resolvedSource, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		src, ok := index[id]
		if !ok {
			continue // 未知/非法 ID 直接忽略（不静默上传未授权文件）
		}
		resolved = append(resolved, src)
	}
	if len(resolved) == 0 {
		return nil, pkgerrors.NewUserFacing(fmt.Errorf("请先选择要上传的日志文件"))
	}
	return resolved, nil
}

// sourceIndex 构建 ID → resolvedSource 索引（只含真实存在的文件）
func (s *LogUploadService) sourceIndex() map[string]resolvedSource {
	index := map[string]resolvedSource{}
	appendOne := func(src LogSource, dir string) {
		if src.FileName != filepath.Base(src.FileName) {
			return // 防目录穿越
		}
		full := filepath.Join(dir, src.FileName)
		if info, err := os.Stat(full); err != nil || info.IsDir() {
			return
		}
		index[src.ID] = resolvedSource{LogSource: src, Path: full}
	}

	mainDir := filepath.Join(utils.GetAppDataRoot(), "logs")
	all := s.ListLogSources()
	for _, src := range all.Main {
		appendOne(src, mainDir)
	}
	if s.pm != nil {
		pluginsDir := s.pm.GetPluginsDir()
		for _, src := range all.Plugins {
			if src.PluginID == "" || src.PluginID != filepath.Base(src.PluginID) {
				continue
			}
			appendOne(src, filepath.Join(pluginsDir, src.PluginID, "logs"))
		}
	}
	return index
}

// relativePath zip 内使用的、不含个人信息的相对路径描述（写入 manifest.source_path）
func (r resolvedSource) relativePath() string {
	if r.LogType == "plugin" {
		return filepath.ToSlash(filepath.Join("plugins", r.PluginID, "logs", r.FileName))
	}
	return filepath.ToSlash(filepath.Join("logs", r.FileName))
}

// filterOptions 将请求中的日期/级别转换为过滤条件
func (r LogUploadRequest) filterOptions() LogFilterOptions {
	opts := LogFilterOptions{Levels: r.Levels}
	if t, err := time.ParseInLocation("2006-01-02", r.Since, time.Local); err == nil {
		opts.Since = t
	}
	if t, err := time.ParseInLocation("2006-01-02", r.Until, time.Local); err == nil {
		opts.Until = t.Add(24*time.Hour - time.Second) // 结束日期含当日
	}
	return opts
}

// envInfo 采集环境信息（CollectEnv=false 时返回空，隐私优先）
func (s *LogUploadService) envInfo(req LogUploadRequest) manifestEnv {
	if !req.CollectEnv {
		return manifestEnv{}
	}
	si := utils.CollectSysInfo()
	return manifestEnv{
		OS:          si.OS,
		OSVersion:   si.OSVersion,
		Arch:        si.Arch,
		Runtime:     si.Runtime,
		Locale:      req.Locale,
		Timezone:    si.Timezone,
		InstallType: si.InstallType,
		Screen:      req.Screen,
		Network:     req.Network,
	}
}

// scanLogDir 扫描目录下的 .log 文件（按修改时间倒序）
func scanLogDir(dir, logType, pluginID, pluginName, pluginVersion string) []LogSource {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	items := make([]LogSource, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".log") {
			continue
		}
		info, err := e.Info()
		if err != nil || info.Size() <= 0 {
			continue
		}
		items = append(items, LogSource{
			ID:            sourceID(logType, pluginID, e.Name()),
			LogType:       logType,
			PluginID:      pluginID,
			PluginName:    pluginName,
			PluginVersion: pluginVersion,
			FileName:      e.Name(),
			SizeBytes:     info.Size(),
			ModTime:       info.ModTime().Format("2006-01-02 15:04"),
		})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ModTime > items[j].ModTime })
	return items
}

// sourceID 生成日志来源唯一键（三段式，便于解析回类型/插件/文件名）
func sourceID(logType, pluginID, fileName string) string {
	return logType + "::" + pluginID + "::" + fileName
}

// ==================== 打包 ====================

// manifestEnv manifest 内的环境信息
type manifestEnv struct {
	OS          string `json:"os"`
	OSVersion   string `json:"os_version"`
	Arch        string `json:"arch"`
	Runtime     string `json:"runtime"`
	Locale      string `json:"locale"`
	Timezone    string `json:"timezone"`
	InstallType string `json:"install_type"`
	Screen      string `json:"screen"`
	Network     string `json:"network"`
}

// manifestFile manifest 内的单文件元信息
type manifestFile struct {
	Index              int    `json:"index"`
	LogType            string `json:"log_type"`
	PluginID           string `json:"plugin_id,omitempty"`
	PluginName         string `json:"plugin_name,omitempty"`
	PluginVersion      string `json:"plugin_version,omitempty"`
	FileName           string `json:"file_name"`
	SourcePath         string `json:"source_path"`
	DateRange          string `json:"date_range,omitempty"`
	LevelFilter        string `json:"level_filter,omitempty"`
	SizeBytes          int64  `json:"size_bytes"`
	SHA256             string `json:"sha256"`
	IsTruncated        bool   `json:"is_truncated"`
	TruncatedKeepLines int    `json:"truncated_keep_lines,omitempty"`
	LineCount          int    `json:"line_count"`
	ErrorCount         int    `json:"error_count"`
	WarnCount          int    `json:"warn_count"`
	HasStack           bool   `json:"has_stack"`
}

// logManifest 上传包内的 manifest.json 结构（对齐服务端契约）
type logManifest struct {
	SessionID  string         `json:"session_id"`
	AppVersion string         `json:"app_version"`
	BuildNo    string         `json:"build_no"`
	Channel    string         `json:"channel"`
	UserDesc   string         `json:"user_desc"`
	ReproSteps string         `json:"repro_steps"`
	Contact    string         `json:"contact"`
	Env        manifestEnv    `json:"env"`
	Files      []manifestFile `json:"files"`
}

// builtBundle 打包结果
type builtBundle struct {
	ZipPath       string
	BundleBytes   int64
	ManifestBytes []byte
	Truncated     bool
}

// buildLogBundle 处理并打包：manifest.json 最后写入（此时才拿到各文件 size/sha256）。
// 处理后的日志文件以 files/<序号>-<安全文件名> 存放在 zip 内，与 manifest.files 一一对应。
func buildLogBundle(tmpDir string, srcs []resolvedSource, opts LogFilterOptions, req LogUploadRequest, env manifestEnv) (*builtBundle, error) {
	zipPath := filepath.Join(tmpDir, "bundle.zip")
	zipFile, err := os.Create(zipPath)
	if err != nil {
		return nil, pkgerrors.NewUserFacing(fmt.Errorf("创建打包文件失败"))
	}
	zw := zip.NewWriter(zipFile)

	dateRange := formatDateRange(req.Since, req.Until)
	levelFilter := strings.Join(req.Levels, ",")
	files := make([]manifestFile, 0, len(srcs))
	truncated := false
	var builtManifest []byte

	writeErr := func() error {
		for i, src := range srcs {
			entryName := fmt.Sprintf("files/%04d-%s", i+1, sanitizeFileName(src.FileName))
			fw, err := zw.CreateHeader(&zip.FileHeader{
				Name:     entryName,
				Method:   zip.Deflate,
				Modified: time.Now(),
			})
			if err != nil {
				return err
			}
			mw := &measuringWriter{dst: fw, h: sha256.New()}
			stats, err := processLogFileTo(src.Path, mw, opts, DefaultMaxLogLines)
			if err != nil {
				return err
			}
			if stats.Truncated {
				truncated = true
			}
			keepLines := 0
			if stats.Truncated {
				keepLines = DefaultMaxLogLines
			}
			files = append(files, manifestFile{
				Index:              i + 1,
				LogType:            src.LogType,
				PluginID:           src.PluginID,
				PluginName:         src.PluginName,
				PluginVersion:      src.PluginVersion,
				FileName:           src.FileName,
				SourcePath:         src.relativePath(),
				DateRange:          dateRange,
				LevelFilter:        levelFilter,
				SizeBytes:          mw.n,
				SHA256:             hex.EncodeToString(mw.h.Sum(nil)),
				IsTruncated:        stats.Truncated,
				TruncatedKeepLines: keepLines,
				LineCount:          stats.KeptLines,
				ErrorCount:         stats.ErrorCount,
				WarnCount:          stats.WarnCount,
				HasStack:           stats.HasStack,
			})
		}
		manifestBytes, err := json.Marshal(logManifest{
			SessionID:  newSessionID(),
			AppVersion: kernel.AppVersion,
			BuildNo:    logUploadBuildNo,
			Channel:    logUploadChannel(),
			UserDesc:   req.UserDesc,
			ReproSteps: req.ReproSteps,
			Contact:    req.Contact,
			Env:        env,
			Files:      files,
		})
		if err != nil {
			return err
		}
		mw, err := zw.Create("manifest.json")
		if err != nil {
			return err
		}
		if _, err = mw.Write(manifestBytes); err != nil {
			return err
		}
		builtManifest = manifestBytes
		return nil
	}()

	closeZipErr := zw.Close()
	closeFileErr := zipFile.Close()
	if writeErr != nil {
		return nil, pkgerrors.WrapWithCode(fmt.Errorf("打包日志失败: %w", writeErr), pkgerrors.ErrLogExportFail)
	}
	if closeZipErr != nil {
		return nil, pkgerrors.WrapWithCode(fmt.Errorf("打包日志失败: %w", closeZipErr), pkgerrors.ErrLogExportFail)
	}
	if closeFileErr != nil {
		return nil, pkgerrors.WrapWithCode(fmt.Errorf("打包日志失败: %w", closeFileErr), pkgerrors.ErrLogExportFail)
	}

	info, err := os.Stat(zipPath)
	if err != nil {
		return nil, pkgerrors.NewUserFacing(fmt.Errorf("读取打包结果失败"))
	}

	return &builtBundle{
		ZipPath:       zipPath,
		BundleBytes:   info.Size(),
		ManifestBytes: builtManifest,
		Truncated:     truncated,
	}, nil
}

// measuringWriter 统计写入字节数并计算 sha256（透传到底层 zip entry writer）
type measuringWriter struct {
	dst io.Writer
	n   int64
	h   hash.Hash
}

func (w *measuringWriter) Write(p []byte) (int, error) {
	n, err := w.dst.Write(p)
	if n > 0 {
		w.n += int64(n)
		_, _ = w.h.Write(p[:n])
	}
	return n, err
}

// sampleDeflateWriter 体积预估用 writer：累计明文总字节，并对「前 sampleMax 字节」做 deflate
// 以测量压缩率，再外推到全量（日志重复度高、堆栈多的场景压缩率差异极大，采样比固定系数更贴近实际）。
type sampleDeflateWriter struct {
	total     int64
	sampleMax int64
	sampleN   int64
	out       bytes.Buffer
	flate     *flate.Writer
	closed    bool
}

func newSampleDeflateWriter(sampleMax int64) *sampleDeflateWriter {
	w := &sampleDeflateWriter{sampleMax: sampleMax}
	// 与 archive/zip 默认 Deflate 一致的压缩级别，保证压缩率采样可比
	w.flate, _ = flate.NewWriter(&w.out, flate.DefaultCompression)
	return w
}

func (w *sampleDeflateWriter) Write(p []byte) (int, error) {
	w.total += int64(len(p))
	if w.sampleN < w.sampleMax {
		remain := w.sampleMax - w.sampleN
		chunk := p
		if int64(len(chunk)) > remain {
			chunk = chunk[:remain]
		}
		if _, err := w.flate.Write(chunk); err != nil {
			return 0, err
		}
		w.sampleN += int64(len(chunk))
	}
	return len(p), nil
}

// Total 累计写入的明文总字节
func (w *sampleDeflateWriter) Total() int64 { return w.total }

// EstimatedCompressed 依据采样压缩率外推的压缩后字节
func (w *sampleDeflateWriter) EstimatedCompressed() int64 {
	if !w.closed {
		_ = w.flate.Close()
		w.closed = true
	}
	if w.sampleN == 0 {
		return 0
	}
	ratio := float64(w.out.Len()) / float64(w.sampleN)
	return int64(float64(w.total) * ratio)
}

// ==================== 辅助 ====================

// newSessionID 生成随机会话 ID（UUID v4 格式，不含任何个人信息）
func newSessionID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// sanitizeFileName 规范化为安全的单层文件名（仅保留字母/数字/./-/_，防 zip-slip）
func sanitizeFileName(name string) string {
	name = filepath.Base(name)
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == '.', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	out := b.String()
	if out == "" || out == "." || out == ".." {
		out = "log.txt"
	}
	return out
}

// formatDateRange 生成可读的日期范围描述（写入 manifest）
func formatDateRange(since, until string) string {
	switch {
	case since != "" && until != "":
		return since + " ~ " + until
	case since != "":
		return since + " ~"
	case until != "":
		return "~ " + until
	default:
		return ""
	}
}

// logUploadChannel 发布渠道（测试版构建 = test，正式版 = stable）
func logUploadChannel() string {
	if utils.DevLogEnabled {
		return "test"
	}
	return "stable"
}

// convertRejected 转换服务端拒收项
func convertRejected(in []plugin.LogRejectedFile) []LogRejectedFile {
	if len(in) == 0 {
		return []LogRejectedFile{}
	}
	out := make([]LogRejectedFile, 0, len(in))
	for _, r := range in {
		out = append(out, LogRejectedFile{Name: r.Name, Reason: r.Reason})
	}
	return out
}

// mapLogUploadError 将上传错误映射为明确的中文提示（技术细节只写日志）
func mapLogUploadError(err error) error {
	switch {
	case errors.Is(err, plugin.ErrLogBundleTooLarge):
		return pkgerrors.NewUserFacing(fmt.Errorf("日志略超匿名上限，请登录商城账号后重试"))
	case errors.Is(err, plugin.ErrLogUploadUnauthorized):
		return pkgerrors.NewUserFacing(fmt.Errorf("需要登录商城账号后上传日志"))
	case errors.Is(err, plugin.ErrLogUploadRateLimited):
		return pkgerrors.NewUserFacing(fmt.Errorf("上传过于频繁，请稍后再试"))
	}
	if pkgerrors.IsUserFacing(err) {
		return err
	}
	return pkgerrors.NewUserFacing(fmt.Errorf("日志上传失败，请检查网络连接后重试"))
}
