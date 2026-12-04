package pickup

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yalue/onnxruntime_go"
)

const (
	ocrDetModel = "det.onnx"
	ocrRecModel = "rec.onnx"
	ocrDictFile = "ppocr_keys_v1.txt"

	ocrDetMaxSide = 1280 // 检测输入最长边（v0.1.7: 960→1280，大屏小字场景能检出更多文本框）
	ocrDetThresh  = 0.3  // 概率图阈值
	ocrDetMinArea = 60   // 最小文本框面积（px）
	ocrRecHeight  = 48   // 识别输入高度

	ocrRecMaxWidth      = 320  // 识别输入最大宽度（首次尝试，与训练宽度一致）
	ocrRecRetryMaxWidth = 1280 // 解码为空时的放宽重试上限（v0.1.7: 800→1280，大屏小字适配）
	ocrRecSegMaxW       = 768  // 长行切段阈值：naturalW 超过此值按列投影切段识别（v0.1.7 新增）
)

// OCRService 本地 OCR 引擎（PaddleOCR PP-OCRv4 ONNX：检测 + 识别）
// 模型缺失时降级：识别接口返回明确错误，不阻塞插件其他功能。
type OCRService struct {
	rt *Runtime
	mu sync.Mutex

	// preferCloud 无 UI 场景（剪贴板插件）的引擎策略：显式引擎为 mobile 且
	// 主程序云配置存在时自动升级为云端识别（失败回退本地），实现「一处配置处处生效」。
	preferCloud bool

	detSess *onnxruntime_go.DynamicAdvancedSession
	recSess *onnxruntime_go.DynamicAdvancedSession
	dict    []string
	envInit bool

	// migrateOnce 旧版插件级模型 → 共享目录的一次性迁移（并发触发只执行一次）
	migrateOnce sync.Once

	// recOutShape 识别模型声明的输出维度（动态维用 -1 表示）
	recOutShape []int64
}

// NewOCRService 创建 OCR 服务（惰性初始化，不立即加载模型）
func NewOCRService(rt *Runtime) *OCRService {
	return &OCRService{rt: rt}
}

// modelDir 返回模型根目录
func (o *OCRService) modelDir() string { return o.rt.ModelDir() }

// currentEngine 当前 OCR 引擎（mobile/server/cloud，持久化于 plugin_config/ocr.json）
func (o *OCRService) currentEngine() string { return o.rt.LoadOCREngine() }

// effectiveEngine 实际生效引擎：preferCloud 场景下显式 mobile + 云配置存在时升级为 cloud；
// 用户显式选择过引擎（共享配置存在）时完全尊重用户选择，不再自动升级。
func (o *OCRService) effectiveEngine() string {
	engine := o.currentEngine()
	if o.preferCloud && engine == ocrEngineMobile && !o.rt.EngineExplicitlySet() && o.rt.ResolveGlobalOCR() != nil {
		return ocrEngineCloud
	}
	return engine
}

// currentTier 当前引擎对应的本地模型档位
func (o *OCRService) currentTier() string { return localTierForEngine(o.currentEngine()) }

// sharedModelDirForTier 全插件共享的模型目录：<共享根>/models/<mobile|server>。
// 剪贴板/截图/全功能拾趣共用同一份模型，避免每个插件各下载一份（约 15MB×N）。
func (o *OCRService) sharedModelDirForTier(tier string) string {
	return filepath.Join(o.rt.sharedOCRDir(), "models", tier)
}

// legacyModelDirForTier 旧版插件级模型目录（mobile 在 model/ 根，server 在 model/server/）
func (o *OCRService) legacyModelDirForTier(tier string) string {
	if tier == ocrEngineServer {
		return filepath.Join(o.rt.ModelDir(), ocrEngineServer)
	}
	return o.rt.ModelDir()
}

// tierModelsReady 指定目录下 det/rec/dict 三件套是否齐全
func tierModelsReady(dir string) bool {
	return fileExists(filepath.Join(dir, ocrDetModel)) &&
		fileExists(filepath.Join(dir, ocrRecModel)) &&
		fileExists(filepath.Join(dir, ocrDictFile))
}

