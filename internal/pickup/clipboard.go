package pickup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"golang.design/x/clipboard"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// clipboardMonitor 剪贴板历史采集器：监听复制事件 → 写入历史库 → 推送前端事件
type clipboardMonitor struct {
	rt     *Runtime
	ocr    *OCRService
	ctx    context.Context
	cancel context.CancelFunc
	paused atomic.Bool
	ocrCh  chan ocrJob // 图片 OCR 串行队列（识别耗时，避免多图并发抢 CPU）

	// 以下状态仅由 watchLoop 单 goroutine 读写（含兜底轮询 ticker）：
	// lastKind/lastHash 相邻去重（Windows 一次复制常分多次写剪贴板）；
	// hasTextHash/lastTextHash 兜底轮询去重（避免与事件路径重复记录同一条文本）。
	lastKind     string
	lastHash     [32]byte
	hasTextHash  bool
	lastTextHash [32]byte
}

// clipboardSafetyPoll 兜底轮询间隔。
// Windows 下 WM_CLIPBOARDUPDATE 到达时若剪贴板正被其他进程占用，
// 库内读取会失败并把该次变更标记为已处理，导致漏记；低频主动读取文本可补采。
// 只轮询文本：图片读取需要 DIB→PNG 转换，按秒轮询开销过大，仍依赖事件通道。
const clipboardSafetyPoll = time.Second

// clipboardRetentionInterval 历史老化巡检间隔（主数据老化 §2.7）。
// 原先只在插件启动时清一次：插件长期不下线时，改了保留天数也不会生效。
const clipboardRetentionInterval = 6 * time.Hour

// clipboardOrphanGrace 孤儿图片保护期（刚写入还没入库的新图不参与回收）
const clipboardOrphanGrace = time.Hour

// ocrJob 待识别图片任务：识别文字写回条目 meta.ocr_text 供搜索（meta LIKE 已覆盖）
type ocrJob struct {
	id   int64
	path string
	meta map[string]string
}

// startClipboardMonitor 启动剪贴板监听（text + image）
// ocr 为图片文字入库检索服务（可 nil，nil 时跳过 OCR）；
// 启动时应用容量设置并按清理天数清一次过期记录。
func (r *Runtime) startClipboardMonitor(ocr *OCRService) *clipboardMonitor {
	if err := clipboard.Init(); err != nil {
		r.Logger.Warnf("[Clipboard] Init failed, clipboard history disabled: %v", err)
		return nil
	}
	st := r.LoadClipboardSettings()
	if hs := r.History(); hs != nil {
		hs.SetMaxKeep(st.MaxKeep)
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := &clipboardMonitor{rt: r, ocr: ocr, ctx: ctx, cancel: cancel, ocrCh: make(chan ocrJob, 16)}
	m.seedTextBaseline()
	go m.ocrWorker()
	go m.watchLoop()
	go m.runRetention()
	r.Logger.Info("[Clipboard] Clipboard monitor started (text + image)")
	return m
}

// seedTextBaseline 以当前剪贴板文本作为兜底轮询基线。
// 否则插件启动后的第一次轮询会把启动前就存在的旧内容当成新复制再记一遍。
func (m *clipboardMonitor) seedTextBaseline() {
	if b := clipboardReadText(); len(b) > 0 {
		m.lastTextHash = sha256.Sum256(b)
		m.hasTextHash = true
	}
}

// runRetention 主数据老化（§2.7）：启动先跑一轮，之后每 6 小时巡检一次。
func (m *clipboardMonitor) runRetention() {
	m.retentionOnce()
	ticker := time.NewTicker(clipboardRetentionInterval)
	defer ticker.Stop()
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-ticker.C:
			m.retentionOnce()
		}
	}
}

// retentionOnce 按设置清理超期记录，并回收 images 目录中的孤儿 PNG。
// 孤儿来源：条数裁剪/清空时进程被杀、写文件成功但入库失败的中间态。
func (m *clipboardMonitor) retentionOnce() {
	defer func() {
		if r := recover(); r != nil {
			m.rt.Logger.Errorf("[Clipboard] Retention panicked: %v", r)
		}
	}()
	hs := m.rt.History()
	if hs == nil {
		return
	}
	if days := m.rt.LoadClipboardSettings().CleanDays; days > 0 {
		if n, err := hs.PruneOlderThan(days); err != nil {
			m.rt.Logger.Warnf("[Clipboard] Retention prune failed: %v", err)
		} else if n > 0 {
			m.rt.Logger.Infof("[Clipboard] Retention removed %d item(s) older than %dd", n, days)
		}
	}
	if n := hs.CleanupOrphanImages(clipboardOrphanGrace); n > 0 {
		m.rt.Logger.Infof("[Clipboard] Retention removed %d orphan image(s)", n)
	}
}

