package media

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// tempSubDir 媒体中间产物统一落在系统临时目录的该子目录下，便于启动时集中清理。
const tempSubDir = "hechugui-media"

// TempRoot 返回媒体中间产物根目录（不存在则创建）。
func TempRoot() (string, error) {
	root := filepath.Join(os.TempDir(), tempSubDir)
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", fmt.Errorf("create media temp dir: %w", err)
	}
	return root, nil
}

// CleanTempRoot 清理媒体中间产物根目录（插件启动时调用，回收异常退出残留）。
func CleanTempRoot() error {
	root := filepath.Join(os.TempDir(), tempSubDir)
	if err := os.RemoveAll(root); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("clean media temp dir: %w", err)
	}
	return nil
}

// ResolveFFmpeg 按「显式配置 → 插件目录 bin/ → PATH」顺序定位 ffmpeg。
func ResolveFFmpeg(explicit string) (string, error) {
	if explicit != "" && fileExists(explicit) {
		return explicit, nil
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		for _, candidate := range []string{
			filepath.Join(dir, "bin", "ffmpeg.exe"),
			filepath.Join(dir, "ffmpeg.exe"),
			filepath.Join(dir, "bin", "ffmpeg"),
			filepath.Join(dir, "ffmpeg"),
		} {
			if fileExists(candidate) {
				return candidate, nil
			}
		}
	}
	if p, err := exec.LookPath("ffmpeg"); err == nil {
		return p, nil
	}
	return "", ErrFFmpegUnavailable
}

// FFmpegTranscoder 基于外部 ffmpeg 可执行文件的 Transcoder 适配器。
type FFmpegTranscoder struct {
	bin string
}

// NewFFmpegTranscoder 创建转码器；bin 为空时调用 Available() 返回 false。
func NewFFmpegTranscoder(bin string) *FFmpegTranscoder {
	return &FFmpegTranscoder{bin: bin}
}

// Available 是否具备转码能力。
func (t *FFmpegTranscoder) Available() bool {
	return t != nil && t.bin != ""
}

// ToPCM16kMono 转为 16kHz 单声道 raw s16le 临时文件。
func (t *FFmpegTranscoder) ToPCM16kMono(ctx context.Context, srcPath string) (string, error) {
	if !t.Available() {
		return "", ErrFFmpegUnavailable
	}
	root, err := TempRoot()
	if err != nil {
		return "", err
	}
	out, err := os.CreateTemp(root, "audio-*.pcm")
	if err != nil {
		return "", fmt.Errorf("create pcm temp: %w", err)
	}
	outPath := out.Name()
	_ = out.Close()

	args := []string{
		"-hide_banner", "-loglevel", "error",
		"-i", srcPath,
		"-vn",
		"-ac", "1",
		"-ar", strconv.Itoa(SampleRate),
		"-f", "s16le",
		"-y", outPath,
	}
	if err := t.run(ctx, args...); err != nil {
		_ = os.Remove(outPath)
		return "", err
	}
	return outPath, nil
}

// SampleFrames 每 everySeconds 秒抽取一帧 jpg 到 outDir。
// 帧时间戳按「序号 × 间隔」推算：ffmpeg 的 fps 滤镜按固定间隔输出，序号即时间顺序。
func (t *FFmpegTranscoder) SampleFrames(ctx context.Context, srcPath, outDir string, everySeconds int) ([]Frame, error) {
	if !t.Available() {
		return nil, ErrFFmpegUnavailable
	}
	if everySeconds <= 0 {
		everySeconds = FrameIntervalSeconds
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, fmt.Errorf("create frame dir: %w", err)
	}

	pattern := filepath.Join(outDir, "frame_%05d.jpg")
	args := []string{
		"-hide_banner", "-loglevel", "error",
		"-i", srcPath,
		"-vf", fmt.Sprintf("fps=1/%d", everySeconds),
		"-q:v", "3",
		"-y", pattern,
	}
	if err := t.run(ctx, args...); err != nil {
		return nil, err
	}

	entries, err := os.ReadDir(outDir)
	if err != nil {
		return nil, fmt.Errorf("read frame dir: %w", err)
	}
	frames := make([]Frame, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "frame_") || !strings.HasSuffix(e.Name(), ".jpg") {
			continue
		}
		idx, ok := parseFrameIndex(e.Name())
		if !ok {
			continue
		}
		// fps=1/N 滤镜从 t=0 开始出帧，文件序号从 1 起（frame_00001 即第 0 秒），
		// 因此区间起点是 (idx-1)*N 秒；直接乘 idx 会把首帧错标成第 N 秒。
		start := int64(idx-1) * int64(everySeconds) * 1000
		frames = append(frames, Frame{
			Index:   idx,
			Path:    filepath.Join(outDir, e.Name()),
			StartMs: start,
			EndMs:   start + int64(everySeconds)*1000,
		})
	}
	// ReadDir 按文件名升序，frame_00001 顺序即时间顺序；保持原序即可
	return frames, nil
}