// readModelDir 识别时读取的模型目录：共享目录优先；迁移尚未完成时回退旧目录，
// 保证插件升级后无需重新下载模型即可继续识别。
func (o *OCRService) readModelDir(tier string) string {
	shared := o.sharedModelDirForTier(tier)
	if tierModelsReady(shared) {
		return shared
	}
	if legacy := o.legacyModelDirForTier(tier); legacy != shared && tierModelsReady(legacy) {
		return legacy
	}
	return shared
}

// writeModelDir 下载/导入的落点：始终写共享目录，实现一次下载多插件复用。
func (o *OCRService) writeModelDir(tier string) string {
	return o.sharedModelDirForTier(tier)
}

// migrateLegacyModels 首次运行时把旧版插件目录下的模型迁移到共享目录。
// 每个插件进程各迁移自己的一份；迁移成功后删除旧副本释放磁盘（删除失败仅告警，
// 文件可能仍被 ONNX 会话映射）。迁移失败时读取路径仍回退旧目录，不影响识别。
func (o *OCRService) migrateLegacyModels() {
	o.migrateOnce.Do(func() {
		names := []string{ocrDetModel, ocrRecModel, ocrDictFile}
		for _, tier := range []string{ocrEngineMobile, ocrEngineServer} {
			dst := o.sharedModelDirForTier(tier)
			if tierModelsReady(dst) {
				continue
			}
			src := o.legacyModelDirForTier(tier)
			if src == dst || !tierModelsReady(src) {
				continue
			}
			if err := os.MkdirAll(dst, 0755); err != nil {
				o.logWarnf("[OCR] Create shared model dir failed: %v", err)
				continue
			}
			migrated := true
			for _, n := range names {
				if err := copyFile(filepath.Join(src, n), filepath.Join(dst, n)); err != nil {
					o.logWarnf("[OCR] Migrate %s failed: %v", n, err)
					migrated = false
					break
				}
			}
			if !migrated {
				continue
			}
			o.logInfof("[OCR] Models migrated to shared dir: %s", dst)
			for _, n := range names {
				if err := os.Remove(filepath.Join(src, n)); err != nil {
					o.logWarnf("[OCR] Remove legacy model %s failed: %v", n, err)
				}
			}
		}
	})
}

// logInfof / logWarnf 日志（Logger 未注入时静默，测试环境安全）
func (o *OCRService) logInfof(format string, args ...interface{}) {
	if o.rt.Logger != nil {
		o.rt.Logger.Infof(format, args...)
	}
}

func (o *OCRService) logWarnf(format string, args ...interface{}) {
	if o.rt.Logger != nil {
		o.rt.Logger.Warnf(format, args...)
	}
}

// Status 返回模型就绪状态（含当前引擎/档位；cloud 档附云端配置可用性）
func (o *OCRService) Status() map[string]interface{} {
	engine := o.effectiveEngine()
	tier := localTierForEngine(engine)
	o.migrateLegacyModels()
	dir := o.readModelDir(tier)
	det := fileExists(filepath.Join(dir, ocrDetModel))
	rec := fileExists(filepath.Join(dir, ocrRecModel))
	dict := fileExists(filepath.Join(dir, ocrDictFile))
	var size int64
	for _, n := range []string{ocrDetModel, ocrRecModel} {
		if info, err := os.Stat(filepath.Join(dir, n)); err == nil {
			size += info.Size()
		}
	}
	st := map[string]interface{}{
		"engine":     engine,
		"tier":       tier,
		"det_ready":  det,
		"rec_ready":  rec,
		"dict_ready": dict,
		"ready":      det && rec && dict,
		"model_dir":  dir,
		"size_mb":    float64(size) / 1024 / 1024,
	}
	if engine == ocrEngineCloud {
		// 仅 cloud 档才解析云配置，避免非 cloud 档无谓的 RPC 往返
		if cfg := o.rt.ResolveGlobalOCR(); cfg != nil {
			st["cloud_ready"] = true
			st["cloud_model"] = cfg.Model
		} else {
			st["cloud_ready"] = false
		}
	}
	return st
}

