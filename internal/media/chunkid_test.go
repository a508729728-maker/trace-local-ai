package media

import "testing"

func TestEncodeDecodeChunkID(t *testing.T) {
	cases := []struct {
		name    string
		kind    string
		fileID  string
		index   int
		startMs int64
		endMs   int64
	}{
		{"普通路径", KindAudio, `E:\media\meeting.mp3`, 0, 0, 30000},
		{"非零时间区间", KindAudio, `E:\media\meeting.mp3`, 3, 90000, 120000},
		{"视频帧", KindFrame, `E:\media\demo.mp4`, 7, 35000, 40000},
		{"路径含井号", KindAudio, `E:\media\a#b#c.wav`, 1, 30000, 60000},
		{"路径含百分号", KindFrame, `E:\media\100%.mp4`, 2, 10000, 15000},
		{"中文与空格", KindAudio, `E:\我的 媒体\会议 记录.wav`, 0, 0, 30000},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id := EncodeChunkID(tc.kind, tc.fileID, tc.index, tc.startMs, tc.endMs)
			ref, ok := DecodeChunkID(id)
			if !ok {
				t.Fatalf("DecodeChunkID(%q) 失败", id)
			}
			if ref.FileID != tc.fileID || ref.Kind != tc.kind || ref.Index != tc.index ||
				ref.StartMs != tc.startMs || ref.EndMs != tc.endMs {
				t.Errorf("解码结果 = %+v, want fileID=%q kind=%q index=%d %d-%d",
					ref, tc.fileID, tc.kind, tc.index, tc.startMs, tc.endMs)
			}
			if !IsChunkID(id) {
				t.Errorf("IsChunkID(%q) = false, want true", id)
			}
		})
	}
}

func TestDecodeChunkID_Invalid(t *testing.T) {
	invalid := []string{
		"",                                // 空串
		`E:\media\plain.txt`,              // 普通文件 ID
		`E:\media\a.mp3#av#`,              // 缺字段
		`E:\media\a.mp3#av#x#0#0-30000`,   // 未知 kind
		`E:\media\a.mp3#av#a#-1#0-30000`,  // 负序号
		`E:\media\a.mp3#av#a#0#30000-0`,   // 结束早于开始
		`E:\media\a.mp3#av#a#0#abc-30000`, // 非法起始
		`E:\media\a.mp3#av#a#0#0`,         // 缺区间分隔符
		`E:\media\a.mp3#av#a#0#0-30000#x`, // 多余字段
	}
	for _, id := range invalid {
		if _, ok := DecodeChunkID(id); ok {
			t.Errorf("DecodeChunkID(%q) = ok, want false", id)
		}
	}
}

func TestChunkPrefix(t *testing.T) {
	fileID := `E:\media\a#b.mp4`
	prefix := ChunkPrefix(fileID)
	id := EncodeChunkID(KindFrame, fileID, 0, 0, 5000)
	if len(id) <= len(prefix) || id[:len(prefix)] != prefix {
		t.Errorf("切片 ID %q 未以 %q 开头（前缀删除会漏掉该文件）", id, prefix)
	}
	// 另一个文件的切片不能被误删
	other := EncodeChunkID(KindFrame, `E:\media\a#b.mp4.bak`, 0, 0, 5000)
	if len(other) > len(prefix) && other[:len(prefix)] == prefix {
		t.Errorf("不同文件的切片 %q 误命中前缀 %q", other, prefix)
	}
}
