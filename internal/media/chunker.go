package media

// AudioChunk 一个音频切片及其时间区间。
type AudioChunk struct {
	Index   int
	StartMs int64
	EndMs   int64
	PCM     []float32
}

// SplitPCM 按固定时长把 PCM 切成若干片。
// 尾片不足一个周期也保留（不足一秒的残留同样可能含语音，丢弃反而漏召回）。
func SplitPCM(pcm []float32, sampleRate, chunkSeconds int) []AudioChunk {
	if sampleRate <= 0 || chunkSeconds <= 0 || len(pcm) == 0 {
		return nil
	}
	perChunk := sampleRate * chunkSeconds
	msPerChunk := int64(chunkSeconds) * 1000

	chunks := make([]AudioChunk, 0, (len(pcm)+perChunk-1)/perChunk)
	for start := 0; start < len(pcm); start += perChunk {
		end := start + perChunk
		if end > len(pcm) {
			end = len(pcm)
		}
		idx := len(chunks)
		startMs := int64(idx) * msPerChunk
		// 尾片按实际采样数折算结束时间，避免标出超过媒体总长的区间
		endMs := startMs + int64(len(pcm[start:end]))*1000/int64(sampleRate)
		chunks = append(chunks, AudioChunk{
			Index:   idx,
			StartMs: startMs,
			EndMs:   endMs,
			PCM:     pcm[start:end],
		})
	}
	return chunks
}