// fileExists 文件是否存在
func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

// ==================== 模型下载 / 导入 ====================

// ocrDownloadMirrors 按档位组织的模型镜像源（依次尝试，自动回退）。
// 模型来自 RapidOCR PP-OCRv4；镜像顺序按国内可达性排列，首个可用镜像下载成功后停止。
// 注意：各仓库文件命名不同——ModelScope 用 ch_PP-OCRv4_*_mobile/server.onnx，
// HuggingFace 用 ch_PP-OCRv4_*_infer.onnx（同一模型，仅文件名不同）。
// 字典 ppocr_keys_v1.txt 两档通用（6623 字符，v4 mobile/server rec 完全一致）。
var ocrDownloadMirrors = map[string][][]string{
	"mobile": {
		// 镜像 1：ModelScope（阿里魔搭，国内直连，全部已验证可达）
		{
			"https://www.modelscope.cn/models/RapidAI/RapidOCR/resolve/master/onnx/PP-OCRv4/det/ch_PP-OCRv4_det_mobile.onnx",
			"https://www.modelscope.cn/models/RapidAI/RapidOCR/resolve/master/onnx/PP-OCRv4/rec/ch_PP-OCRv4_rec_mobile.onnx",
			"https://www.modelscope.cn/models/RapidAI/RapidOCR/resolve/master/paddle/PP-OCRv4/rec/ch_PP-OCRv4_rec_mobile/ppocr_keys_v1.txt",
		},
		// 镜像 2：hf-mirror.com（HuggingFace 国内镜像，det/rec 已验证）+
		//         ghfast.top GitHub 代理（dict 已验证）
		{
			"https://hf-mirror.com/SWHL/RapidOCR/resolve/main/PP-OCRv4/ch_PP-OCRv4_det_infer.onnx",
			"https://hf-mirror.com/SWHL/RapidOCR/resolve/main/PP-OCRv4/ch_PP-OCRv4_rec_infer.onnx",
			"https://ghfast.top/https://raw.githubusercontent.com/PaddlePaddle/PaddleOCR/main/ppocr/utils/ppocr_keys_v1.txt",
		},
		// 镜像 3：HuggingFace 直连（需 VPN/代理，末位兜底）+ ghfast.top dict
		{
			"https://huggingface.co/SWHL/RapidOCR/resolve/main/PP-OCRv4/ch_PP-OCRv4_det_infer.onnx",
			"https://huggingface.co/SWHL/RapidOCR/resolve/main/PP-OCRv4/ch_PP-OCRv4_rec_infer.onnx",
			"https://ghfast.top/https://raw.githubusercontent.com/PaddlePaddle/PaddleOCR/main/ppocr/utils/ppocr_keys_v1.txt",
		},
	},
	// server 档（预留开关，默认未启用）：URL 模式与 mobile 同源，
	// 启用前建议先 HEAD 验证可达性；det server ~100MB 下载耗时明显更长。
	"server": {
		{
			"https://www.modelscope.cn/models/RapidAI/RapidOCR/resolve/master/onnx/PP-OCRv4/det/ch_PP-OCRv4_det_server.onnx",
			"https://www.modelscope.cn/models/RapidAI/RapidOCR/resolve/master/onnx/PP-OCRv4/rec/ch_PP-OCRv4_rec_server.onnx",
			"https://ghfast.top/https://raw.githubusercontent.com/PaddlePaddle/PaddleOCR/main/ppocr/utils/ppocr_keys_v1.txt",
		},
		{
			"https://hf-mirror.com/SWHL/RapidOCR/resolve/main/PP-OCRv4/ch_PP-OCRv4_det_infer.onnx",
			"https://hf-mirror.com/SWHL/RapidOCR/resolve/main/PP-OCRv4/ch_PP-OCRv4_rec_infer.onnx",
			"https://ghfast.top/https://raw.githubusercontent.com/PaddlePaddle/PaddleOCR/main/ppocr/utils/ppocr_keys_v1.txt",
		},
	},
}