func (m *clipboardMonitor) watchLoop() {
	ch := clipboard.Watch(m.ctx)
	poll := time.NewTicker(clipboardSafetyPoll)
	defer poll.Stop()
	for {
		select {
		case <-m.ctx.Done():
			return
		case data, ok := <-ch:
			if !ok {
				return
			}
			if m.paused.Load() {
				continue
			}
			switch data.Format {
			case clipboard.FmtText:
				m.observeText(data.Bytes, false)
			case clipboard.FmtImage:
				m.observeImage(data.Bytes)
			}
		case <-poll.C:
			if m.paused.Load() {
				continue
			}
			// 兜底补采：事件驱动读取失败（剪贴板被占用）时由低频轮询补救
			m.observeText(clipboardReadText(), true)
		}
	}
}

// observeText 处理一次文本复制。
// fromPoll=true 表示来自兜底轮询：内容与上次观察到的文本相同则跳过，避免与事件路径重复。
// 事件路径不做该判断——「复制 A → 复制 B → 再复制 A」需要重新置顶 A。
func (m *clipboardMonitor) observeText(data []byte, fromPoll bool) {
	if len(data) == 0 {
		return
	}
	hash := sha256.Sum256(data)
	if fromPoll && m.hasTextHash && hash == m.lastTextHash {
		return
	}
	m.lastTextHash, m.hasTextHash = hash, true
	// 相邻去重：同一次复制常分多次写剪贴板（旧版应用会分写文本/HTML），内容相同
	if m.lastKind == "text" && hash == m.lastHash {
		return
	}
	m.lastKind, m.lastHash = "text", hash
	hs := m.rt.History()
	if hs == nil {
		return
	}
	id, err := hs.Add("text", string(data), nil)
	if err != nil {
		m.rt.Logger.Debugf("[Clipboard] Record text failed: %v", err)
		return
	}
	m.rt.Emit("clipboard:recorded", map[string]interface{}{"id": id, "kind": "text"})
}

// observeImage 处理一次图片复制（内容 hash 判重 → 新图落盘入库 → OCR 排队）
func (m *clipboardMonitor) observeImage(data []byte) {
	if len(data) == 0 {
		return
	}
	hs := m.rt.History()
	if hs == nil {
		return
	}
	hash := sha256.Sum256(data)
	hashHex := hex.EncodeToString(hash[:])
	// 存储层按内容 hash 判重：与历史中已记录的相同图片（跨会话/一键复制自录）合并置顶
	if id, found := hs.FindImageByHash(hashHex); found {
		m.rt.Emit("clipboard:recorded", map[string]interface{}{"id": id, "kind": "image"})
		m.lastKind, m.lastHash = "image", hash
		return
	}
	// 相邻去重：同一次复制的多次写事件（如先写 DIB 再写 PNG/HTML）直接跳过，
	// 放在落盘前判断，避免为被丢弃的重复事件留下孤儿 png
	if m.lastKind == "image" && hash == m.lastHash {
		return
	}
	// 新图片：PNG 落盘 + 记录路径，内容 hash 存入 meta 供后续判重
	name := "clip-" + utils.TimestampFilename() + ".png"
	dir := filepath.Join(m.rt.HistoryDir(), "images")
	_ = os.MkdirAll(dir, 0755)
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0644); err != nil {
		return
	}
	// 宽高/大小入 meta：列表直接展示可读信息（替代无意义的自动文件名）
	w, h := 0, 0
	if cfg, err := png.DecodeConfig(bytes.NewReader(data)); err == nil {
		w, h = cfg.Width, cfg.Height
	}
	meta := map[string]string{
		"type": "image", "name": name, "hash": hashHex,
		"w": strconv.Itoa(w), "h": strconv.Itoa(h),
		"size": strconv.FormatInt(int64(len(data)), 10),
	}
	m.lastKind, m.lastHash = "image", hash
	id, err := hs.Add("image", path, meta)
	if err != nil {
		m.rt.Logger.Debugf("[Clipboard] Record image failed: %v", err)
		return
	}
	m.rt.Emit("clipboard:recorded", map[string]interface{}{"id": id, "kind": "image"})
	// OCR 检索开启：图片排队后台识别，文字写回 meta 供搜索（识别结果不回推前端，避免列表抖动）
	m.enqueueOCR(id, path, meta)
}