// run 执行 ffmpeg，带超时与 stderr 采样（只取尾部，避免日志爆炸）。
func (t *FFmpegTranscoder) run(ctx context.Context, args ...string) error {
	if !t.Available() {
		return ErrFFmpegUnavailable
	}
	runCtx, cancel := context.WithTimeout(ctx, execTimeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, t.bin, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if runCtx.Err() != nil {
			return fmt.Errorf("ffmpeg timeout after %s", execTimeout)
		}
		return fmt.Errorf("ffmpeg failed: %w: %s", err, tail(stderr.String(), 400))
	}
	return nil
}

// ResolveFFprobe 按「ffmpeg 同目录 → PATH」定位 ffprobe。
// ffprobe 与 ffmpeg 同包分发，因此从已定位的 ffmpeg 路径推导是最稳的方式。
func ResolveFFprobe(ffmpegBin string) (string, error) {
	if ffmpegBin != "" {
		dir := filepath.Dir(ffmpegBin)
		name := "ffprobe"
		if strings.EqualFold(filepath.Ext(ffmpegBin), ".exe") {
			name += ".exe"
		}
		candidate := filepath.Join(dir, name)
		if fileExists(candidate) {
			return candidate, nil
		}
	}
	if p, err := exec.LookPath("ffprobe"); err == nil {
		return p, nil
	}
	return "", ErrFFprobeUnavailable
}

// ProbeDuration 返回媒体总时长（秒），窗口化 ASR 用。
func (t *FFmpegTranscoder) ProbeDuration(ctx context.Context, srcPath string) (float64, error) {
	bin, err := ResolveFFprobe(t.bin)
	if err != nil {
		return 0, err
	}
	runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	out, err := exec.CommandContext(runCtx, bin,
		"-v", "error",
		"-show_entries", "format=duration",
		"-of", "default=nw=1:nk=1",
		srcPath,
	).Output()
	if err != nil {
		return 0, fmt.Errorf("ffprobe duration: %w", err)
	}
	seconds, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	if err != nil || seconds <= 0 {
		return 0, fmt.Errorf("unexpected duration output %q", strings.TrimSpace(string(out)))
	}
	return seconds, nil
}