// DownloadModel 从镜像下载检测/识别/字典模型（失败自动切换下一镜像）。
// 全程持进程内锁 + 跨进程文件锁，防多插件并发重复下载；每下载一个文件推送进度事件。
func (o *OCRService) DownloadModel() error {
	o.mu.Lock()
	defer o.mu.Unlock()

	tier := o.currentTier()
	dir := o.writeModelDir(tier)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	// 跨进程锁：剪贴板/截图插件可能同时首次启动，只允许一个进程真正下载
	release, err := acquireOCRLock(dir)
	if err != nil {
		o.rt.Emit("ocr:model-download", map[string]interface{}{"stage": "failed", "message": err.Error()})
		return err
	}
	defer release()
	// 等锁期间另一进程可能已完成下载
	if tierModelsReady(dir) {
		o.rt.Logger.Infof("[OCR] Models already downloaded by another plugin: %s", dir)
		o.closeSessionsLocked()
		o.rt.Emit("ocr:model-download", map[string]interface{}{"stage": "done", "message": "模型已就绪"})
		return nil
	}
	names := []string{ocrDetModel, ocrRecModel, ocrDictFile}
	o.rt.Logger.Infof("[OCR] Downloading models to %s (tier=%s)", dir, tier)
	o.rt.Emit("ocr:model-download", map[string]interface{}{"stage": "start", "message": "自动下载模型中…"})

	mirrors := ocrDownloadMirrors[tier]
	var lastErr error
	for mi, mirror := range mirrors {
		o.rt.Logger.Infof("[OCR] Trying mirror %d/%d", mi+1, len(mirrors))
		allOK := true
		for i, url := range mirror {
			target := filepath.Join(dir, names[i])
			o.rt.Emit("ocr:model-download", map[string]interface{}{
				"stage": "file", "file": names[i], "index": i + 1, "total": len(names),
			})
			if err := downloadFile(url, target); err != nil {
				lastErr = err
				o.rt.Logger.Warnf("[OCR] Mirror download %s failed: %v", url, err)
				allOK = false
				break
			}
		}
		if allOK {
			o.rt.Logger.Infof("[OCR] Model download complete")
			o.closeSessionsLocked() // 重新加载新模型（已持锁，用非加锁版本，避免自锁死锁）
			o.rt.Emit("ocr:model-download", map[string]interface{}{"stage": "done", "message": "模型已就绪"})
			return nil
		}
	}
	o.rt.Emit("ocr:model-download", map[string]interface{}{"stage": "failed", "message": "所有镜像下载失败，可在设置中手动导入模型"})
	return fmt.Errorf("所有镜像下载失败（末次错误: %w）；可手动下载 det.onnx / rec.onnx / ppocr_keys_v1.txt 后通过「导入模型」按钮导入", lastErr)
}

// ImportModel 手动导入模型文件。
// 参数为三个文件路径（det/rec/dict）；若仅提供一个目录，则自动在该目录查找标准文件名。
func (o *OCRService) ImportModel(detPath, recPath, dictPath string) error {
	dir := o.writeModelDir(o.currentTier())
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}

	if info, err := os.Stat(detPath); err == nil && info.IsDir() {
		// 目录模式：在目录内查找标准模型文件名
		base := detPath
		detPath = filepath.Join(base, ocrDetModel)
		recPath = filepath.Join(base, ocrRecModel)
		dictPath = filepath.Join(base, ocrDictFile)
	}

	for _, p := range []string{detPath, recPath, dictPath} {
		if !fileExists(p) {
			return fmt.Errorf("模型文件不存在: %s", p)
		}
	}
	if err := copyFile(detPath, filepath.Join(dir, ocrDetModel)); err != nil {
		return err
	}
	if err := copyFile(recPath, filepath.Join(dir, ocrRecModel)); err != nil {
		return err
	}
	if err := copyFile(dictPath, filepath.Join(dir, ocrDictFile)); err != nil {
		return err
	}
	o.closeSessions()
	o.rt.Logger.Infof("[OCR] Model imported from %s", detPath)
	return nil
}

