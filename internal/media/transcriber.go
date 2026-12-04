package media

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// asrModelNames whisper.cpp 支持的模型文件名，按优先顺序探测。
// 插件分发包内置 ggml-small.bin（中文可用性与体积的折中）；
// 用户替换更大的模型时只需放到同名位置或改 media_asr_model 配置。
var asrModelNames = []string{"ggml-small.bin", "ggml-base.bin", "ggml-medium.bin", "ggml-large-v3.bin"}

// ResolveASRModel 定位 whisper 模型文件。
// 顺序：显式配置 → 插件目录 models/ → 插件目录 bin/ → 调用方给出的兜底目录（模型下载通道落盘位置）。
// 全部不存在时返回空串（转写器 Available() 为 false，整条音频链路优雅跳过）。
func ResolveASRModel(explicit, fallbackDir string) string {
	if explicit != "" && fileExists(explicit) {
		return explicit
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		for _, sub := range []string{"models", "bin"} {
			for _, name := range asrModelNames {
				candidate := filepath.Join(dir, sub, name)
				if fileExists(candidate) {
					return candidate
				}
			}
		}
	}
	if fallbackDir != "" {
		for _, name := range asrModelNames {
			candidate := filepath.Join(fallbackDir, name)
			if fileExists(candidate) {
				return candidate
			}
		}
	}
	return ""
}

// ResolveWhisper 定位 whisper.cpp CLI（与 ffmpeg 同范式：显式配置 → 插件目录 bin/ → PATH）。
func ResolveWhisper(explicit string) (string, error) {
	if explicit != "" && fileExists(explicit) {
		return explicit, nil
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		for _, candidate := range []string{
			filepath.Join(dir, "bin", "whisper-cli.exe"),
			filepath.Join(dir, "whisper-cli.exe"),
			filepath.Join(dir, "bin", "main.exe"),
			filepath.Join(dir, "bin", "whisper-cli"),
			filepath.Join(dir, "whisper-cli"),
		} {
			if fileExists(candidate) {
				return candidate, nil
			}
		}
	}
	if p, err := exec.LookPath("whisper-cli"); err == nil {
		return p, nil
	}
	return "", ErrTranscriberUnavailable
}

// WhisperCLITranscriber 基于 whisper.cpp 命令行的 SpeechTranscriber 适配器。
// whisper.cpp 只接受 WAV 容器，因此这里把 PCM 采样包一层 44 字节头再喂给它。
type WhisperCLITranscriber struct {
	bin   string
	model string
}

// NewWhisperCLITranscriber 创建转写器；bin/model 任一为空时 Available() 返回 false。
func NewWhisperCLITranscriber(bin, model string) *WhisperCLITranscriber {
	return &WhisperCLITranscriber{bin: bin, model: model}
}

// Available 二进制与模型文件都存在才算可用。
func (t *WhisperCLITranscriber) Available() bool {
	return t != nil && t.bin != "" && t.model != "" && fileExists(t.model)
}

// Transcribe 转写单个 PCM 切片，返回纯文本（静音/无人声返回空串）。
func (t *WhisperCLITranscriber) Transcribe(ctx context.Context, pcm []float32, sampleRate int) (string, error) {
	if !t.Available() {
		return "", ErrTranscriberUnavailable
	}
	if len(pcm) == 0 {
		return "", nil
	}

	root, err := TempRoot()
	if err != nil {
		return "", err
	}
	// 用内容哈希命名，避免并发切片互相覆盖同名文件（只取前 1 秒采样算哈希，够区分）
	sample := pcm
	if len(sample) > sampleRate {
		sample = sample[:sampleRate]
	}
	sum := sha1.Sum(Float32ToPCM16LE(sample))
	base := "asr-" + hex.EncodeToString(sum[:8])
	wavPath := filepath.Join(root, base+".wav")
	if err := WriteWAV(wavPath, pcm, sampleRate); err != nil {
		return "", fmt.Errorf("write wav: %w", err)
	}
	defer os.Remove(wavPath)

	outPrefix := strings.TrimSuffix(wavPath, ".wav")
	defer os.Remove(outPrefix + ".txt")

	runCtx, cancel := context.WithTimeout(ctx, execTimeout)
	defer cancel()

	// 参数只使用 v1.5.4 与新版 whisper-cli 的公共子集：
	// 分发包内置的是 whisper.cpp v1.5.4（官方最后一个带 Windows 预编译的版本），
	// 它没有 -np（--no-prints），多传会导致进程直接以"unknown argument"退出。
	cmd := exec.CommandContext(runCtx, t.bin,
		"-m", t.model,
		"-f", wavPath,
		"-otxt",
		"-of", outPrefix,
		"-nt",
		// 默认语言是 en：不显式指定会把中文音频按英语解码，必须交给 whisper 自动判定
		"-l", "auto",
	)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if runCtx.Err() != nil {
			return "", fmt.Errorf("whisper timeout")
		}
		return "", fmt.Errorf("whisper failed: %w: %s", err, tail(stderr.String(), 300))
	}

	b, err := os.ReadFile(outPrefix + ".txt")
	if err != nil {
		// 无人声时 whisper 可能不产出 txt，按空文本处理而非报错
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", fmt.Errorf("read transcript: %w", err)
	}
	return strings.TrimSpace(string(b)), nil
}
