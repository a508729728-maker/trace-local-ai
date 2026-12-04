package media

import (
	"encoding/binary"
	"os"
)

// PCM16LEToFloat32 把 s16le 裸字节转为 [-1,1] 的 float32 采样。
// 奇数字节尾部丢弃（编码异常时容错，不 panic）。
func PCM16LEToFloat32(b []byte) []float32 {
	n := len(b) / 2
	out := make([]float32, n)
	for i := 0; i < n; i++ {
		v := int16(binary.LittleEndian.Uint16(b[i*2:]))
		out[i] = float32(v) / 32768.0
	}
	return out
}

// Float32ToPCM16LE 把 [-1,1] 的 float32 采样转回 s16le 裸字节。
func Float32ToPCM16LE(pcm []float32) []byte {
	out := make([]byte, len(pcm)*2)
	for i, f := range pcm {
		if f > 1 {
			f = 1
		} else if f < -1 {
			f = -1
		}
		binary.LittleEndian.PutUint16(out[i*2:], uint16(int16(f*32767)))
	}
	return out
}

// WriteWAV 写出 16-bit PCM 单声道 WAV（whisper.cpp 只接受容器格式，不接受裸 PCM）。
func WriteWAV(path string, pcm []float32, sampleRate int) error {
	data := Float32ToPCM16LE(pcm)
	header := make([]byte, 44)
	copy(header[0:4], "RIFF")
	binary.LittleEndian.PutUint32(header[4:8], uint32(36+len(data)))
	copy(header[8:12], "WAVE")
	copy(header[12:16], "fmt ")
	binary.LittleEndian.PutUint32(header[16:20], 16)                              // PCM 块大小
	binary.LittleEndian.PutUint16(header[20:22], 1)                               // 格式 = PCM
	binary.LittleEndian.PutUint16(header[22:24], 1)                               // 声道数
	binary.LittleEndian.PutUint32(header[24:28], uint32(sampleRate))              // 采样率
	binary.LittleEndian.PutUint32(header[28:32], uint32(sampleRate*2))            // 字节率
	binary.LittleEndian.PutUint16(header[32:34], 2)                               // 块对齐
	binary.LittleEndian.PutUint16(header[34:36], 16)                              // 位深
	copy(header[36:40], "data")
	binary.LittleEndian.PutUint32(header[40:44], uint32(len(data)))

	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(header); err != nil {
		return err
	}
	_, err = f.Write(data)
	return err
}

// ReadPCM16File 读取裸 s16le 文件为 float32 采样。
func ReadPCM16File(path string) ([]float32, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return PCM16LEToFloat32(b), nil
}