// ocrLockWait 跨进程下载锁最长等待时间：另一插件下载 15MB 模型通常远小于此值
const ocrLockWait = 90 * time.Second

// acquireOCRLock 获取跨进程下载锁（.download.lock，O_EXCL 创建）。
// 返回释放函数；等待超时返回明确错误，由调用方降级为「稍后重试」。
// 超过 10 分钟的锁视为进程崩溃遗留，直接清理后重试。
func acquireOCRLock(dir string) (func(), error) {
	lock := filepath.Join(dir, ".download.lock")
	deadline := time.Now().Add(ocrLockWait)
	for {
		f, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if err == nil {
			f.Close()
			return func() { _ = os.Remove(lock) }, nil
		}
		if !os.IsExist(err) {
			return nil, fmt.Errorf("创建模型下载锁失败: %w", err)
		}
		if info, statErr := os.Stat(lock); statErr == nil && time.Since(info.ModTime()) > 10*time.Minute {
			_ = os.Remove(lock)
			continue
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("另一个插件正在下载 OCR 模型，请稍后重试")
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// downloadFile 下载文件到目标路径（HTTP 120s 超时，先写临时文件再原子改名）
func downloadFile(url, target string) error {
	client := &http.Client{
		Timeout: 120 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			// 跟随重定向时保留 User-Agent
			req.Header.Set("User-Agent", "hechugui-pickup/0.1")
			return nil
		},
	}
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "hechugui-pickup/0.1")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("http %d", resp.StatusCode)
	}

	tmp := target + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, resp.Body)
	f.Close()
	if err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, target)
}

// copyFile 复制文件（带完整权限位）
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
	_, err = io.Copy(out, in)
	return err
}

// ==================== 推理 ====================

