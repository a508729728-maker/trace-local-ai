package app

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	pkgerrors "github.com/a508729728-maker/trace-local-ai/internal/errors"
	"github.com/a508729728-maker/trace-local-ai/internal/kernel"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// DefaultUpdateCheckBaseURL 商城地址（软件更新检查来源，与 app_config 默认商城一致）
const DefaultUpdateCheckBaseURL = "https://chajian.hechugui.top"

// SoftwareID 商城软件 id（id=1 即主程序「合橱瑰・寻迹」）
const SoftwareID = "1"

// windowsPowerShellPath 返回系统 PowerShell 的绝对路径（SEC-007）。
// 更新换装通过 WMI 拉起脚本，若按 PATH 解析裸名 "powershell"，被植入同名程序的
// 工作目录/PATH 项可劫持换装进程。仅在 SystemRoot/windir 均缺失的异常环境才回退裸名，
// 保证更新流程不会因路径探测失败而中断。
func windowsPowerShellPath() string {
	for _, root := range []string{os.Getenv("SystemRoot"), os.Getenv("windir")} {
		if root == "" {
			continue
		}
		p := filepath.Join(root, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return "powershell"
}

// 更新阶段常量（UpdateProgress.Phase，前端据此切换弹窗 UI）
const (
	UpdatePhaseIdle        = "idle"        // 空闲
	UpdatePhaseDownloading = "downloading" // 下载中
	UpdatePhaseExtracting  = "extracting"  // 校验/解压中
	UpdatePhaseReady       = "ready"       // 更新包就绪，等待用户确认安装
	UpdatePhaseApplying    = "applying"    // 后台脚本安装中，应用即将退出
	UpdatePhaseError       = "error"       // 出错（Message 提示用户）
)

// UpdateProgressEvent 更新进度事件名（Go → 前端 EventsEmit）
const UpdateProgressEvent = "update:progress"

// 更新包防护上限：防 zip 炸弹 / 异常包
const (
	maxZipEntryCount = 10000   // 最大条目数
	maxUncompressed  = 4 << 30 // 最大解压总字节数（4GB）

	downloadTimeout  = 30 * time.Minute // 整个下载请求超时（更新包可达数百 MB）
	progressInterval = 300 * time.Millisecond
)

// UpdateCheckResult 应用更新检查结果（Wails 绑定返回结构）
type UpdateCheckResult struct {
	HasUpdate      bool   `json:"has_update"`
	CurrentVersion string `json:"current_version"`
	LatestVersion  string `json:"latest_version"`
	DownloadURL    string `json:"download_url"`
	ReleaseNotes   string `json:"release_notes"`
	ErrorMessage   string `json:"error_message,omitempty"`
}

// UpdateProgress 自更新进度状态（经 update:progress 事件推送 / GetUpdateState 查询）
type UpdateProgress struct {
	Phase      string  `json:"phase"`
	Downloaded int64   `json:"downloaded"`
	Total      int64   `json:"total"` // 服务器未返回 Content-Length 时为 0，前端按不确定进度处理
	Percent    float64 `json:"percent"`
	Message    string  `json:"message"`
}

// UpdateService 应用自更新服务（Wails 绑定）：
// 检查更新 → 内建下载（带进度）→ CRC 校验 + 白名单解压到暂存区 → 用户确认 →
// 后台脚本等待本进程退出后换装并重启，全程用户只需「立即更新」「重启并安装」两次点击。
type UpdateService struct {
	k       *kernel.Kernel
	baseURL string

	dirOverride string // 数据目录覆写（测试注入用；空则走 kernel 数据目录）

	mu     sync.Mutex
	ctx    context.Context
	quit   AppQuitter         // 退出回调（组合根注入 windowSvc，置位强制退出标志跳过关闭询问）
	state  UpdateProgress     // 当前更新状态机
	cancel context.CancelFunc // 当前下载的取消句柄

	// signatureVerifier 更新包 Ed25519 验签闭包（D-SEC-001，构造期由组合根注入，
	// 复用商城 TOFU 公钥）；为 nil 且服务端下发了签名时 fail-closed 拒绝安装，
	// 防止组合根漏注入静默绕过验签。非绑定方法，故不违反 Wails JSON 契约。
	signatureVerifier func(zipPath string, signatureBase64 string) error
}

// AppQuitter 应用退出能力抽象（由组合根注入，通常为 *WindowService）。
// 用接口而非 func 参数：UpdateService 是 Wails 绑定服务，导出方法参数须 JSON 可序列化。
type AppQuitter interface {
	QuitApp()
}

// NewUpdateService 创建自更新服务
// verifier 为更新包 Ed25519 验签闭包（组合根经 kernel.GetUpdatePackageVerifier 注入；
// 构造期注入而非导出 setter，避免 func 参数违反 Wails 绑定 JSON 契约）。
func NewUpdateService(k *kernel.Kernel, verifier func(zipPath string, signatureBase64 string) error) *UpdateService {
	return &UpdateService{k: k, baseURL: DefaultUpdateCheckBaseURL, state: UpdateProgress{Phase: UpdatePhaseIdle}, signatureVerifier: verifier}
}

// SetContext 注入 Wails 上下文（OnStartup 调用，用于 EventsEmit / Quit）
func (s *UpdateService) SetContext(ctx context.Context) {
	s.mu.Lock()
	s.ctx = ctx
	s.mu.Unlock()
}

// SetQuitTarget 注入退出回调（组合根注入 windowSvc）
func (s *UpdateService) SetQuitTarget(q AppQuitter) {
	s.mu.Lock()
	s.quit = q
	s.mu.Unlock()
}

func (s *UpdateService) getContext() context.Context {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx == nil {
		return context.Background()
	}
	return s.ctx
}

// GetUpdateState 查询当前更新状态（前端刷新/重进页面时同步用）
func (s *UpdateService) GetUpdateState() UpdateProgress {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// ===== 目录约定（均位于用户数据目录，绝不触碰安装目录外的用户文件） =====
// data/updates/download.zip        下载的更新包（portable zip）
// data/updates/download.zip.part   下载临时文件
// data/updates/staging/            白名单解压暂存区
// data/updates/apply_update.bat    后台换装脚本（执行完自删）

func (s *UpdateService) updatesDir() string {
	dir := s.dirOverride
	if dir == "" {
		dir = s.k.GetDataDirectory()
	}
	return filepath.Join(dir, "updates")
}
func (s *UpdateService) zipPath() string    { return filepath.Join(s.updatesDir(), "download.zip") }
func (s *UpdateService) stagingDir() string { return filepath.Join(s.updatesDir(), "staging") }
func (s *UpdateService) batPath() string    { return filepath.Join(s.updatesDir(), "apply_update.bat") }

// applyFlagPath 安装脚本启动哨兵：bat 一开始运行就写入，主程序轮询到它才退出。
// 退出过早会让 Job Object 终结时连带杀掉尚未完成替换的安装脚本（见 applyUpdate）。
func (s *UpdateService) applyFlagPath() string {
	return filepath.Join(s.updatesDir(), "apply.started.flag")
}

// CheckForUpdate 检查主程序是否有新版本。
// 调用商城 /api/software/check 接口，版本对比由服务端完成（id=1 即主程序）。
// 网络失败等异常不向上抛错，而是写入 ErrorMessage，供前端静默降级、不打扰用户。
func (s *UpdateService) CheckForUpdate() UpdateCheckResult {
	result := UpdateCheckResult{
		CurrentVersion: kernel.AppVersion,
		DownloadURL:    s.baseURL + "/api/software/" + SoftwareID + "/download",
	}

	// 下载统计指纹：同一设备 24h 内重复下载只计 1 次。
	// 指纹持久化到数据目录 device_id 文件，服务端只存哈希，不含个人信息。
	if fp := utils.DeviceID(s.k.GetDataDirectory(), nil); fp != "" {
		result.DownloadURL += "?fp=" + fp
	}

	current := normalizeVersion(kernel.AppVersion)
	if current == "" {
		result.ErrorMessage = "当前版本号为空，无法检查更新"
		return result
	}

	installed, _ := json.Marshal([]map[string]string{{"id": SoftwareID, "version": current}})
	checkURL := fmt.Sprintf("%s/api/software/check?installed=%s", s.baseURL, url.QueryEscape(string(installed)))

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get(checkURL)
	if err != nil {
		result.ErrorMessage = "检查更新失败，请检查网络后重试"
		return result
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		result.ErrorMessage = "读取更新数据失败"
		return result
	}

	var wrapper struct {
		Success bool `json:"success"`
		Data    struct {
			Updates []struct {
				SoftwareID    string `json:"softwareId"`
				LatestVersion string `json:"latestVersion"`
				ReleaseNotes  string `json:"releaseNotes"`
				HasUpdate     bool   `json:"hasUpdate"`
			} `json:"updates"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &wrapper); err != nil {
		result.ErrorMessage = "解析更新数据失败"
		return result
	}

	for _, u := range wrapper.Data.Updates {
		if u.SoftwareID == SoftwareID && u.HasUpdate {
			result.HasUpdate = true
			result.LatestVersion = u.LatestVersion
			result.ReleaseNotes = u.ReleaseNotes
			break
		}
	}
	return result
}

// DownloadUpdate 开始下载更新包（异步：立即返回，进度经 update:progress 事件推送）。
// 下载完成后自动校验 zip 完整性（CRC）并按白名单解压到暂存区，就绪后进入 ready 阶段。
func (s *UpdateService) DownloadUpdate(downloadURL string) error {
	if err := s.downloadUpdate(downloadURL); err != nil {
		return s.convergeExportError(err)
	}
	return nil
}

// downloadUpdate 下载流程内部实现（导出壳 DownloadUpdate 负责出口收敛，见 convergeExportError）
func (s *UpdateService) downloadUpdate(downloadURL string) error {
	if downloadURL == "" {
		return pkgerrors.NewUserFacing(fmt.Errorf("下载地址为空"))
	}
	// 更新源白名单（D-SEC-001）：绑定方法对 WebView 内所有 JS 开放，
	// 必须强制 https 且主机与更新检查源一致，防止渲染层被注入后借任意 URL 拉取包体
	if err := s.validateUpdateDownloadURL(downloadURL); err != nil {
		return err
	}
	s.mu.Lock()
	switch s.state.Phase {
	case UpdatePhaseDownloading, UpdatePhaseExtracting, UpdatePhaseApplying:
		s.mu.Unlock()
		return pkgerrors.NewUserFacing(fmt.Errorf("更新正在进行中，请稍候"))
	case UpdatePhaseReady:
		// 更新包已就绪时禁止重新下载：download 开头会清理暂存区，重复下载会丢掉就绪包
		s.mu.Unlock()
		return pkgerrors.NewUserFacing(fmt.Errorf("更新包已就绪，请先执行安装"))
	}
	s.mu.Unlock()

	// 先取上下文再上锁写回 cancel 句柄：
	// getContext 内部也要锁 s.mu，持锁调用会自死锁
	ctx, cancel := context.WithCancel(s.getContext())
	s.mu.Lock()
	s.cancel = cancel
	s.mu.Unlock()

	s.setState(UpdateProgress{Phase: UpdatePhaseDownloading, Message: "正在连接更新服务器…"})
	go s.runUpdateFlow(ctx, downloadURL)
	return nil
}

// CancelDownload 取消进行中的下载，回到空闲状态
func (s *UpdateService) CancelDownload() error {
	if err := s.cancelDownload(); err != nil {
		return s.convergeExportError(err)
	}
	return nil
}

func (s *UpdateService) cancelDownload() error {
	s.mu.Lock()
	phase := s.state.Phase
	cancel := s.cancel
	s.cancel = nil
	s.mu.Unlock()
	if phase != UpdatePhaseDownloading || cancel == nil {
		return pkgerrors.NewUserFacing(fmt.Errorf("当前没有正在进行的下载"))
	}
	cancel()
	return nil
}

// validateUpdateDownloadURL 校验更新包下载地址：scheme 与 host 必须与更新检查源
// （baseURL，生产固定为 https://chajian.hechugui.top）完全一致，
// 其余 scheme / 主机一律拒绝
func (s *UpdateService) validateUpdateDownloadURL(downloadURL string) error {
	u, err := url.Parse(downloadURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return pkgerrors.NewUserFacing(fmt.Errorf("更新包下载地址非法"))
	}
	base, err := url.Parse(s.baseURL)
	if err != nil || u.Host != base.Host || u.Scheme != base.Scheme {
		return pkgerrors.NewUserFacing(fmt.Errorf("更新包下载地址不在可信更新源内"))
	}
	return nil
}

// runUpdateFlow 下载 → 校验解压 → ready（失败经事件推送 error 阶段，不打断前端）
func (s *UpdateService) runUpdateFlow(ctx context.Context, downloadURL string) {
	defer func() {
		s.mu.Lock()
		s.cancel = nil
		s.mu.Unlock()
	}()
	if err := s.download(ctx, downloadURL); err != nil {
		if ctx.Err() != nil {
			// 用户取消 → 回到空闲
			s.setState(UpdateProgress{Phase: UpdatePhaseIdle})
			return
		}
		s.logWarn("update flow failed: %v", err) // 技术细节（%w 链/状态码/路径）只进日志
		s.setState(UpdateProgress{Phase: UpdatePhaseError, Message: userMessage(err)})
	}
}

func (s *UpdateService) download(ctx context.Context, downloadURL string) error {
	dir := s.updatesDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("创建更新目录失败: %w", err), pkgerrors.ErrUpdateDownloadFail)
	}
	// 清理上次残留（旧暂存区 / 旧安装包 / 残缺临时文件）
	_ = os.RemoveAll(s.stagingDir())
	_ = os.Remove(s.zipPath())

	partPath := s.zipPath() + ".part"
	_ = os.Remove(partPath)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("构造下载请求失败: %w", err), pkgerrors.ErrUpdateDownloadFail)
	}
	req.Header.Set("User-Agent", "github.com/a508729728-maker/trace-local-ai/"+kernel.AppVersion)

	client := &http.Client{Timeout: downloadTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("连接更新服务器失败: %w", err), pkgerrors.ErrUpdateDownloadFail)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		s.logWarn("update server returned unexpected status: %d", resp.StatusCode)
		return pkgerrors.WrapWithCode(fmt.Errorf("更新服务器返回异常状态，请稍后重试"), pkgerrors.ErrUpdateDownloadFail)
	}

	// D-SEC-001：捕获服务端完整性/来源声明（下载响应头）
	expectedHash := strings.TrimSpace(resp.Header.Get("X-Software-Hash"))
	signatureB64 := strings.TrimSpace(resp.Header.Get("X-Software-Signature"))

	out, err := os.Create(partPath)
	if err != nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("创建下载临时文件失败: %w", err), pkgerrors.ErrUpdateDownloadFail)
	}

	total := max64(resp.ContentLength, 0)
	var downloaded int64
	buf := make([]byte, 256<<10)
	lastEmit := time.Now()
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				out.Close()
				return pkgerrors.WrapWithCode(fmt.Errorf("写入下载文件失败: %w", werr), pkgerrors.ErrUpdateDownloadFail)
			}
			downloaded += int64(n)
			if time.Since(lastEmit) >= progressInterval {
				lastEmit = time.Now()
				s.emitProgress(UpdatePhaseDownloading, downloaded, total)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			out.Close()
			return pkgerrors.WrapWithCode(fmt.Errorf("下载数据流中断: %w", rerr), pkgerrors.ErrUpdateDownloadFail)
		}
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return pkgerrors.WrapWithCode(fmt.Errorf("保存下载文件失败: %w", err), pkgerrors.ErrUpdateDownloadFail)
	}
	if err := out.Close(); err != nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("保存下载文件失败: %w", err), pkgerrors.ErrUpdateDownloadFail)
	}

	// 100% 收尾进度
	s.emitProgress(UpdatePhaseDownloading, downloaded, total)

	// part → zip（Windows 下目标已存在时 Rename 会失败，先删后移）
	if err := os.Rename(partPath, s.zipPath()); err != nil {
		_ = os.Remove(s.zipPath())
		if err2 := os.Rename(partPath, s.zipPath()); err2 != nil {
			return pkgerrors.WrapWithCode(fmt.Errorf("保存更新包失败: %w", err2), pkgerrors.ErrUpdateDownloadFail)
		}
	}

	// D-SEC-001：完整性（SHA256）与来源（Ed25519 签名 + TOFU 公钥）双重校验，
	// 任一失败即删除坏包并中止（用户可重新下载）
	if err := s.verifyUpdatePackage(s.zipPath(), expectedHash, signatureB64); err != nil {
		_ = os.Remove(s.zipPath())
		return err
	}

	// 校验 + 白名单解压
	s.setState(UpdateProgress{Phase: UpdatePhaseExtracting, Downloaded: downloaded, Total: total, Percent: 100, Message: "正在校验更新包…"})
	if err := s.extractUpdate(); err != nil {
		_ = os.Remove(s.zipPath()) // 坏包清理，允许直接重试
		return err
	}
	s.setState(UpdateProgress{Phase: UpdatePhaseReady, Message: "更新已就绪，可重启安装"})
	return nil
}

// verifyUpdatePackage 更新包完整性与来源校验（D-SEC-001 / SEC-001）：
//  1. SHA256 与服务端 X-Software-Hash 声明比对——存在即强校验；缺失时记告警，
//     由 Ed25519 签名兜底（签名覆盖整包，攻击者无法伪造）；
//  2. Ed25519 分离签名验证（X-Software-Signature）——公钥经商城客户端 TOFU 首次固定后复用。
//     **签名缺失一律 fail-closed 拒绝安装**：若允许「无签名放行」，攻陷更新源即可省略响应头
//     绕过全部校验（哈希由同一更新源下发，可被一并伪造），校验形同虚设。
func (s *UpdateService) verifyUpdatePackage(zipPath, expectedHash, signatureB64 string) error {
	if expectedHash != "" {
		sum, err := sha256File(zipPath)
		if err != nil {
			return pkgerrors.WrapWithCode(fmt.Errorf("计算更新包哈希失败: %w", err), pkgerrors.ErrUpdateVerifyFail)
		}
		if !strings.EqualFold(sum, expectedHash) {
			return pkgerrors.WrapWithCode(fmt.Errorf("更新包完整性校验失败，文件可能在传输中被篡改，请重新下载"), pkgerrors.ErrUpdateVerifyFail)
		}
	} else {
		s.logWarn("更新响应未携带 X-Software-Hash，改由 Ed25519 签名兜底完整性")
	}

	if signatureB64 == "" {
		return pkgerrors.WrapWithCode(fmt.Errorf("更新包缺少数字签名，已拒绝安装（请更新到已签名的发布版本）"), pkgerrors.ErrUpdateVerifyFail)
	}

	s.mu.Lock()
	verifier := s.signatureVerifier
	s.mu.Unlock()
	if verifier == nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("更新包含签名但本机验证器未就绪，已中止安装（请重启应用后重试）"), pkgerrors.ErrUpdateVerifyFail)
	}
	if err := verifier(zipPath, signatureB64); err != nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("更新包签名验证失败: %w", err), pkgerrors.ErrUpdateVerifyFail)
	}
	s.logInfo("更新包 SHA256 与 Ed25519 签名校验均通过")
	return nil
}

// logWarn / logInfo 更新服务日志（kernel 未注入或 logger 不可用时静默降级）
func (s *UpdateService) logWarn(format string, a ...any) {
	if s.k == nil {
		return
	}
	if lg := s.k.GetLogger(); lg != nil {
		lg.Warnf("[Update] "+format, a...)
	}
}
func (s *UpdateService) logInfo(format string, a ...any) {
	if s.k == nil {
		return
	}
	if lg := s.k.GetLogger(); lg != nil {
		lg.Infof("[Update] "+format, a...)
	}
}

// userMessage 收敛错误为可展示给用户的消息：UserFacing 透传，
// 其余走码→话术翻译；技术细节只保留在日志
func userMessage(err error) string {
	if pkgerrors.IsUserFacing(err) {
		return err.Error()
	}
	return pkgerrors.ErrorMessage(pkgerrors.GetCode(err))
}

// convergeUserError 收敛 Wails 导出方法出口错误：UserFacing 纯净话术透传，
// 其余按错误码翻译为中文话术，技术细节只保留在日志
func convergeUserError(err error) error {
	if err == nil || pkgerrors.IsUserFacing(err) {
		return err
	}
	return pkgerrors.NewUserFacing(fmt.Errorf("%s", pkgerrors.ErrorMessage(pkgerrors.GetCode(err))))
}

// convergeExportError Wails 导出方法出口收敛：UserFacing 纯净话术透传，
// 其余按错误码翻译为中文话术，技术细节（%w 链/路径/枚举值）只进日志
func (s *UpdateService) convergeExportError(err error) error {
	s.logWarn("update operation failed: %v", err)
	return convergeUserError(err)
}

// sha256File 计算文件 SHA256（流式读取，避免大包整体载入内存）
func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// extractUpdate 校验 zip（CRC 完整性 + 防路径穿越 + 防炸弹）并按白名单解压到暂存区。
// 白名单：*.exe / *.dll 与 themes/**；data/logs 等其余内容一律跳过，绝不覆盖用户数据。
// 兼容更新包内层单一根目录（如 portable/）：自动定位主程序所在层级为根。
func (s *UpdateService) extractUpdate() error {
	zr, err := zip.OpenReader(s.zipPath())
	if err != nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("更新包损坏或格式不正确: %w", err), pkgerrors.ErrUpdateApplyFail)
	}
	defer zr.Close()

	if len(zr.File) > maxZipEntryCount {
		s.logWarn("update zip entry count exceeded limit: %d", len(zr.File))
		return pkgerrors.WrapWithCode(fmt.Errorf("更新包内容异常，超出安全限制"), pkgerrors.ErrUpdateVerifyFail)
	}
	prefix := detectRootPrefix(zr.File)
	mainEntry := prefix + "hechugui-xunji.exe"
	var totalSize uint64
	foundMain := false
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		totalSize += f.UncompressedSize64
		if normalizeZipEntryName(f.Name) == mainEntry {
			foundMain = true
		}
	}
	if !foundMain {
		return pkgerrors.WrapWithCode(fmt.Errorf("更新包缺少主程序文件，请检查更新包"), pkgerrors.ErrUpdateApplyFail)
	}
	if totalSize > maxUncompressed {
		return pkgerrors.WrapWithCode(fmt.Errorf("更新包解压体积超出安全限制"), pkgerrors.ErrUpdateApplyFail)
	}

	staging := s.stagingDir()
	if err := os.RemoveAll(staging); err != nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("清理暂存目录失败: %w", err), pkgerrors.ErrUpdateApplyFail)
	}
	if err := os.MkdirAll(staging, 0o755); err != nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("创建暂存目录失败: %w", err), pkgerrors.ErrUpdateApplyFail)
	}

	lastEmit := time.Now()
	for i, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		rel := strings.TrimPrefix(normalizeZipEntryName(f.Name), prefix)
		if err := checkZipEntryName(rel); err != nil {
			s.logWarn("update zip contains suspicious entry path: %s", rel)
			return err
		}
		if !updateWhitelisted(rel) {
			continue // data/logs 等非白名单内容跳过
		}
		if err := extractZipFile(f, rel, staging); err != nil {
			s.logWarn("extract update entry failed: %s: %v", rel, err)
			return err
		}
		if time.Since(lastEmit) >= progressInterval {
			lastEmit = time.Now()
			percent := float64(i) * 100 / float64(len(zr.File))
			s.setState(UpdateProgress{Phase: UpdatePhaseExtracting, Percent: percent, Message: "正在解压更新包…"})
		}
	}
	if _, err := os.Stat(filepath.Join(staging, "hechugui-xunji.exe")); err != nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("更新包解压后缺少主程序"), pkgerrors.ErrUpdateApplyFail)
	}
	return nil
}

// normalizeZipEntryName 把 zip 条目名归一化为正斜杠路径。
// 必要性：Windows PowerShell 5.1 的 Compress-Archive 底层是 .NET Framework 的
// ZipFile.CreateFromDirectory，嵌套路径会写成反斜杠（如 marketplace\key.pem），
// 不归一化会被下面的路径校验误判为异常路径而中止整个安装。
func normalizeZipEntryName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	for strings.HasPrefix(name, "./") {
		name = name[2:]
	}
	return name
}

// detectRootPrefix 若 zip 内所有文件都位于同一内层目录（如 portable/xxx），返回该目录前缀 "portable/"；否则返回 ""
func detectRootPrefix(files []*zip.File) string {
	prefix := ""
	for _, f := range files {
		if f.FileInfo().IsDir() {
			continue
		}
		name := normalizeZipEntryName(f.Name)
		i := strings.IndexByte(name, '/')
		if i < 0 {
			return "" // 根下直接有文件 → 无内层目录
		}
		p := name[:i+1]
		if prefix == "" {
			prefix = p
		} else if prefix != p {
			return ""
		}
	}
	return prefix
}

// checkZipEntryName 防 zip 路径穿越（绝对路径 / 盘符 / .. 段）。
// 入参允许反斜杠分隔（自动归一化），归一化后再校验，因此合法的 Windows 打包
// 产物不会被误拒，而 `..` 段、盘符这类穿越路径依旧无法通过。
func checkZipEntryName(name string) error {
	if name = normalizeZipEntryName(name); name == "" ||
		strings.HasPrefix(name, "/") || strings.Contains(name, ":") ||
		strings.Contains(name, "..") {
		return pkgerrors.WrapWithCode(fmt.Errorf("更新包含异常路径，已中止安装"), pkgerrors.ErrUpdateApplyFail)
	}
	return nil
}

// updateWhitelisted 更新覆盖白名单：仅放行可执行/动态库与主题资源，
// data/logs/plugins 等用户数据与运行时目录一律不放行。
func updateWhitelisted(relSlash string) bool {
	lower := strings.ToLower(relSlash)
	if strings.HasPrefix(lower, "themes/") {
		return true
	}
	return strings.HasSuffix(lower, ".exe") || strings.HasSuffix(lower, ".dll")
}

// extractZipFile 解压单个条目到暂存区，边解压边校验 CRC，失败即中止
func extractZipFile(f *zip.File, relName, staging string) error {
	rc, err := f.Open()
	if err != nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("读取更新包失败: %w", err), pkgerrors.ErrUpdateApplyFail)
	}
	defer rc.Close()

	dst := filepath.Join(staging, filepath.FromSlash(relName))
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("创建更新目录失败: %w", err), pkgerrors.ErrUpdateApplyFail)
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("写入更新文件失败: %w", err), pkgerrors.ErrUpdateApplyFail)
	}
	hasher := crc32.NewIEEE()
	if _, err := io.Copy(io.MultiWriter(out, hasher), rc); err != nil {
		out.Close()
		// 标准库在读取流中先行检出 CRC 不符，同样归一为完整性校验失败
		if errors.Is(err, zip.ErrChecksum) {
			_ = os.Remove(dst)
			return pkgerrors.WrapWithCode(fmt.Errorf("更新包完整性校验失败，请重新下载"), pkgerrors.ErrUpdateVerifyFail)
		}
		return pkgerrors.WrapWithCode(fmt.Errorf("解压更新文件失败: %w", err), pkgerrors.ErrUpdateApplyFail)
	}
	if err := out.Close(); err != nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("保存更新文件失败: %w", err), pkgerrors.ErrUpdateApplyFail)
	}
	if hasher.Sum32() != f.CRC32 {
		_ = os.Remove(dst)
		return pkgerrors.WrapWithCode(fmt.Errorf("更新包完整性校验失败，请重新下载"), pkgerrors.ErrUpdateVerifyFail)
	}
	return nil
}

// ApplyUpdate 用户确认安装：生成后台换装脚本（等待本进程退出 → 白名单覆盖 → 清理 → 重启），
// 以隐藏窗口拉起脚本后退出应用。脚本执行期间用户无需任何操作。
func (s *UpdateService) ApplyUpdate() error {
	if err := s.applyUpdate(); err != nil {
		return s.convergeExportError(err)
	}
	return nil
}

func (s *UpdateService) applyUpdate() error {
	// 立即原子占位 Applying：占位与拉起脚本之间不能留窗口，否则并发第二次调用
	// 会再次通过 Ready 检查并拉起两个安装脚本；中途失败回退 Ready 允许重试
	s.mu.Lock()
	if s.state.Phase != UpdatePhaseReady {
		s.mu.Unlock()
		return pkgerrors.WrapWithCode(fmt.Errorf("更新包尚未就绪，请等待当前流程完成或重新下载"), pkgerrors.ErrUpdateApplyFail)
	}
	s.state = UpdateProgress{Phase: UpdatePhaseApplying, Message: "正在退出并安装更新…"}
	ctx := s.ctx
	s.mu.Unlock()
	if ctx != nil {
		runtime.EventsEmit(ctx, UpdateProgressEvent, s.state)
	}

	// fail 应用阶段失败统一处理：回退 Ready 允许重试；技术性失败落码 ErrUpdateApplyFail
	//（%w 链细节留在错误链上进日志，出口按码翻译），已标记 UserFacing 的纯净话术透传
	fail := func(err error) error {
		s.logWarn("apply update failed: %v", err)
		s.setState(UpdateProgress{Phase: UpdatePhaseReady, Message: "更新已就绪，可重启安装"})
		if pkgerrors.IsUserFacing(err) {
			return err
		}
		return pkgerrors.WrapWithCode(err, pkgerrors.ErrUpdateApplyFail)
	}

	staging := s.stagingDir()
	if _, err := os.Stat(filepath.Join(staging, "hechugui-xunji.exe")); err != nil {
		s.logWarn("staging main program missing: %v", err)
		return fail(pkgerrors.NewUserFacing(fmt.Errorf("暂存区缺少更新主程序，请重新下载")))
	}

	selfPath, err := os.Executable()
	if err != nil {
		return fail(fmt.Errorf("定位当前程序失败: %w", err))
	}
	selfName := filepath.Base(selfPath)
	targetDir := filepath.Dir(selfPath)

	// 枚举暂存区白名单文件 → 生成逐文件覆盖命令（不用整目录镜像，避免误删/误覆盖
	// 安装目录中白名单之外的内容）
	copyLines, err := buildCopyScript(staging, targetDir)
	if err != nil {
		return fail(fmt.Errorf("生成安装脚本失败: %w", err))
	}
	if len(copyLines) == 0 {
		return fail(pkgerrors.NewUserFacing(fmt.Errorf("暂存区没有可安装的更新文件，请重新下载")))
	}

	if err := s.writeApplyScript(selfName, targetDir, copyLines); err != nil {
		return fail(fmt.Errorf("写入安装脚本失败: %w", err))
	}

	// 清掉上次更新可能残留的哨兵（上次异常退出未清），避免本次轮询立刻误判就绪
	_ = os.Remove(s.applyFlagPath())

	// 通过 WMI 代理拉起安装脚本：Win32_Process.Create 创建的进程父进程是系统
	// WmiPrvSE.exe，因此安装脚本彻底脱离主程序进程树——主程序即使运行在 Job
	// Object 中（IDE/终端拉起的进程树），退出时 Job 终结也不会连带杀掉安装脚本。
	// （此前直接 cmd.Start() 拉起：bat 作为子进程随主程序一起被 Job 终结，
	// 替换从未执行，重启后版本不变 → 反复检测更新 → 死循环。）
	wmiCmd := fmt.Sprintf(
		`Invoke-CimMethod -ClassName Win32_Process -MethodName Create -Arguments @{CommandLine='cmd /c "%s"'}`,
		s.batPath())
	cmd := exec.Command(windowsPowerShellPath(), "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", wmiCmd)
	cmd.SysProcAttr = utils.HiddenSysProcAttr()
	if err := cmd.Start(); err != nil {
		return fail(fmt.Errorf("启动安装脚本失败: %w", err))
	}
	// 不等待脚本：脚本会在本进程退出后自行继续

	// 等待哨兵确认安装脚本已脱离本进程树开始运行，再退出主程序；
	// 超时兜底（如 WMI 服务异常）仍退出，避免更新流程卡死。
	go func() {
		flagPath := s.applyFlagPath()
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(flagPath); err == nil {
				break
			}
			time.Sleep(150 * time.Millisecond)
		}
		s.mu.Lock()
		quit := s.quit
		s.mu.Unlock()
		if quit != nil {
			quit.QuitApp()
			return
		}
		runtime.Quit(s.getContext())
	}()
	return nil
}

// buildCopyScript 遍历暂存区生成逐文件覆盖命令（先建父目录再 copy），仅白名单文件
func buildCopyScript(staging, targetDir string) ([]string, error) {
	var lines []string
	err := filepath.WalkDir(staging, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(staging, path)
		if err != nil {
			return err
		}
		if !updateWhitelisted(filepath.ToSlash(rel)) {
			return nil
		}
		dst := filepath.Join(targetDir, rel)
		dstDir := filepath.Dir(dst)
		lines = append(lines,
			fmt.Sprintf(`if not exist "%s" mkdir "%s"`, dstDir, dstDir),
			fmt.Sprintf(`copy /Y "%s" "%s" >nul`, path, dst),
		)
		return nil
	})
	return lines, err
}

// writeApplyScript 生成 apply_update.bat：
//   - 等待主程序退出：tasklist 按 PID + 映像名双重过滤，不依赖系统语言，且免疫 PID 复用竞态；
//   - 安装目录路径可能含括号（如 (go)）→ 含路径的命令一律置于括号块之外，循环体内不含路径；
//   - 脚本自删（del 自身）必须是最后一行。
func (s *UpdateService) writeApplyScript(selfName, targetDir string, copyLines []string) error {
	var b strings.Builder
	b.WriteString("@echo off\r\n")
	b.WriteString("setlocal\r\n")
	fmt.Fprintf(&b, "set \"HOSTPID=%d\"\r\n", os.Getpid())
	fmt.Fprintf(&b, "set \"SELFNAME=%s\"\r\n", selfName)
	b.WriteString("\r\n")
	// 首行写启动哨兵：主程序轮询到该文件才退出（保证脚本已脱离主程序 Job 被拉起）
	fmt.Fprintf(&b, "echo %%RANDOM%%> \"%s\"\r\n", s.applyFlagPath())
	b.WriteString("\r\n")
	b.WriteString("rem 等待主程序退出（PID + 映像名双重过滤，不依赖系统语言）\r\n")
	b.WriteString(":wait_exit\r\n")
	b.WriteString("tasklist /FI \"PID eq %HOSTPID%\" /FI \"IMAGENAME eq %SELFNAME%\" | find /I \"%SELFNAME%\" >nul\r\n")
	b.WriteString("if %errorlevel%==0 (\r\n")
	b.WriteString("    ping -n 2 127.0.0.1 >nul\r\n")
	b.WriteString("    goto wait_exit\r\n")
	b.WriteString(")\r\n")
	b.WriteString("\r\n")
	b.WriteString("rem 白名单覆盖更新文件\r\n")
	for _, line := range copyLines {
		b.WriteString(line + "\r\n")
	}
	b.WriteString("\r\n")
	b.WriteString("rem 清理暂存区与安装包\r\n")
	fmt.Fprintf(&b, "rd /s /q \"%s\"\r\n", s.stagingDir())
	fmt.Fprintf(&b, "del /f /q \"%s\" >nul 2>&1\r\n", s.zipPath())
	fmt.Fprintf(&b, "del /f /q \"%s.part\" >nul 2>&1\r\n", s.zipPath())
	fmt.Fprintf(&b, "del /f /q \"%s\" >nul 2>&1\r\n", s.applyFlagPath())
	b.WriteString("\r\n")
	b.WriteString("rem 拉起新版本\r\n")
	b.WriteString("ping -n 2 127.0.0.1 >nul\r\n")
	fmt.Fprintf(&b, "start \"\" \"%s\"\r\n", filepath.Join(targetDir, "hechugui-xunji.exe"))
	fmt.Fprintf(&b, "del /f /q \"%s\"\r\n", s.batPath())
	return os.WriteFile(s.batPath(), []byte(b.String()), 0o644)
}

// setState 更新状态机并向前端推送事件
func (s *UpdateService) setState(p UpdateProgress) {
	s.mu.Lock()
	s.state = p
	ctx := s.ctx
	s.mu.Unlock()
	if ctx != nil {
		runtime.EventsEmit(ctx, UpdateProgressEvent, p)
	}
}

// emitProgress 下载进度（调用方已做 300ms 节流）
func (s *UpdateService) emitProgress(phase string, downloaded, total int64) {
	var percent float64
	if total > 0 {
		percent = float64(downloaded) * 100 / float64(total)
	}
	s.setState(UpdateProgress{Phase: phase, Downloaded: downloaded, Total: total, Percent: percent})
}

// normalizeVersion 规范化版本号：去除 v/V 前缀与首尾空白
func normalizeVersion(v string) string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "v")
	v = strings.TrimPrefix(v, "V")
	return v
}

// max64 返回较大值
func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
