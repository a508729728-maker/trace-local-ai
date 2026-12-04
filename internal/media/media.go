// Package media 提供音视频预处理能力：FFmpeg 转码、PCM 切片、视频抽帧、语音转写。
//
// 设计约束（SOLID）：
//   - 本包只做「媒体 → 中间产物」的转换，不感知向量、不感知插件协议（SRP）；
//   - Transcoder / SpeechTranscriber 是端口，FFmpeg 与 whisper.cpp 只是适配器（DIP）；
//   - 能力缺失通过 Available() 诚实上报并返回哨兵错误，调用方转成 skipped，
//     绝不返回伪实现（LSP）。
package media

import (
	"context"
	"errors"
	"time"
)

const (
	// SampleRate 音频统一重采样率（ASR 与后续嵌入均按 16kHz 处理）
	SampleRate = 16000
	// AudioChunkSeconds 音频切片时长（秒）
	AudioChunkSeconds = 30
	// FrameIntervalSeconds 视频抽帧间隔（秒）
	FrameIntervalSeconds = 5
	// execTimeout 单次外部进程调用的超时上限
	execTimeout = 10 * time.Minute

	// ASRWindowSeconds 无字幕时 ASR 的转码窗口（10 分钟）：
	// 长视频按窗转码 + 转写，结束后立即删除 PCM，避免几十 GB 视频产生 GB 级临时文件。
	ASRWindowSeconds = 600
	// SubtitleChunkSeconds 字幕合并切片的时长上限（秒）
	SubtitleChunkSeconds = 60
	// SubtitleChunkMaxChars 字幕合并切片的字数上限
	SubtitleChunkMaxChars = 500
	// SceneThreshold ffmpeg scene 滤镜阈值：低于该值会把镜头内抖动也当切换
	SceneThreshold = 0.4
	// SceneMinGapSeconds 相邻场景帧的最小间隔（秒）
	SceneMinGapSeconds = 2.0
	// SceneMaxFrames 单文件场景帧上限（预算保护）
	SceneMaxFrames = 500
)

var (
	// ErrFFmpegUnavailable 未找到可用的 ffmpeg 可执行文件（环境状态，非业务失败）
	ErrFFmpegUnavailable = errors.New("ffmpeg unavailable")
	// ErrTranscriberUnavailable 未找到可用的语音转写器或模型（环境状态，非业务失败）
	ErrTranscriberUnavailable = errors.New("speech transcriber unavailable")
	// ErrFFprobeUnavailable 未找到可用的 ffprobe 可执行文件（字幕轨/时长探测不可用）
	ErrFFprobeUnavailable = errors.New("ffprobe unavailable")
)

// Frame 视频抽帧产物：Path 为临时 jpg 绝对路径，StartMs/EndMs 为该帧代表的时长区间。
type Frame struct {
	Index   int
	Path    string
	StartMs int64
	EndMs   int64
}

// Transcoder 媒体转码端口。实现可替换为纯 Go 解码器或云端转码。
type Transcoder interface {
	// Available 是否具备转码能力（二进制存在且可执行）
	Available() bool
	// ToPCM16kMono 把音视频文件转为 16kHz 单声道 raw s16le 临时文件，返回其路径。
	// 调用方负责删除该临时文件。
	ToPCM16kMono(ctx context.Context, srcPath string) (string, error)
	// SampleFrames 按固定间隔抽帧到 outDir，返回按时间升序的帧列表。
	SampleFrames(ctx context.Context, srcPath, outDir string, everySeconds int) ([]Frame, error)
}

// SpeechTranscriber 语音转写端口。输入为 16kHz 单声道 PCM 采样（[-1,1]）。
type SpeechTranscriber interface {
	// Available 是否具备转写能力（二进制 + 模型均存在）
	Available() bool
	// Transcribe 返回切片文本；无人声/静音时返回空串与 nil 错误。
	Transcribe(ctx context.Context, pcm []float32, sampleRate int) (string, error)
}

// —— 以下为可选能力端口（ISP）：实现方按需实现，调用方按需类型断言 ——

// DurationProber 媒体时长探测端口（窗口化 ASR 需要知道总长以切窗口）。
type DurationProber interface {
	// ProbeDuration 返回媒体总时长（秒）。
	ProbeDuration(ctx context.Context, srcPath string) (float64, error)
}

// SubtitleProber 内嵌字幕轨探测与抽取端口。
type SubtitleProber interface {
	// HasEmbeddedSubtitles 探测是否有可转文本的字幕流；有则返回其绝对流序号。
	HasEmbeddedSubtitles(ctx context.Context, srcPath string) (ok bool, streamIndex int, err error)
	// ExtractSubtitles 抽取指定字幕流并转换为字幕条目。
	ExtractSubtitles(ctx context.Context, srcPath string, streamIndex int) ([]SubtitleCue, error)
}

// SceneFrameSampler 场景切换抽帧端口。
type SceneFrameSampler interface {
	// DetectSceneFrames 返回场景切换时间点（秒，相对 fromSec 已换算为绝对时间）。
	DetectSceneFrames(ctx context.Context, srcPath string, fromSec, toSec, threshold float64) ([]float64, error)
	// ExtractFramesAt 在指定时间点各导出一张 jpg，按时间升序返回。
	ExtractFramesAt(ctx context.Context, srcPath, outDir string, timesSec []float64) ([]Frame, error)
}

// WindowTranscoder 窗口化 PCM 转码端口（替代整段 ToPCM16kMono）。
type WindowTranscoder interface {
	// ToPCM16kMonoWindow 转码 [fromSec, fromSec+durSec) 为 16kHz 单声道 raw s16le 临时文件。
	ToPCM16kMonoWindow(ctx context.Context, srcPath string, fromSec, durSec float64) (string, error)
}