// HasEmbeddedSubtitles 探测可转文本的内嵌字幕轨，返回其绝对流序号。
func (t *FFmpegTranscoder) HasEmbeddedSubtitles(ctx context.Context, srcPath string) (bool, int, error) {
	bin, err := ResolveFFprobe(t.bin)
	if err != nil {
		return false, 0, err
	}
	runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	out, err := exec.CommandContext(runCtx, bin,
		"-v", "error",
		"-select_streams", "s",
		"-show_entries", "stream=index,codec_name",
		"-of", "json",
		srcPath,
	).Output()
	if err != nil {
		return false, 0, fmt.Errorf("ffprobe subtitle streams: %w", err)
	}

	var payload struct {
		Streams []struct {
			Index     int    `json:"index"`
			CodecName string `json:"codec_name"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out, &payload); err != nil {
		return false, 0, fmt.Errorf("decode ffprobe subtitle streams: %w", err)
	}
	streams := make([]SubtitleStream, 0, len(payload.Streams))
	for _, s := range payload.Streams {
		streams = append(streams, SubtitleStream{Index: s.Index, Codec: s.CodecName})
	}
	picked, ok := PickSubtitleStream(streams)
	if !ok {
		return false, 0, nil
	}
	return true, picked.Index, nil
}

// ExtractSubtitles 把指定字幕流转成 SRT 并解析为字幕条目（零 ASR 成本）。
func (t *FFmpegTranscoder) ExtractSubtitles(ctx context.Context, srcPath string, streamIndex int) ([]SubtitleCue, error) {
	if !t.Available() {
		return nil, ErrFFmpegUnavailable
	}
	if streamIndex < 0 {
		return nil, fmt.Errorf("invalid subtitle stream index %d", streamIndex)
	}
	runCtx, cancel := context.WithTimeout(ctx, execTimeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, t.bin,
		"-hide_banner", "-loglevel", "error",
		"-i", srcPath,
		"-map", fmt.Sprintf("0:%d", streamIndex),
		"-f", "srt", "-",
	)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if runCtx.Err() != nil {
			return nil, fmt.Errorf("ffmpeg subtitle timeout after %s", execTimeout)
		}
		return nil, fmt.Errorf("ffmpeg extract subtitles: %w: %s", err, tail(stderr.String(), 300))
	}
	return ParseSRT(string(out)), nil
}

// DetectSceneFrames 检测场景切换时间点（秒）。
// fromSec/toSec 为媒体绝对时间；toSec<=fromSec 表示到结尾。
func (t *FFmpegTranscoder) DetectSceneFrames(ctx context.Context, srcPath string, fromSec, toSec, threshold float64) ([]float64, error) {
	if !t.Available() {
		return nil, ErrFFmpegUnavailable
	}
	if threshold <= 0 {
		threshold = SceneThreshold
	}
	if fromSec < 0 {
		fromSec = 0
	}

	args := []string{"-hide_banner", "-loglevel", "info"}
	if fromSec > 0 {
		args = append(args, "-ss", strconv.FormatFloat(fromSec, 'f', 3, 64))
	}
	if toSec > fromSec {
		args = append(args, "-t", strconv.FormatFloat(toSec-fromSec, 'f', 3, 64))
	}
	args = append(args,
		"-i", srcPath,
		"-vf", fmt.Sprintf("select='gt(scene,%g)',showinfo", threshold),
		"-an",
		"-f", "null", "-",
	)

	runCtx, cancel := context.WithTimeout(ctx, execTimeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, t.bin, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if runCtx.Err() != nil {
			return nil, fmt.Errorf("ffmpeg scene detect timeout after %s", execTimeout)
		}
		return nil, fmt.Errorf("ffmpeg scene detect failed: %w: %s", err, tail(stderr.String(), 400))
	}

	times := ParseSceneTimes(stderr.String(), SceneMinGapSeconds, SceneMaxFrames)
	// -ss 输入定位会把时间戳重置为 0，这里补回窗口起点得到媒体绝对时间
	if fromSec > 0 {
		for i := range times {
			times[i] += fromSec
		}
	}
	return times, nil
}

// ExtractFramesAt 在指定时间点各导出一张 jpg。
// 单点失败只跳过该点（坏帧不应让整条视频失去画面向量）。
func (t *FFmpegTranscoder) ExtractFramesAt(ctx context.Context, srcPath, outDir string, timesSec []float64) ([]Frame, error) {
	if !t.Available() {
		return nil, ErrFFmpegUnavailable
	}
	if len(timesSec) == 0 {
		return nil, nil
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, fmt.Errorf("create frame dir: %w", err)
	}

	frames := make([]Frame, 0, len(timesSec))
	var firstErr error
	for i, ts := range timesSec {
		if err := ctx.Err(); err != nil {
			return frames, err
		}
		outPath := filepath.Join(outDir, fmt.Sprintf("frame_%05d.jpg", i+1))
		args := []string{
			"-hide_banner", "-loglevel", "error",
			"-ss", strconv.FormatFloat(ts, 'f', 3, 64),
			"-i", srcPath,
			"-frames:v", "1",
			"-q:v", "3",
			"-y", outPath,
		}
		if err := t.run(ctx, args...); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		startMs := int64(ts * 1000)
		frames = append(frames, Frame{
			Index:   i + 1,
			Path:    outPath,
			StartMs: startMs,
			EndMs:   startMs + int64(FrameIntervalSeconds)*1000,
		})
	}
	if len(frames) == 0 && firstErr != nil {
		return nil, firstErr
	}
	return frames, nil
}

// ToPCM16kMonoWindow 转码 [fromSec, fromSec+durSec) 为 16kHz 单声道 raw s16le 临时文件。
// 与整段转码的区别：输入侧 -ss/-t 定位，长视频只产生窗口级临时文件（10 分钟≈19MB）。
func (t *FFmpegTranscoder) ToPCM16kMonoWindow(ctx context.Context, srcPath string, fromSec, durSec float64) (string, error) {
	if !t.Available() {
		return "", ErrFFmpegUnavailable
	}
	if fromSec < 0 || durSec <= 0 {
		return "", fmt.Errorf("invalid media window: from=%.3f dur=%.3f", fromSec, durSec)
	}
	root, err := TempRoot()
	if err != nil {
		return "", err
	}
	out, err := os.CreateTemp(root, "audio-*.pcm")
	if err != nil {
		return "", fmt.Errorf("create pcm temp: %w", err)
	}
	outPath := out.Name()
	_ = out.Close()

	args := []string{
		"-hide_banner", "-loglevel", "error",
		"-ss", strconv.FormatFloat(fromSec, 'f', 3, 64),
		"-t", strconv.FormatFloat(durSec, 'f', 3, 64),
		"-i", srcPath,
		"-vn",
		"-ac", "1",
		"-ar", strconv.Itoa(SampleRate),
		"-f", "s16le",
		"-y", outPath,
	}
	if err := t.run(ctx, args...); err != nil {
		_ = os.Remove(outPath)
		return "", err
	}
	return outPath, nil
}

// ProbeVersion 返回 ffmpeg 版本行（用于启动自检日志）；不可用或失败时返回空串。
func (t *FFmpegTranscoder) ProbeVersion(ctx context.Context) string {
	if !t.Available() {
		return ""
	}
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(runCtx, t.bin, "-version").Output()
	if err != nil {
		return ""
	}
	line, _, _ := strings.Cut(string(out), "\n")
	return strings.TrimSpace(line)
}

// parseFrameIndex 从 frame_00001.jpg 解析出 1。
func parseFrameIndex(name string) (int, bool) {
	base := strings.TrimSuffix(strings.TrimPrefix(name, "frame_"), ".jpg")
	idx, err := strconv.Atoi(base)
	if err != nil || idx < 0 {
		return 0, false
	}
	return idx, true
}

func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}
