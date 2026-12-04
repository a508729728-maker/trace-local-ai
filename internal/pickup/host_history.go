package pickup

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/image/draw"
)

const (
	// thumbCacheMaxBytes 缩略图内存缓存总字节上限。原先只按 1024 条计数，
	// 单条 dataURL 可达上百 KB（最长边 256 时约 20~200KB），上限可膨胀到 ~200MB；
	// 改为按字节淘汰后，常驻进程的缩略图内存稳定在几十 MB 以内。
	thumbCacheMaxBytes = 24 << 20
	// thumbDecodeWorkers 原图解码并发闸门。前端每次刷新会对上百张图片同时发起请求，
	// 若并发解码 4K PNG，单张解码即 ~30MB RGBA，瞬时堆内存可达 GB 级（表现为"内存泄漏"）。
	// 取 4：峰值约 120MB，同时保证首屏 100 张缩略图仍能在数秒内加载完。
	thumbDecodeWorkers = 4
)

// ==================== 历史库 ====================

// HistoryList 列出历史记录（kind 为空=全部；keyword 可选过滤；limit 默认 200）
func (s *HostService) HistoryList(kind, keyword string, limit int) ([]*HistoryItem, error) {
	if err := s.rt.historyError(); err != nil {
		return nil, err
	}
	return s.rt.History().List(kind, keyword, limit)
}

// HistoryAdd 手动写入一条历史（拾色/OCR 结果等）
func (s *HostService) HistoryAdd(kind, content string, meta map[string]string) (int64, error) {
	if err := s.rt.historyError(); err != nil {
		return 0, err
	}
	return s.rt.History().Add(kind, content, meta)
}

// HistoryPin 置顶/取消置顶
func (s *HostService) HistoryPin(id int64, pinned bool) error {
	if err := s.rt.historyError(); err != nil {
		return err
	}
	return s.rt.History().Pin(id, pinned)
}

// HistoryDelete 删除单条历史
func (s *HostService) HistoryDelete(id int64) error {
	if err := s.rt.historyError(); err != nil {
		return err
	}
	return s.rt.History().Delete(id)
}

// HistoryClear 清空指定类型历史（空=全部）
func (s *HostService) HistoryClear(kind string) error {
	if err := s.rt.historyError(); err != nil {
		return err
	}
	return s.rt.History().Clear(kind)
}

// ImageToDataURL 将本地图片转 dataURL 供前端 <img> 预览（截图/剪贴板图片）
func (s *HostService) ImageToDataURL(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	mime := "image/png"
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jpg", ".jpeg":
		mime = "image/jpeg"
	case ".gif":
		mime = "image/gif"
	case ".webp":
		mime = "image/webp"
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data), nil
}

// ThumbnailDataURL 本地 PNG 缩略图（最长边缩到 maxEdge px 的 dataURL，带内存缓存）。
// 剪贴板列表小图用：整图 dataURL 动辄数 MB，缩略图 ~10KB，列表流畅不卡顿。
// 原图尺寸小于目标时直接返回原图；非 PNG 返回错误（历史图片统一 PNG）。
func (s *HostService) ThumbnailDataURL(path string, maxEdge int) (string, error) {
	if maxEdge <= 0 {
		maxEdge = 96
	}
	if maxEdge > 512 {
		maxEdge = 512
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	// 缓存键带尺寸：列表封面用 320、悬浮预览用 512，两者结果不同，
	// 只按路径缓存会互相覆盖导致反复解码
	key := path + "|" + strconv.Itoa(maxEdge)
	if d, ok := s.thumbLookup(key, info.ModTime()); ok {
		return d, nil
	}

	// 缓存未命中才解码：用并发闸门限制同时解码的原图数量，
	// 防止前端整页刷新时上百个请求同时把 4K 图解码进内存。
	sem := s.thumbSemaphore()
	sem <- struct{}{}
	defer func() { <-sem }()
	// 等闸门期间其它请求可能已把同一张图写入缓存，复用避免重复解码。
	if d, ok := s.thumbLookup(key, info.ModTime()); ok {
		return d, nil
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	src, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	bounds := src.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	scale := float64(maxEdge) / float64(max(w, h))
	var out string
	if scale >= 1 {
		// 原图小于目标尺寸：直接原图
		out = "data:image/png;base64," + base64.StdEncoding.EncodeToString(data)
	} else {
		dw, dh := int(float64(w)*scale), int(float64(h)*scale)
		if dw < 1 {
			dw = 1
		}
		if dh < 1 {
			dh = 1
		}
		dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
		draw.CatmullRom.Scale(dst, dst.Bounds(), src, bounds, draw.Over, nil)
		var buf bytes.Buffer
		if err := png.Encode(&buf, dst); err != nil {
			return "", err
		}
		out = "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
	}
	s.storeThumb(key, info.ModTime(), out)
	return out, nil
}

// thumbLookup 命中缓存时返回 dataURL（按文件修改时间校验，文件被覆盖后自动失效）
func (s *HostService) thumbLookup(path string, mod time.Time) (string, bool) {
	s.thumbMu.Lock()
	defer s.thumbMu.Unlock()
	if e, ok := s.thumbCache[path]; ok && e.modTime.Equal(mod) {
		return e.dataURL, true
	}
	return "", false
}

// thumbSemaphore 惰性创建解码并发闸门（HostService 可能被多 goroutine 并发调用）
func (s *HostService) thumbSemaphore() chan struct{} {
	s.thumbMu.Lock()
	defer s.thumbMu.Unlock()
	if s.thumbSem == nil {
		s.thumbSem = make(chan struct{}, thumbDecodeWorkers)
	}
	return s.thumbSem
}

// storeThumb 写入缓存并按总字节上限 FIFO 淘汰，保证缓存不会随使用时长无限膨胀
func (s *HostService) storeThumb(path string, mod time.Time, dataURL string) {
	s.thumbMu.Lock()
	defer s.thumbMu.Unlock()
	if s.thumbCache == nil {
		s.thumbCache = map[string]thumbEntry{}
	}
	if old, ok := s.thumbCache[path]; ok {
		s.thumbBytes -= int64(old.size)
	} else {
		s.thumbFIFO = append(s.thumbFIFO, path)
	}
	s.thumbCache[path] = thumbEntry{modTime: mod, dataURL: dataURL, size: len(dataURL)}
	s.thumbBytes += int64(len(dataURL))
	// 至少保留刚写入的这一条，避免单条超限时把自身淘汰导致缓存空转
	for s.thumbBytes > thumbCacheMaxBytes && len(s.thumbFIFO) > 1 {
		key := s.thumbFIFO[0]
		s.thumbFIFO = s.thumbFIFO[1:]
		if e, ok := s.thumbCache[key]; ok {
			s.thumbBytes -= int64(e.size)
			delete(s.thumbCache, key)
		}
	}
}

// HistoryStats 按 kind 统计条目数（页脚展示用）
func (s *HostService) HistoryStats() map[string]int64 {
	out := map[string]int64{}
	if err := s.rt.historyError(); err != nil {
		return out
	}
	if m, err := s.rt.History().Stats(); err == nil {
		return m
	}
	return out
}
