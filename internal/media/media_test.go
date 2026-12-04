package media

import (
	"testing"
)

func TestSplitPCM(t *testing.T) {
	const sr = 1000 // 用极小采样率让样本数可控：1 秒 = 1000 个采样
	pcm := make([]float32, 2500)

	chunks := SplitPCM(pcm, sr, 1) // 每片 1 秒
	if len(chunks) != 3 {
		t.Fatalf("chunks = %d, want 3（2500 采样按 1000 切）", len(chunks))
	}
	if chunks[0].Index != 0 || chunks[0].StartMs != 0 || chunks[0].EndMs != 1000 {
		t.Errorf("chunk0 区间 = %d-%d, want 0-1000", chunks[0].StartMs, chunks[0].EndMs)
	}
	if chunks[2].StartMs != 2000 || chunks[2].EndMs != 2500 {
		t.Errorf("尾片区间 = %d-%d, want 2000-2500（按实际采样折算）", chunks[2].StartMs, chunks[2].EndMs)
	}
	if len(chunks[2].PCM) != 500 {
		t.Errorf("尾片采样数 = %d, want 500", len(chunks[2].PCM))
	}
}

func TestSplitPCM_Empty(t *testing.T) {
	if got := SplitPCM(nil, 16000, 30); got != nil {
		t.Errorf("空输入应返回 nil，got %v", got)
	}
	if got := SplitPCM(make([]float32, 100), 0, 30); got != nil {
		t.Errorf("非法采样率应返回 nil，got %v", got)
	}
}

func TestPCM16RoundTrip(t *testing.T) {
	in := []float32{0, 0.5, -0.5, 1, -1}
	out := PCM16LEToFloat32(Float32ToPCM16LE(in))
	if len(out) != len(in) {
		t.Fatalf("长度 = %d, want %d", len(out), len(in))
	}
	for i := range in {
		// int16 量化误差约 1/32768
		if diff := out[i] - in[i]; diff > 0.001 || diff < -0.001 {
			t.Errorf("out[%d] = %f, want ~%f", i, out[i], in[i])
		}
	}
}

func TestPCM16LEToFloat32_OddBytes(t *testing.T) {
	// 奇数字节不应 panic，尾部单字节被丢弃
	out := PCM16LEToFloat32([]byte{0x00, 0x40, 0x7f})
	if len(out) != 1 {
		t.Fatalf("长度 = %d, want 1", len(out))
	}
	if out[0] <= 0 {
		t.Errorf("out[0] = %f, want 正数", out[0])
	}
}