// findOnnxRuntimeDLL 定位 onnxruntime.dll（返回绝对路径）。
// 宿主进程运行在 <主程序>/plugins/<pluginID>/ 目录，DLL 通常位于主程序 release 目录，
// 因此需从宿主所在目录向上逐级查找。
func findOnnxRuntimeDLL() string {
	// 1. 环境变量显式指定（测试/特殊部署场景，最高优先级）
	if p := os.Getenv("ONNXRUNTIME_DLL"); p != "" {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	// 2. 当前工作目录（必须返回绝对路径：Windows LoadLibrary 对相对路径的搜索顺序
	// 是应用目录 -> system32 -> CWD，system32 自带 onnxruntime.dll(1.17) 优先级高于
	// CWD，会加载错误版本导致 API 不匹配）
	if _, err := os.Stat("onnxruntime.dll"); err == nil {
		if abs, aerr := filepath.Abs("onnxruntime.dll"); aerr == nil {
			return abs
		}
		return "onnxruntime.dll"
	}
	// 3. 宿主可执行文件目录 + 向上逐级查找（plugins/<id> → plugins → 主程序目录）
	if exePath, err := os.Executable(); err == nil {
		dir := filepath.Dir(exePath)
		for {
			dllPath := filepath.Join(dir, "onnxruntime.dll")
			if _, err := os.Stat(dllPath); err == nil {
				return dllPath
			}
			parent := filepath.Dir(dir)
			if parent == dir { // 已到文件系统根目录
				break
			}
			dir = parent
		}
	}
	// 4. 兜底：返回绝对路径形式，避免依赖 system32 系统版
	if abs, aerr := filepath.Abs("onnxruntime.dll"); aerr == nil {
		return abs
	}
	return "onnxruntime.dll"
}

// ensureReady 初始化 ONNX 环境与模型会话（幂等）
func (o *OCRService) ensureReady() error {
	o.mu.Lock()
	defer o.mu.Unlock()

	o.migrateLegacyModels()
	dir := o.readModelDir(o.currentTier())
	detPath := filepath.Join(dir, ocrDetModel)
	recPath := filepath.Join(dir, ocrRecModel)
	dictPath := filepath.Join(dir, ocrDictFile)
	if !fileExists(detPath) || !fileExists(recPath) || !fileExists(dictPath) {
		return fmt.Errorf("OCR 模型未就绪，请先在插件内下载或手动导入模型")
	}

	if o.detSess != nil && o.recSess != nil && len(o.dict) > 0 {
		return nil
	}

	if !o.envInit {
		dllPath := findOnnxRuntimeDLL()
		o.rt.Logger.Infof("[OCR] ONNX Runtime DLL: %s", dllPath)
		onnxruntime_go.SetSharedLibraryPath(dllPath)
		if err := onnxruntime_go.InitializeEnvironment(); err != nil {
			return fmt.Errorf("初始化 ONNX 运行时失败 (DLL: %s): %w", dllPath, err)
		}
		o.envInit = true
	}

	detIn, detOut, err := onnxruntime_go.GetInputOutputInfo(detPath)
	if err != nil || len(detIn) == 0 || len(detOut) == 0 {
		return fmt.Errorf("解析检测模型输入输出失败: %v", err)
	}
	recIn, recOut, err := onnxruntime_go.GetInputOutputInfo(recPath)
	if err != nil || len(recIn) == 0 || len(recOut) == 0 {
		return fmt.Errorf("解析识别模型输入输出失败: %v", err)
	}

	opts, err := onnxruntime_go.NewSessionOptions()
	if err != nil {
		return err
	}
	opts.SetIntraOpNumThreads(2)
	opts.SetInterOpNumThreads(1)

	detSess, err := onnxruntime_go.NewDynamicAdvancedSession(detPath,
		[]string{detIn[0].Name}, []string{detOut[0].Name}, opts)
	if err != nil {
		return fmt.Errorf("加载检测模型失败: %w", err)
	}
	recSess, err := onnxruntime_go.NewDynamicAdvancedSession(recPath,
		[]string{recIn[0].Name}, []string{recOut[0].Name}, opts)
	if err != nil {
		detSess.Destroy()
		return fmt.Errorf("加载识别模型失败: %w", err)
	}

	dict, err := loadDict(dictPath)
	if err != nil {
		detSess.Destroy()
		recSess.Destroy()
		return fmt.Errorf("加载字典失败: %w", err)
	}

	o.detSess = detSess
	o.recSess = recSess
	o.dict = dict
	o.recOutShape = recOut[0].Dimensions
	o.rt.Logger.Infof("[OCR] Engine ready (dict=%d chars, rec output=%v)", len(dict), o.recOutShape)
	return nil
}

// closeSessions 销毁已加载会话（模型更换后调用）
func (o *OCRService) closeSessions() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.closeSessionsLocked()
}

// closeSessionsLocked 与 closeSessions 同义，但不加锁——供已持有 o.mu 的调用方使用
// （sync.Mutex 不可重入，持锁再调 closeSessions 会自锁死锁）
func (o *OCRService) closeSessionsLocked() {
	if o.detSess != nil {
		o.detSess.Destroy()
		o.detSess = nil
	}
	if o.recSess != nil {
		o.recSess.Destroy()
		o.recSess = nil
	}
	o.dict = nil
}

// loadDict 读取字典文件（每行一个字符）
func loadDict(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var dict []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		// 仅去掉行尾 CR/LF（bufio.Scanner 已去 LF，这里再兜底 CR），
		// 保留"空格行"——PP-OCR 字典中包含一个空格字符，若用 TrimSpace 会被误删，
		// 导致其后所有字符索引整体前移一位，识别结果乱码。
		line := strings.TrimSuffix(sc.Text(), "\r")
		if line != "" {
			dict = append(dict, line)
		}
	}
	if len(dict) == 0 {
		return nil, fmt.Errorf("字典为空")
	}
	return dict, sc.Err()
}

// textBox 检测文本框（图像坐标，已裁剪边缘）
type textBox struct {
	X, Y, W, H int
}

// recStats 单次 rec 推理的解码统计（诊断用：解码为空时区分
// 「输入异常导致全部命中 blank」与「解码逻辑错误」两类故障）。
type recStats struct {
	recW          int
	seqLen        int
	numClasses    int
	nonBlankSteps int
	maxProb       float32
	maxStep       int
	maxClass      int
}