// enqueueOCR 图片 OCR 入队（串行单 worker；队列满丢弃，避免监听协程阻塞）
func (m *clipboardMonitor) enqueueOCR(id int64, path string, meta map[string]string) {
	if m.ocr == nil {
		return
	}
	if !m.rt.LoadClipboardSettings().OCRSearch {
		return
	}
	select {
	case m.ocrCh <- ocrJob{id: id, path: path, meta: meta}:
	default:
		m.rt.Logger.Debugf("[Clipboard] OCR queue full, skip id=%d", id)
	}
}

// ocrWorker 串行消费 OCR 任务：模型未就绪时跳过（自动下载完成后新图即恢复识别）
func (m *clipboardMonitor) ocrWorker() {
	for {
		select {
		case <-m.ctx.Done():
			return
		case job := <-m.ocrCh:
			if !m.rt.LoadClipboardSettings().OCRSearch {
				continue
			}
			st := m.ocr.Status()
			ready, _ := st["ready"].(bool)
			// 云端引擎且云配置就绪时也放行（RecognizeImage 分发：云端失败自动回退本地）
			if !ready {
				if engine, _ := st["engine"].(string); engine == ocrEngineCloud {
					ready, _ = st["cloud_ready"].(bool)
				}
			}
			if !ready {
				continue
			}
			start := time.Now()
			text, err := m.ocr.RecognizeImage(job.path)
			if err != nil || strings.TrimSpace(text) == "" {
				m.rt.Logger.Debugf("[Clipboard] OCR id=%d failed: %v", job.id, err)
				continue
			}
			meta := job.meta
			if meta == nil {
				meta = map[string]string{}
			}
			meta["ocr_text"] = strings.TrimSpace(text)
			if hs := m.rt.History(); hs != nil {
				_ = hs.UpdateMeta(job.id, meta)
				m.rt.Logger.Debugf("[Clipboard] OCR id=%d done in %v (%d chars)", job.id, time.Since(start), len(meta["ocr_text"]))
			}
		}
	}
}

func (m *clipboardMonitor) setPaused(paused bool) { m.paused.Store(paused) }
func (m *clipboardMonitor) isPaused() bool        { return m.paused.Load() }
func (m *clipboardMonitor) close() {
	if m.cancel != nil {
		m.cancel()
	}
}

// ==================== 写入剪贴板 ====================

// CopyText 将文本写入系统剪贴板（Write 返回即已写入）
func CopyText(text string) error {
	if err := clipboard.Init(); err != nil {
		return err
	}
	_, err := clipboard.Write(context.Background(), clipboard.FmtText, []byte(text))
	return err
}

// CopyImagePNG 将 PNG 字节写入系统剪贴板
func CopyImagePNG(pngBytes []byte) error {
	if err := clipboard.Init(); err != nil {
		return err
	}
	_, err := clipboard.Write(context.Background(), clipboard.FmtImage, pngBytes)
	return err
}

// CopyImageFromPath 从历史记录加载 PNG 图片并复制到剪贴板
func CopyImageFromPath(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	// 校验确为 PNG（历史图片统一 PNG 落盘）
	if _, err := png.DecodeConfig(bytes.NewReader(data)); err != nil {
		return err
	}
	return CopyImagePNG(data)
}

// ==================== 读取剪贴板 ====================

// clipboardInit 初始化剪贴板（幂等）
func clipboardInit() error { return clipboard.Init() }

// clipboardReadText 读取剪贴板文本
func clipboardReadText() []byte {
	data, err := clipboard.Read(context.Background(), clipboard.FmtText)
	if err != nil {
		return nil
	}
	return data
}

// clipboardReadImage 读取剪贴板图片（PNG 编码）
func clipboardReadImage() ([]byte, error) {
	data, err := clipboard.Read(context.Background(), clipboard.FmtImage)
	if err != nil {
		return nil, err
	}
	return data, nil
}
